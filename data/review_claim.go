package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// ErrReviewInProgress is returned when a version is claimed by a review that hasn't finished.
// catalog-api maps it to 409 review_in_progress.
var ErrReviewInProgress = errors.New("review_in_progress")

// errNotClaimable means the version is missing or no longer submitted. Callers fall through to
// their own state checks, which already say why.
var errNotClaimable = errors.New("version is not submitted")

// VersionRef names one version of one record.
type VersionRef struct {
	RecordID string
	Version  int
}

func (r VersionRef) filter() bson.D {
	return bson.D{{Key: "record_id", Value: r.RecordID}, {Key: "version", Value: r.Version}}
}

// claimVersions takes an exclusive review claim on every ref, or on none. Each claim is a
// conditional write on {state: submitted, no claim}, so of two racing claimants exactly one wins.
// A version already claimed gives ErrReviewInProgress; one that isn't submitted gives
// errNotClaimable. The returned token is needed to release.
func claimVersions(c context.Context, collection string, refs []VersionRef, by string) (string, error) {
	token := primitive.NewObjectID().Hex()
	claim := bson.D{{Key: "by", Value: by}, {Key: "token", Value: token}, {Key: "at", Value: time.Now()}}
	for i, ref := range refs {
		filter := append(ref.filter(),
			bson.E{Key: "state", Value: string(models.VersionStateSubmitted)},
			bson.E{Key: "claim", Value: bson.D{{Key: "$exists", Value: false}}})
		res, err := database.Db.Collection(collection).UpdateOne(c, filter, bson.D{{Key: "$set", Value: bson.D{{Key: "claim", Value: claim}}}})
		if err == nil && res.MatchedCount == 1 {
			continue
		}
		releaseClaims(c, collection, refs[:i], token)
		if err != nil {
			return "", err
		}
		return "", claimRefusal(c, collection, ref)
	}
	return token, nil
}

// claimRefusal says why a claim didn't match.
func claimRefusal(c context.Context, collection string, ref VersionRef) error {
	var doc struct {
		Claim *models.ReviewClaim `bson:"claim"`
	}
	err := database.Db.Collection(collection).FindOne(c, ref.filter()).Decode(&doc)
	if err == nil && doc.Claim != nil {
		return fmt.Errorf("%s version %d: %w", ref.RecordID, ref.Version, ErrReviewInProgress)
	}
	return errNotClaimable
}

// releaseClaims removes the claim token holds on refs. A claim a newer holder took is left alone,
// so a stale caller can't undo it. Best effort: a failure leaves a claim for CancelReviewClaim.
func releaseClaims(c context.Context, collection string, refs []VersionRef, token string) {
	for _, ref := range refs {
		filter := append(ref.filter(), bson.E{Key: "claim.token", Value: token})
		_, _ = database.Db.Collection(collection).UpdateOne(c, filter, bson.D{{Key: "$unset", Value: bson.D{{Key: "claim", Value: ""}}}})
	}
}

// claimForReview claims one version for the duration of a review and returns the function that
// releases it. A version that isn't submitted gets a no-op release, so the caller's own state
// checks (and the repeat-safe first-publication resume) still run.
func claimForReview(c context.Context, collection, id string, version int, by string) (release func(), err error) {
	refs := []VersionRef{{RecordID: id, Version: version}}
	token, err := claimVersions(c, collection, refs, by)
	if errors.Is(err, errNotClaimable) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	return func() { releaseClaims(context.WithoutCancel(c), collection, refs, token) }, nil
}

// withdrawUnclaimed sets a submitted, unclaimed version to withdrawn if submitter owns it. The
// state, ownership, and claim checks are the write's filter, so a review that claimed the version
// first wins and the retract is refused with ErrReviewInProgress.
func withdrawUnclaimed(c context.Context, collection string, ref VersionRef, submitter string) error {
	filter := append(ref.filter(),
		bson.E{Key: "state", Value: string(models.VersionStateSubmitted)},
		bson.E{Key: "submitted_by", Value: submitter},
		bson.E{Key: "claim", Value: bson.D{{Key: "$exists", Value: false}}})
	res, err := database.Db.Collection(collection).UpdateOne(c, filter,
		bson.D{{Key: "$set", Value: bson.D{{Key: "state", Value: string(models.VersionStateWithdrawn)}}}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 1 {
		return nil
	}
	return claimRefusal(c, collection, ref)
}

// reviewCollections maps the entity type names CancelReviewClaim accepts to version collections.
var reviewCollections = map[string]string{
	"volume":    volumeVersionCollection,
	"publisher": publisherVersionCollection,
	"studio":    studioVersionCollection,
	"person":    personVersionCollection,
	"license":   licenseVersionCollection,
}

// CancelReviewClaim removes whatever claim a version holds, for a review that crashed or was
// abandoned. Steps already taken stay taken; accepting again resumes them, since every step is
// safe to repeat. The caller must be a reviewer; this layer does not check.
func CancelReviewClaim(c context.Context, entityType, recordID string, version int) error {
	collection, ok := reviewCollections[entityType]
	if !ok {
		return fmt.Errorf("unknown entity type %q", entityType)
	}
	_, err := database.Db.Collection(collection).UpdateOne(c, VersionRef{recordID, version}.filter(),
		bson.D{{Key: "$unset", Value: bson.D{{Key: "claim", Value: ""}}}})
	return err
}

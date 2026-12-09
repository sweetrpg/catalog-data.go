package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/common.go/logging"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

// ErrReviewInProgress is returned when a version is claimed by a review that hasn't finished.
// catalog-api maps it to 409 review_in_progress.
var ErrReviewInProgress = errors.New("review_in_progress")

// errNotClaimable means the version exists but is no longer submitted; errClaimMissing means it
// doesn't exist. Callers fall through to their own checks, which already say why.
var (
	errNotClaimable = errors.New("version is not submitted")
	errClaimMissing = errors.New("version not found")
)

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
// errNotClaimable; a missing one gives errClaimMissing. The returned token is needed to release.
//
// Claims are per version. Claiming a whole record and moving its current-version pointer
// conditionally, for concurrent edits of one record, belong to the combined review (task 1.7c).
func claimVersions(c context.Context, collection string, refs []VersionRef, by string) (string, error) {
	token := primitive.NewObjectID().Hex()
	return token, claimVersionsWith(c, collection, refs, by, token)
}

// claimVersionsWith is claimVersions with the token chosen by the caller, so it can be stored
// before the claims are taken and a crash can't lose it.
func claimVersionsWith(c context.Context, collection string, refs []VersionRef, by, token string) error {
	return claimStatesWith(c, collection, refs, by, token, models.VersionStateSubmitted)
}

// claimStatesWith is claimVersionsWith for versions in any of states.
func claimStatesWith(c context.Context, collection string, refs []VersionRef, by, token string, states ...models.VersionState) error {
	claim := bson.D{{Key: "by", Value: by}, {Key: "token", Value: token}, {Key: "at", Value: time.Now()}}
	for i, ref := range refs {
		// A claim already held under this token is ours, from a repeat or a resume.
		filter := append(ref.filter(),
			bson.E{Key: "state", Value: bson.D{{Key: "$in", Value: states}}},
			bson.E{Key: "$or", Value: bson.A{
				bson.D{{Key: "claim", Value: bson.D{{Key: "$exists", Value: false}}}},
				bson.D{{Key: "claim.token", Value: token}},
			}})
		res, err := database.Db.Collection(collection).UpdateOne(c, filter, bson.D{{Key: "$set", Value: bson.D{{Key: "claim", Value: claim}}}})
		if err == nil && res.MatchedCount == 1 {
			continue
		}
		// A failed write may still have been applied, so roll back ref too. Roll back even if c
		// was cancelled, or the claims would be stuck.
		rollback := refs[:i]
		if err != nil {
			rollback = refs[:i+1]
		}
		releaseClaims(context.WithoutCancel(c), collection, rollback, token)
		if err != nil {
			return err
		}
		return claimRefusal(c, collection, ref)
	}
	return nil
}

// claimRefusal says why a claim didn't match.
func claimRefusal(c context.Context, collection string, ref VersionRef) error {
	var doc struct {
		Claim *models.ReviewClaim `bson:"claim"`
	}
	err := database.Db.Collection(collection).FindOne(c, ref.filter()).Decode(&doc)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		return errClaimMissing
	case err != nil:
		return err
	case doc.Claim != nil:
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
	held := heldClaim(c)
	token := held
	if held == "" {
		token, err = claimVersions(c, collection, refs, by)
	} else {
		err = claimVersionsWith(c, collection, refs, by, held)
	}
	// A bundle repeating its own step finds the version it claimed no longer submitted. Let the
	// caller's resume checks run.
	if held != "" && errors.Is(err, ErrReviewInProgress) {
		var owned bool
		if owned, err = holdsClaim(c, collection, refs[0], held, err); owned {
			return func() {}, nil
		}
	}
	if errors.Is(err, errNotClaimable) || errors.Is(err, errClaimMissing) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	// A bundle's claim outlives the single review; FinishBundle releases it.
	if held != "" {
		return func() {}, nil
	}
	return func() { releaseClaims(context.WithoutCancel(c), collection, refs, token) }, nil
}

// holdsClaim reports whether token holds ref's claim; if not, it returns refusal.
func holdsClaim(c context.Context, collection string, ref VersionRef, token string, refusal error) (bool, error) {
	n, err := database.Db.Collection(collection).CountDocuments(c, append(ref.filter(), bson.E{Key: "claim.token", Value: token}))
	if err != nil {
		return false, err
	}
	if n == 1 {
		return true, nil
	}
	return false, refusal
}

// withdrawUnclaimed sets a submitted, unclaimed version to withdrawn if submitter owns it, with
// the same conditional write every lifecycle transition uses. A review that claimed the version
// first wins and the retract is refused with ErrReviewInProgress.
func withdrawUnclaimed(c context.Context, collection string, ref VersionRef, submitter string) error {
	err := transitionIn(c, collection, ref, submitter, []models.VersionState{models.VersionStateSubmitted},
		bson.D{{Key: "state", Value: string(models.VersionStateWithdrawn)}})
	if errors.Is(err, ErrWrongState) {
		return errNotClaimable
	}
	return err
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
// abandoned, and reports whether there was one. Steps already taken stay taken; accepting again
// resumes them, since every step is safe to repeat. The caller must be a reviewer; this layer
// does not check. cancelledBy and the claim's holder are logged.
func CancelReviewClaim(c context.Context, entityType, recordID string, version int, cancelledBy string) (bool, error) {
	collection, ok := reviewCollections[entityType]
	if !ok {
		return false, fmt.Errorf("unknown entity type %q", entityType)
	}
	var before struct {
		Claim *models.ReviewClaim `bson:"claim"`
	}
	err := database.Db.Collection(collection).FindOneAndUpdate(c, VersionRef{recordID, version}.filter(),
		bson.D{{Key: "$unset", Value: bson.D{{Key: "claim", Value: ""}}}}).Decode(&before)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, ErrVersionNotFound
	}
	if err != nil {
		return false, err
	}
	if before.Claim == nil {
		return false, nil
	}
	logging.Logger.Warn("review claim cancelled", "type", entityType, "record", recordID, "version", version,
		"cancelled_by", cancelledBy, "held_by", before.Claim.By, "claimed_at", before.Claim.At)
	return true, nil
}

// movePointerFromZero publishes a first version: it moves the record's current-version pointer
// from 0 to version, and does nothing if the pointer already moved, so repeats and races agree.
func movePointerFromZero(c context.Context, metaCollection, recordID string, version int, actingUserID string) error {
	_, err := database.Db.Collection(metaCollection).UpdateOne(c,
		bson.D{{Key: "_id", Value: recordID}, {Key: "current_version", Value: 0}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "current_version", Value: version},
			{Key: "updated_at", Value: time.Now()},
			{Key: "updated_by", Value: actingUserID},
		}}})
	return err
}

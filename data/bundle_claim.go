package data

import (
	"context"
	"errors"
	"fmt"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// ErrNoBundle is returned when a volume version holds no unfinished bundle accept.
var ErrNoBundle = errors.New("no accept in progress")

// A bundle accept publishes a volume submission together with entries it links to, in several
// writes. It claims every version it will change under one token, stores the reviewer's decisions
// on the volume submission, and is finished by repeating the writes under that token.

// EntryRef names a publisher, studio, person, or license version a bundle accept changes.
type EntryRef struct {
	EntityType string
	VersionRef
}

// Bundle is an unfinished bundle accept.
type Bundle struct {
	Token, By string
	Record    models.AcceptRecord
}

type claimTokenKey struct{}

// ContextWithClaim makes accept, reject, and return calls act as the holder of token: they pass
// that bundle's claims and leave them in place.
func ContextWithClaim(c context.Context, token string) context.Context {
	return context.WithValue(c, claimTokenKey{}, token)
}

func heldClaim(c context.Context) string {
	token, _ := c.Value(claimTokenKey{}).(string)
	return token
}

// unclaimedOrHeld matches a version nobody else has claimed.
func unclaimedOrHeld(c context.Context) bson.E {
	free := bson.D{{Key: "claim", Value: bson.D{{Key: "$exists", Value: false}}}}
	if token := heldClaim(c); token != "" {
		return bson.E{Key: "$or", Value: bson.A{free, bson.D{{Key: "claim.token", Value: token}}}}
	}
	return free[0]
}

// StartBundle claims the volume submission and every entry, or nothing, and stores record on the
// submission. A version claimed elsewhere is ErrReviewInProgress. The volume must be submitted,
// and each entry submitted or returned; otherwise it is ErrWrongState.
func StartBundle(c context.Context, volume VersionRef, entries []EntryRef, record models.AcceptRecord, by string) (string, error) {
	for _, e := range entries {
		if _, ok := reviewCollections[e.EntityType]; !ok {
			return "", fmt.Errorf("unknown entity type %q", e.EntityType)
		}
	}
	token, err := claimVersions(c, volumeVersionCollection, []VersionRef{volume}, by)
	if err != nil {
		return "", bundleRefusal(volume, err)
	}
	// The record is stored before the entries are claimed, so a crash leaves a bundle that
	// can be resumed or cancelled. bundle_token ties it to this claim: a record left behind by
	// a cancelled claim is not a bundle under a later one.
	_, err = database.Db.Collection(volumeVersionCollection).UpdateOne(c,
		append(volume.filter(), bson.E{Key: "claim.token", Value: token}),
		bson.D{{Key: "$set", Value: bson.D{{Key: "accept_record", Value: record}, {Key: "bundle_token", Value: token}}}})
	for i := 0; err == nil && i < len(entries); i++ {
		e := entries[i]
		// A returned entry is claimed too, so its owner can't resubmit it while it is removed.
		if err = claimStatesWith(c, reviewCollections[e.EntityType], []VersionRef{e.VersionRef}, by, token,
			models.VersionStateSubmitted, models.VersionStateReturned); err != nil {
			err = bundleRefusal(e.VersionRef, err)
		}
	}
	if err != nil {
		cancelErr := CancelBundle(context.WithoutCancel(c), volume, token)
		return "", errors.Join(err, cancelErr)
	}
	return token, nil
}

func bundleRefusal(ref VersionRef, err error) error {
	switch {
	case errors.Is(err, errClaimMissing):
		return fmt.Errorf("%s version %d: %w", ref.RecordID, ref.Version, ErrVersionNotFound)
	case errors.Is(err, errNotClaimable):
		return fmt.Errorf("%s version %d: %w", ref.RecordID, ref.Version, ErrWrongState)
	}
	return err
}

// GetBundle returns the unfinished bundle accept on a volume version, or ErrNoBundle.
func GetBundle(c context.Context, volume VersionRef) (*Bundle, error) {
	var doc struct {
		Claim       *models.ReviewClaim  `bson:"claim"`
		Record      *models.AcceptRecord `bson:"accept_record"`
		BundleToken string               `bson:"bundle_token"`
	}
	err := database.Db.Collection(volumeVersionCollection).FindOne(c, volume.filter(),
		options.FindOne().SetProjection(bson.D{{Key: "claim", Value: 1}, {Key: "accept_record", Value: 1}, {Key: "bundle_token", Value: 1}})).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) || (err == nil && (doc.Claim == nil || doc.Record == nil || doc.BundleToken != doc.Claim.Token)) {
		return nil, ErrNoBundle
	}
	if err != nil {
		return nil, err
	}
	return &Bundle{Token: doc.Claim.Token, By: doc.Claim.By, Record: *doc.Record}, nil
}

// UnfinishedBundle is a bundle accept or rejection that still holds its claims.
type UnfinishedBundle struct {
	VersionRef
	State models.VersionState
	Bundle
}

// ListUnfinishedBundles pages the volume submissions holding an unfinished plan, oldest claim
// first, whatever their state: a rejection leaves review before it finishes. Reviewers only; the
// caller checks.
func ListUnfinishedBundles(c context.Context, start int64, limit int) ([]*UnfinishedBundle, int64, error) {
	// A token that no longer matches the claim was left by a cancelled claim.
	filter := bson.D{
		{Key: "bundle_token", Value: bson.D{{Key: "$exists", Value: true}}},
		{Key: "$expr", Value: bson.D{{Key: "$eq", Value: bson.A{"$bundle_token", "$claim.token"}}}},
	}
	start, limit = pageWindow(start, limit)
	collection := database.Db.Collection(volumeVersionCollection)
	total, err := collection.CountDocuments(c, filter)
	if err != nil {
		return nil, 0, err
	}
	cur, err := collection.Find(c, filter, options.Find().
		SetSort(bson.D{{Key: "claim.at", Value: 1}, {Key: "_id", Value: 1}}).SetSkip(start).SetLimit(int64(limit)))
	if err != nil {
		return nil, 0, err
	}
	var docs []struct {
		RecordID string              `bson:"record_id"`
		Version  int                 `bson:"version"`
		State    models.VersionState `bson:"state"`
		Claim    models.ReviewClaim  `bson:"claim"`
		Record   models.AcceptRecord `bson:"accept_record"`
	}
	if err := cur.All(c, &docs); err != nil {
		return nil, 0, err
	}
	out := make([]*UnfinishedBundle, 0, len(docs))
	for _, d := range docs {
		out = append(out, &UnfinishedBundle{VersionRef: VersionRef{RecordID: d.RecordID, Version: d.Version}, State: d.State,
			Bundle: Bundle{Token: d.Claim.Token, By: d.Claim.By, Record: d.Record}})
	}
	return out, total, nil
}

// FinishBundle releases a completed bundle's claims, keeping the record on the submission. Claims
// are found by token, so a resume needn't know the entries' versions. The volume is released
// last, so a crash leaves the bundle findable. Safe to repeat.
func FinishBundle(c context.Context, volume VersionRef, token string) error {
	if err := releaseEntryClaims(c, volume, token); err != nil {
		return err
	}
	return releaseVolumeClaim(c, volume, token, bson.D{{Key: "bundle_token", Value: ""}})
}

// CancelBundle releases the claims and drops the record, for a bundle that hasn't published the
// volume; the caller decides that. Writes already made to entries stay.
func CancelBundle(c context.Context, volume VersionRef, token string) error {
	if err := releaseEntryClaims(c, volume, token); err != nil {
		return err
	}
	return releaseVolumeClaim(c, volume, token, bson.D{{Key: "bundle_token", Value: ""}, {Key: "accept_record", Value: ""}})
}

func releaseEntryClaims(c context.Context, volume VersionRef, token string) error {
	if token == "" {
		return errors.New("a bundle token is required")
	}
	for entityType, collection := range reviewCollections {
		filter := bson.D{{Key: "claim.token", Value: token}}
		if entityType == "volume" {
			filter = append(filter, bson.E{Key: "record_id", Value: bson.D{{Key: "$ne", Value: volume.RecordID}}})
		}
		if _, err := database.Db.Collection(collection).UpdateMany(c, filter,
			bson.D{{Key: "$unset", Value: bson.D{{Key: "claim", Value: ""}}}}); err != nil {
			return err
		}
	}
	return nil
}

func releaseVolumeClaim(c context.Context, volume VersionRef, token string, alsoUnset bson.D) error {
	unset := append(bson.D{{Key: "claim", Value: ""}}, alsoUnset...)
	_, err := database.Db.Collection(volumeVersionCollection).UpdateOne(c,
		append(volume.filter(), bson.E{Key: "claim.token", Value: token}), bson.D{{Key: "$unset", Value: unset}})
	return err
}

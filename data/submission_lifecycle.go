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
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// ErrWrongState is returned when a submission isn't in a state the action applies to.
var ErrWrongState = errors.New("submission is not in a state that allows this")

// reservedResubmitFields can't be overridden by a resubmission's changes.
var reservedResubmitFields = map[string]bool{
	"_id": true, "record_id": true, "version": true, "state": true, "base_version": true,
	"submitted_by": true, "submitted_at": true, "submission_id": true, "reviewed_by": true,
	"reviewed_at": true, "review_note": true, "resulting_version": true, "claim": true,
}

// transition moves one version from any of fromStates to toState with one conditional write, so
// a review that holds the claim wins and the caller gets ErrReviewInProgress. owner, if set,
// must have submitted the version; a version someone else owns reads as not found.
func transition(c context.Context, entityType string, ref VersionRef, owner string, fromStates []models.VersionState, set bson.D) error {
	collection, ok := reviewCollections[entityType]
	if !ok {
		return fmt.Errorf("unknown entity type %q", entityType)
	}
	states := make(bson.A, len(fromStates))
	for i, s := range fromStates {
		states[i] = string(s)
	}
	filter := append(ref.filter(),
		bson.E{Key: "state", Value: bson.D{{Key: "$in", Value: states}}},
		bson.E{Key: "claim", Value: bson.D{{Key: "$exists", Value: false}}})
	if owner != "" {
		filter = append(filter, bson.E{Key: "submitted_by", Value: owner})
	}
	res, err := database.Db.Collection(collection).UpdateOne(c, filter, bson.D{{Key: "$set", Value: set}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 1 {
		return nil
	}
	return transitionRefusal(c, collection, ref, owner)
}

func transitionRefusal(c context.Context, collection string, ref VersionRef, owner string) error {
	var doc struct {
		SubmittedBy string              `bson:"submitted_by"`
		Claim       *models.ReviewClaim `bson:"claim"`
	}
	err := database.Db.Collection(collection).FindOne(c, ref.filter()).Decode(&doc)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments), err == nil && owner != "" && doc.SubmittedBy != owner:
		return ErrVersionNotFound
	case err != nil:
		return err
	case doc.Claim != nil:
		return fmt.Errorf("%s version %d: %w", ref.RecordID, ref.Version, ErrReviewInProgress)
	}
	return fmt.Errorf("%s version %d: %w", ref.RecordID, ref.Version, ErrWrongState)
}

// ReturnSubmission is a reviewer's reject-and-return: the submitted version becomes returned, so
// its submitter can revise it, and it keeps its slot. The note stays on this version.
func ReturnSubmission(c context.Context, entityType, recordID string, version int, reviewedBy string, note *string) error {
	return transition(c, entityType, VersionRef{recordID, version}, "", []models.VersionState{models.VersionStateSubmitted}, bson.D{
		{Key: "state", Value: string(models.VersionStateReturned)},
		{Key: "reviewed_by", Value: reviewedBy},
		{Key: "reviewed_at", Value: time.Now()},
		{Key: "review_note", Value: note},
	})
}

// PullBackSubmission lets a submitter take their own submitted version out of review to revise it.
// It becomes returned and keeps its slot; only WithdrawSubmission frees it.
func PullBackSubmission(c context.Context, entityType, recordID string, version int, submitter string) error {
	if submitter == "" {
		return ErrVersionNotFound
	}
	return transition(c, entityType, VersionRef{recordID, version}, submitter, []models.VersionState{models.VersionStateSubmitted},
		bson.D{{Key: "state", Value: string(models.VersionStateReturned)}})
}

// WithdrawSubmission closes a submitter's own submitted or returned version, freeing its slot.
// Its comments stay.
func WithdrawSubmission(c context.Context, entityType, recordID string, version int, submitter string) error {
	if submitter == "" {
		return ErrVersionNotFound
	}
	return transition(c, entityType, VersionRef{recordID, version}, submitter,
		[]models.VersionState{models.VersionStateSubmitted, models.VersionStateReturned},
		bson.D{{Key: "state", Value: string(models.VersionStateWithdrawn)}})
}

// ResubmitSubmission turns a submitter's returned version into a new submitted version of the same
// record with the same submission ID and base, then marks the returned one withdrawn. changes
// overrides fields of the copy (never the lifecycle fields). Both writes are safe to repeat: the
// two versions share a submission ID, so a crash between them counts once, and calling again
// finds the new version and finishes the withdraw instead of adding a third. It returns the new
// version's number.
func ResubmitSubmission(c context.Context, entityType, recordID string, version int, submitter string, changes bson.M) (int, error) {
	collection, ok := reviewCollections[entityType]
	if !ok {
		return 0, fmt.Errorf("unknown entity type %q", entityType)
	}
	for k := range changes {
		if reservedResubmitFields[k] {
			return 0, fmt.Errorf("resubmit: field %q can't be changed", k)
		}
	}
	coll := database.Db.Collection(collection)
	ref := VersionRef{recordID, version}
	var old bson.M
	err := coll.FindOne(c, ref.filter()).Decode(&old)
	if errors.Is(err, mongo.ErrNoDocuments) || (err == nil && (submitter == "" || old["submitted_by"] != submitter)) {
		return 0, ErrVersionNotFound
	}
	if err != nil {
		return 0, err
	}
	sid, _ := old["submission_id"].(string)
	if sid == "" {
		sid = fmt.Sprint(old["_id"])
	}

	// A new version of this submission already exists: a repeat after a crash.
	var sibling struct {
		Version int `bson:"version"`
	}
	err = coll.FindOne(c, bson.D{{Key: "record_id", Value: recordID}, {Key: "submission_id", Value: sid},
		{Key: "state", Value: string(models.VersionStateSubmitted)}, {Key: "version", Value: bson.D{{Key: "$gt", Value: version}}}}).Decode(&sibling)
	if err == nil {
		return sibling.Version, finishResubmit(c, coll, ref, submitter)
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return 0, err
	}

	if old["state"] != string(models.VersionStateReturned) {
		return 0, fmt.Errorf("%s version %d: %w", recordID, version, ErrWrongState)
	}
	if _, claimed := old["claim"]; claimed {
		return 0, fmt.Errorf("%s version %d: %w", recordID, version, ErrReviewInProgress)
	}
	next, err := nextVersionInCollection(c, coll, recordID)
	if err != nil {
		return 0, err
	}
	fresh := bson.M{}
	for k, v := range old {
		fresh[k] = v
	}
	for _, k := range []string{"reviewed_by", "reviewed_at", "review_note", "resulting_version", "claim", "accept_record"} {
		delete(fresh, k)
	}
	for k, v := range changes {
		fresh[k] = v
	}
	fresh["_id"], fresh["version"] = primitive.NewObjectID().Hex(), next
	fresh["state"], fresh["submitted_at"], fresh["submission_id"] = string(models.VersionStateSubmitted), time.Now(), sid
	if _, err := coll.InsertOne(c, fresh); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return 0, ErrConcurrentAccept
		}
		return 0, err
	}
	return next, finishResubmit(c, coll, ref, submitter)
}

// finishResubmit marks the returned version superseded. It does nothing if that already happened.
func finishResubmit(c context.Context, coll *mongo.Collection, ref VersionRef, submitter string) error {
	_, err := coll.UpdateOne(c, append(ref.filter(),
		bson.E{Key: "state", Value: string(models.VersionStateReturned)},
		bson.E{Key: "submitted_by", Value: submitter}),
		bson.D{{Key: "$set", Value: bson.D{{Key: "state", Value: string(models.VersionStateWithdrawn)}}}})
	return err
}

func nextVersionInCollection(c context.Context, coll *mongo.Collection, recordID string) (int, error) {
	var top struct {
		Version int `bson:"version"`
	}
	err := coll.FindOne(c, bson.D{{Key: "record_id", Value: recordID}},
		options.FindOne().SetSort(bson.D{{Key: "version", Value: -1}})).Decode(&top)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	return top.Version + 1, nil
}

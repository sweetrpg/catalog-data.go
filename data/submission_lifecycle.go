package data

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// ErrWrongState is returned when a submission isn't in a state the action applies to.
var ErrWrongState = errors.New("submission is not in a state that allows this")

// reservedResubmitFields can't be overridden by a resubmission's changes.
var reservedResubmitFields = map[string]bool{
	"_id": true, "record_id": true, "version": true, "state": true, "base_version": true,
	"submitted_by": true, "submitted_by_name": true, "submitted_at": true, "submission_id": true, "reviewed_by": true,
	"reviewed_at": true, "review_note": true, "resulting_version": true, "claim": true,
	"base_credits": true, "accept_record": true, "bundle_token": true, "resubmitted_from": true, "resubmitted_to": true,
}

// transition moves one version from any of fromStates to toState with one conditional write, so
// a review that holds the claim wins and the caller gets ErrReviewInProgress. owner, if set,
// must have submitted the version; a version someone else owns reads as not found.
func transition(c context.Context, entityType string, ref VersionRef, owner string, fromStates []models.VersionState, set bson.D) error {
	collection, ok := reviewCollections[entityType]
	if !ok {
		return fmt.Errorf("unknown entity type %q", entityType)
	}
	return transitionIn(c, collection, ref, owner, fromStates, set)
}

func transitionIn(c context.Context, collection string, ref VersionRef, owner string, fromStates []models.VersionState, set bson.D) error {
	states := make(bson.A, len(fromStates))
	for i, s := range fromStates {
		states[i] = string(s)
	}
	filter := append(ref.filter(),
		bson.E{Key: "state", Value: bson.D{{Key: "$in", Value: states}}},
		unclaimedOrHeld(c))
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

// RemoveReturnedSubmission is a reviewer's reject-and-remove of a version already returned to its
// submitter: it becomes rejected, which frees its slot. Under ContextWithClaim it acts for the
// bundle holding the claim.
func RemoveReturnedSubmission(c context.Context, entityType, recordID string, version int, reviewedBy string, note *string) error {
	return transition(c, entityType, VersionRef{recordID, version}, "", []models.VersionState{models.VersionStateReturned}, bson.D{
		{Key: "state", Value: string(models.VersionStateRejected)},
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

// versionModels are the persistence models whose fields a resubmission may change.
var versionModels = map[string]any{
	"volume": models.VolumeVersion{}, "publisher": models.PublisherVersion{}, "studio": models.StudioVersion{},
	"person": models.PersonVersion{}, "license": models.LicenseVersion{},
}

// resubmittableFields are the stored field names of an entity type's version model, less the
// lifecycle fields. A resubmission's changes may name only these, so a typo or a client-sent field
// can't be written into the document.
func resubmittableFields(entityType string) map[string]bool {
	fields := map[string]bool{}
	t := reflect.TypeOf(versionModels[entityType])
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("bson"), ",")
		switch {
		case name == "-", strings.Contains(opts, "inline"):
			continue
		case name == "":
			name = strings.ToLower(f.Name)
		}
		if !reservedResubmitFields[name] {
			fields[name] = true
		}
	}
	return fields
}

// checkResubmitChanges refuses a field the entity's version doesn't have or may not change, and a
// value that doesn't decode into the field's type.
func checkResubmitChanges(entityType string, changes bson.M) error {
	allowed := resubmittableFields(entityType)
	for k := range changes {
		if !allowed[k] {
			return fmt.Errorf("resubmit: field %q can't be changed", k)
		}
	}
	raw, err := bson.Marshal(changes)
	if err != nil {
		return fmt.Errorf("resubmit: %w", err)
	}
	if err := bson.Unmarshal(raw, reflect.New(reflect.TypeOf(versionModels[entityType])).Interface()); err != nil {
		return fmt.Errorf("resubmit: invalid value: %w", err)
	}
	return nil
}

// ResubmitSubmission turns a submitter's returned version into a new submitted version of the same
// record with the same submission ID and base, then marks the returned one withdrawn and points
// its resulting_version at the new one. changes overrides content fields of the copy; naming a
// lifecycle field or one the entity's version doesn't have is refused. The new version keeps the
// returned one's base_version and staged assets unless changes replaces them, so a resubmitted
// edit of a published record still merges against the version it started from.
//
// Both writes are safe to repeat: the two versions share a submission ID, so a crash between them
// counts once, and calling again finds the new version (the one whose resubmitted_from is this
// version) and finishes the withdraw instead of adding a third. A repeat after it finished returns
// the same version number, even once that version has moved on; later versions of the submission
// are never touched. If the submitter withdrew the returned version first, its new version is
// removed (if no review has touched it) and the call returns ErrWrongState. It returns the new
// version's number. resulting_version on the withdrawn version is the number it was resubmitted
// as; it isn't an accept outcome.
func ResubmitSubmission(c context.Context, entityType, recordID string, version int, submitter string, changes bson.M) (int, error) {
	collection, ok := reviewCollections[entityType]
	if !ok {
		return 0, fmt.Errorf("unknown entity type %q", entityType)
	}
	if err := checkResubmitChanges(entityType, changes); err != nil {
		return 0, err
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

	// A claimed submission, even a returned one mid-bundle, belongs to its review.
	if old["claim"] != nil {
		return 0, fmt.Errorf("%s version %d: %w", recordID, version, ErrReviewInProgress)
	}

	v, found, err := resubmitSibling(c, coll, recordID, version)
	if err != nil {
		return 0, err
	}
	if !found {
		if old["state"] != string(models.VersionStateReturned) {
			return 0, fmt.Errorf("%s version %d: %w", recordID, version, ErrWrongState)
		}
		if v, err = reserveAndInsert(c, coll, ref, old, sid, changes); err != nil {
			return 0, err
		}
	}
	return v, settleResubmit(c, coll, ref, submitter, v)
}

// beforeResubmitInsert is replaced in tests to take a number between the check and the insert;
// such tests must not use t.Parallel().
var beforeResubmitInsert = func() {}

// reserveAndInsert reserves a number for the resubmission and writes the version at it. The
// child's _id comes from its parent, so callers that reserved the same number can't both insert
// it. A reservation whose number another version has taken is dropped and a new one made, so the
// returned version is never recorded as a version it isn't.
//
// The production collections have a unique (record_id, version) index (see the Ensure*Indexes
// functions), which makes two versions at one number impossible. Without it, as in the test
// database, the check after the insert still removes the child, but two writers landing on the
// same number at the same instant can each remove their own and have to retry.
func reserveAndInsert(c context.Context, coll *mongo.Collection, ref VersionRef, old bson.M, sid string, changes bson.M) (int, error) {
	for range 3 {
		v, err := reserveResubmitVersion(c, coll, ref, old)
		if err != nil {
			return 0, err
		}
		taken, err := insertUnlessTaken(c, coll, old, sid, v, changes)
		if err != nil {
			return 0, err
		}
		if !taken {
			return v, nil
		}
		if err := dropReservation(c, coll, ref, v); err != nil {
			return 0, err
		}
		delete(old, "resubmitted_to")
	}
	return 0, ErrConcurrentAccept
}

// insertUnlessTaken writes the child at number v and reports whether another version holds that
// number, checking before and after the write. If another does, the child is removed.
func insertUnlessTaken(c context.Context, coll *mongo.Collection, old bson.M, sid string, v int, changes bson.M) (bool, error) {
	recordID, childID := fmt.Sprint(old["record_id"]), fmt.Sprint(old["_id"])+"-r"
	if taken, err := versionTaken(c, coll, recordID, v, childID); taken || err != nil {
		return taken, err
	}
	beforeResubmitInsert()
	if err := insertResubmission(c, coll, old, sid, v, changes); err != nil && !mongo.IsDuplicateKeyError(err) {
		return false, err
	}
	taken, err := versionTaken(c, coll, recordID, v, childID)
	if taken {
		_, err = coll.DeleteOne(c, bson.D{{Key: "_id", Value: childID}})
	}
	return taken, err
}

// versionTaken reports whether a version other than childID exists at number v.
func versionTaken(c context.Context, coll *mongo.Collection, recordID string, v int, childID string) (bool, error) {
	n, err := coll.CountDocuments(c, bson.D{{Key: "record_id", Value: recordID}, {Key: "version", Value: v},
		{Key: "_id", Value: bson.D{{Key: "$ne", Value: childID}}}})
	return n > 0, err
}

func dropReservation(c context.Context, coll *mongo.Collection, ref VersionRef, v int) error {
	_, err := coll.UpdateOne(c, append(ref.filter(), bson.E{Key: "resubmitted_to", Value: v}),
		bson.D{{Key: "$unset", Value: bson.D{{Key: "resubmitted_to", Value: ""}}}})
	return err
}

// reserveResubmitVersion fixes the number a returned version's resubmission gets, with one
// conditional write on the returned version, so concurrent and repeated calls agree on it. A fresh
// number is above every version and every other reservation on the record.
func reserveResubmitVersion(c context.Context, coll *mongo.Collection, ref VersionRef, old bson.M) (int, error) {
	switch n := old["resubmitted_to"].(type) {
	case int32:
		return int(n), nil
	case int64:
		return int(n), nil
	}
	next, err := nextVersionInCollection(c, coll, ref.RecordID)
	if err != nil {
		return 0, err
	}
	var top struct {
		To int `bson:"resubmitted_to"`
	}
	err = coll.FindOne(c, bson.D{{Key: "record_id", Value: ref.RecordID}, {Key: "resubmitted_to", Value: bson.D{{Key: "$exists", Value: true}}}},
		options.FindOne().SetSort(bson.D{{Key: "resubmitted_to", Value: -1}})).Decode(&top)
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return 0, err
	}
	next = max(next, top.To+1)
	res, err := coll.UpdateOne(c, append(ref.filter(),
		bson.E{Key: "state", Value: string(models.VersionStateReturned)},
		bson.E{Key: "resubmitted_to", Value: bson.D{{Key: "$exists", Value: false}}},
		bson.E{Key: "claim", Value: bson.D{{Key: "$exists", Value: false}}}),
		bson.D{{Key: "$set", Value: bson.D{{Key: "resubmitted_to", Value: next}}}})
	if err != nil {
		return 0, err
	}
	if res.MatchedCount == 1 {
		return next, nil
	}
	var cur struct {
		To    *int                `bson:"resubmitted_to"`
		Claim *models.ReviewClaim `bson:"claim"`
	}
	if err := coll.FindOne(c, ref.filter()).Decode(&cur); err != nil {
		return 0, err
	}
	if cur.Claim != nil {
		return 0, fmt.Errorf("%s version %d: %w", ref.RecordID, ref.Version, ErrReviewInProgress)
	}
	if cur.To == nil {
		return 0, fmt.Errorf("%s version %d: %w", ref.RecordID, ref.Version, ErrWrongState)
	}
	return *cur.To, nil
}

// resubmitSibling finds the version an earlier resubmit of this version already made.
func resubmitSibling(c context.Context, coll *mongo.Collection, recordID string, from int) (int, bool, error) {
	var sibling struct {
		Version int `bson:"version"`
	}
	err := coll.FindOne(c, bson.D{{Key: "record_id", Value: recordID}, {Key: "resubmitted_from", Value: from}}).Decode(&sibling)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return 0, false, nil
	}
	return sibling.Version, err == nil, err
}

func insertResubmission(c context.Context, coll *mongo.Collection, old bson.M, sid string, version int, changes bson.M) error {
	fresh := bson.M{}
	for k, v := range old {
		fresh[k] = v
	}
	for _, k := range []string{"reviewed_by", "reviewed_at", "review_note", "resulting_version", "claim", "accept_record", "bundle_token", "resubmitted_to"} {
		delete(fresh, k)
	}
	for k, v := range changes {
		fresh[k] = v
	}
	fresh["_id"], fresh["version"] = fmt.Sprint(old["_id"])+"-r", version
	fresh["state"], fresh["submitted_at"], fresh["submission_id"] = string(models.VersionStateSubmitted), time.Now(), sid
	fresh["resubmitted_from"] = old["version"]
	_, err := coll.InsertOne(c, fresh)
	return err
}

// settleResubmit withdraws the returned version in favor of newVersion. Another resubmit may have
// done that already, which resulting_version shows; anything else (the submitter withdrew it
// first) means the new version has no returned parent, so it is removed unless a review took it.
func settleResubmit(c context.Context, coll *mongo.Collection, ref VersionRef, submitter string, newVersion int) error {
	res, err := coll.UpdateOne(c, append(ref.filter(),
		bson.E{Key: "state", Value: string(models.VersionStateReturned)},
		bson.E{Key: "submitted_by", Value: submitter}),
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "state", Value: string(models.VersionStateWithdrawn)},
			{Key: "resulting_version", Value: newVersion},
		}}})
	if err != nil || res.MatchedCount == 1 {
		return err
	}
	n, err := coll.CountDocuments(c, append(ref.filter(),
		bson.E{Key: "state", Value: string(models.VersionStateWithdrawn)},
		bson.E{Key: "resulting_version", Value: newVersion}))
	if err != nil || n == 1 {
		return err
	}
	_, err = coll.DeleteOne(c, bson.D{{Key: "record_id", Value: ref.RecordID}, {Key: "version", Value: newVersion},
		{Key: "state", Value: string(models.VersionStateSubmitted)}, {Key: "claim", Value: bson.D{{Key: "$exists", Value: false}}}})
	if err != nil {
		return err
	}
	return fmt.Errorf("%s version %d: %w", ref.RecordID, ref.Version, ErrWrongState)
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

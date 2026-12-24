package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const draftReservationCollection = "draft_reservations"

// expiredDraftCollection keeps reservations that a newer one replaced after they expired, so
// their owner can still be told. The one-draft index doesn't apply there.
const expiredDraftCollection = "expired_draft_reservations"

// ExpiredDraftRetention is how long an expired reservation can still be read.
const ExpiredDraftRetention = 30 * 24 * time.Hour

// NewRecord is the RecordID of a draft for a record that doesn't exist yet.
const NewRecord = "new"

var (
	// ErrDraftExists is returned when the user already has a live draft of this type for another
	// record. catalog-api maps it to 409 draft_exists.
	ErrDraftExists = errors.New("draft_exists")
	// ErrSlotLimit is returned when a draft would take the user over their slot limit.
	ErrSlotLimit = errors.New("slot limit reached")
	// ErrDraftInvalid is returned when a reservation is missing, expired, someone else's, or not
	// for the slot a pull-back needs.
	ErrDraftInvalid = errors.New("draft reservation is not valid")
)

// DraftReservation holds a slot for a user's unsubmitted draft. It counts toward the user's slots
// until it expires, with no cleanup job needed, and is deleted when the draft is submitted,
// discarded, or released.
type DraftReservation struct {
	ID        string    `bson:"_id"`
	UserID    string    `bson:"user_id"`
	Type      string    `bson:"type"`
	RecordID  string    `bson:"record_id"`
	SlotID    string    `bson:"slot_id"`
	ExpiresAt time.Time `bson:"expires_at"`
	CreatedAt time.Time `bson:"created_at"`
	// LastSavedAt is set by RenewDraft only, the call a save makes: never at creation and never by
	// reserving again. Nil means no save has happened.
	LastSavedAt *time.Time `bson:"last_saved_at,omitempty"`
	// ClaimedAt is set while a submission is being made from the draft; see ContextForDraft.
	ClaimedAt  *time.Time `bson:"claimed_at,omitempty"`
	ClaimToken string     `bson:"claim_token,omitempty"`
}

// draftClaimLease is how long a claim from ContextForDraft holds the draft. A submit that dies
// leaves its claim; after the lease another can take it.
const draftClaimLease = 2 * time.Minute

// DraftRequest is a request to reserve a draft slot.
type DraftRequest struct {
	UserID, EntityType string
	// RecordID is the record being edited, or NewRecord.
	RecordID string
	// SlotID carries an existing submission's slot, for revising a returned or pulled-back
	// submission. It counts once with that submission, so it works at the limit. Empty makes a
	// new slot.
	SlotID string
	TTL    time.Duration
	// Limit is the user's slot limit for the type; zero or less means none.
	Limit int
}

// EnsureDraftReservationIndexes creates the unique (user, type) index that gives a user one draft
// of each type. It must run at startup: without it concurrent reserves can each insert, and the
// one-draft rule fails open. Safe to call on every startup.
func EnsureDraftReservationIndexes(c context.Context) error {
	_, err := database.Db.Collection(draftReservationCollection).Indexes().CreateOne(c, mongo.IndexModel{
		Keys:    bson.D{{Key: "user_id", Value: 1}, {Key: "type", Value: 1}},
		Options: options.Index().SetUnique(true),
	})
	if err != nil {
		return fmt.Errorf("draft reservations: create user+type index: %w", err)
	}
	_, err = database.Db.Collection(expiredDraftCollection).Indexes().CreateOne(c, mongo.IndexModel{
		Keys:    bson.D{{Key: "expires_at", Value: 1}},
		Options: options.Index().SetExpireAfterSeconds(int32(ExpiredDraftRetention / time.Second)),
	})
	if err != nil {
		return fmt.Errorf("draft reservations: create expired TTL index: %w", err)
	}
	return nil
}

// CountSlots counts the slots a user holds for an entity type: the distinct slot IDs across open
// submissions and unexpired draft reservations.
func CountSlots(c context.Context, entityType, userID string) (int64, error) {
	collection, ok := reviewCollections[entityType]
	if !ok {
		return 0, fmt.Errorf("unknown entity type %q", entityType)
	}
	ids, err := openSubmissionIDs(c, collection, userID)
	if err != nil {
		return 0, err
	}
	cur, err := database.Db.Collection(draftReservationCollection).Find(c, bson.D{
		{Key: "user_id", Value: userID}, {Key: "type", Value: entityType},
		{Key: "expires_at", Value: bson.D{{Key: "$gt", Value: time.Now()}}}})
	if err != nil {
		return 0, err
	}
	var drafts []DraftReservation
	if err := cur.All(c, &drafts); err != nil {
		return 0, err
	}
	slots := setOf(ids)
	for _, d := range drafts {
		if slots[d.SlotID] {
			continue
		}
		// A reservation whose slot belongs to a closed submission of the user is a leak from a
		// submit whose release failed; it stops holding a slot.
		closed, err := database.Db.Collection(collection).CountDocuments(c, bson.D{{Key: "submitted_by", Value: userID},
			{Key: "$or", Value: bson.A{bson.D{{Key: "submission_id", Value: d.SlotID}}, bson.D{{Key: "_id", Value: d.SlotID}}}}})
		if err != nil {
			return 0, err
		}
		if closed == 0 {
			slots[d.SlotID] = true
		}
	}
	return int64(len(slots)), nil
}

// WithinSlotLimit runs a submission and, as with draft reservations, checks strictly: it recounts
// the user's slots afterwards and withdraws what submit made if the user is over limit
// (ErrSlotLimit). A check before the write can be passed by two racing requests; this one can't.
// submit returns the record and version it created. A limit of zero or less means none. The
// withdraw can return ErrReviewInProgress if a reviewer claims the new version in that instant;
// the user is then briefly over until the review finishes.
func WithinSlotLimit(c context.Context, entityType, userID string, limit int, submit func() (recordID string, version int, err error)) error {
	recordID, version, err := submit()
	if err != nil || limit <= 0 {
		return err
	}
	n, err := CountSlots(c, entityType, userID)
	if err == nil && n > int64(limit) {
		err = ErrSlotLimit
	}
	if err != nil {
		if werr := WithdrawSubmission(context.WithoutCancel(c), entityType, recordID, version, userID); werr != nil {
			return fmt.Errorf("%w (and withdrawing the submission failed: %v)", err, werr)
		}
	}
	return err
}

// ContextForDraft returns a context that makes the next submission take a draft reservation's
// slot, so the submission counts under the reservation and a failed release counts once. The
// reservation must be the user's, live, of this type, and not already the slot of an open
// submission: a revision of a returned submission resubmits it, it doesn't start a new one.
//
// It is single-use: one conditional write marks the reservation claimed with a token, so of
// several parallel submits (a double click) only one gets a context; the rest get ErrDraftInvalid.
// The claim holds for draftClaimLease. If the submit fails, call UnclaimDraft with the returned
// token so the draft can be submitted again at once; a claim that is never cleared (a crash) can be
// taken again after the lease. A retry after a crash between the submission and ReleaseDraft
// within the lease gets ErrDraftInvalid, so the caller finds the existing submission by its slot
// ID (the reservation's SlotID) instead of retrying.
//
// The lease bounds the submit: if the submit stalls past it before its insert, another claim can
// start and two submissions can share the slot. The caller's submit timeout must be well under
// draftClaimLease (a few seconds against two minutes).
func ContextForDraft(c context.Context, entityType, userID, reservationID string) (context.Context, string, error) {
	token := primitive.NewObjectID().Hex()
	now := time.Now()
	var d DraftReservation
	err := database.Db.Collection(draftReservationCollection).FindOneAndUpdate(c, bson.D{
		{Key: "_id", Value: reservationID}, {Key: "user_id", Value: userID}, {Key: "type", Value: entityType},
		{Key: "expires_at", Value: bson.D{{Key: "$gt", Value: now}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "claimed_at", Value: bson.D{{Key: "$exists", Value: false}}}},
			bson.D{{Key: "claimed_at", Value: bson.D{{Key: "$lt", Value: now.Add(-draftClaimLease)}}}},
		}},
	}, bson.D{{Key: "$set", Value: bson.D{{Key: "claimed_at", Value: now}, {Key: "claim_token", Value: token}}}},
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, "", ErrDraftInvalid
	}
	if err != nil {
		return nil, "", err
	}
	open, err := userHasOpenSlot(c, entityType, userID, d.SlotID)
	if err != nil || open {
		_ = UnclaimDraft(context.WithoutCancel(c), reservationID, userID, token)
		if err == nil {
			err = ErrDraftInvalid
		}
		return nil, "", err
	}
	return context.WithValue(c, slotIDKey{}, d.SlotID), token, nil
}

// UnclaimDraft clears the claim ContextForDraft made, after a submit that failed. It clears only
// the claim holding token, so a caller that lost the claim can't reopen the winner's.
func UnclaimDraft(c context.Context, reservationID, userID, token string) error {
	_, err := database.Db.Collection(draftReservationCollection).UpdateOne(c,
		bson.D{{Key: "_id", Value: reservationID}, {Key: "user_id", Value: userID}, {Key: "claim_token", Value: token}},
		bson.D{{Key: "$unset", Value: bson.D{{Key: "claimed_at", Value: ""}, {Key: "claim_token", Value: ""}}}})
	return err
}

func userHasOpenSlot(c context.Context, entityType, userID, slotID string) (bool, error) {
	ids, err := openSubmissionIDs(c, reviewCollections[entityType], userID)
	return setOf(ids)[slotID], err
}

// ReserveDraft gives the user a draft slot. A user has one draft per type: reserving again for the
// same record returns the same reservation with its expiry restarted, and for another record
// gives ErrDraftExists. An expired reservation is replaced. Like submissions, the check is strict:
// the reservation is written, the slots are recounted, and it is removed if the user is over the
// limit (ErrSlotLimit).
func ReserveDraft(c context.Context, r DraftRequest) (*DraftReservation, error) {
	if _, ok := reviewCollections[r.EntityType]; !ok {
		return nil, fmt.Errorf("unknown entity type %q", r.EntityType)
	}
	if r.UserID == "" || r.RecordID == "" || r.TTL <= 0 {
		return nil, errors.New("a draft needs a user, a record, and a positive lifetime")
	}
	if r.SlotID != "" {
		// A caller-chosen slot must be one of the user's own open submissions, or a draft could
		// share a slot it doesn't hold.
		if open, err := userHasOpenSlot(c, r.EntityType, r.UserID, r.SlotID); err != nil || !open {
			if err == nil {
				err = ErrDraftInvalid
			}
			return nil, err
		}
	}
	coll := database.Db.Collection(draftReservationCollection)
	for range 3 {
		var existing DraftReservation
		err := coll.FindOne(c, bson.D{{Key: "user_id", Value: r.UserID}, {Key: "type", Value: r.EntityType}}).Decode(&existing)
		switch {
		case err == nil && existing.ExpiresAt.After(time.Now()):
			if existing.RecordID != r.RecordID {
				return nil, ErrDraftExists
			}
			d, err := renewDraft(c, existing.ID, r.UserID, r.TTL, false)
			if errors.Is(err, ErrDraftInvalid) {
				continue // it expired between the read and the renew
			}
			return d, err
		case err == nil:
			if err := retireDraft(c, existing); err != nil {
				return nil, err
			}
			// Only the exact expired reservation is removed, so a fresh one isn't.
			if _, err := coll.DeleteOne(c, bson.D{{Key: "_id", Value: existing.ID}, {Key: "expires_at", Value: existing.ExpiresAt}}); err != nil {
				return nil, err
			}
			continue
		case !errors.Is(err, mongo.ErrNoDocuments):
			return nil, err
		}
		d, err := insertDraft(c, r)
		if mongo.IsDuplicateKeyError(err) {
			continue
		}
		return d, err
	}
	return nil, ErrConcurrentAccept
}

func insertDraft(c context.Context, r DraftRequest) (*DraftReservation, error) {
	now := time.Now()
	d := &DraftReservation{ID: primitive.NewObjectID().Hex(), UserID: r.UserID, Type: r.EntityType, RecordID: r.RecordID,
		SlotID: r.SlotID, ExpiresAt: now.Add(r.TTL), CreatedAt: now}
	if d.SlotID == "" {
		d.SlotID = newSubmissionID()
	}
	coll := database.Db.Collection(draftReservationCollection)
	if _, err := coll.InsertOne(c, d); err != nil {
		return nil, err
	}
	if r.Limit <= 0 {
		return d, nil
	}
	n, err := CountSlots(c, r.EntityType, r.UserID)
	if err == nil && n > int64(r.Limit) {
		err = ErrSlotLimit
	}
	if err != nil {
		// Remove it even if c was cancelled, or the slot would stay held until expiry.
		_, _ = coll.DeleteOne(context.WithoutCancel(c), bson.D{{Key: "_id", Value: d.ID}})
		return nil, err
	}
	return d, nil
}

func renewDraft(c context.Context, id, userID string, ttl time.Duration, saved bool) (*DraftReservation, error) {
	var d DraftReservation
	err := database.Db.Collection(draftReservationCollection).FindOneAndUpdate(c,
		bson.D{{Key: "_id", Value: id}, {Key: "user_id", Value: userID}, {Key: "expires_at", Value: bson.D{{Key: "$gt", Value: time.Now()}}}},
		bson.D{{Key: "$set", Value: renewFields(ttl, saved)}},
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrDraftInvalid
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// renewFields is what a renewal sets: the new expiry, and for a save the save time.
// Times are millisecond precision, as stored.
func renewFields(ttl time.Duration, saved bool) bson.D {
	now := time.Now()
	fields := bson.D{{Key: "expires_at", Value: now.Add(ttl)}}
	if saved {
		fields = append(fields, bson.E{Key: "last_saved_at", Value: now.Truncate(time.Millisecond)})
	}
	return fields
}

// RenewDraft restarts the expiry of a user's live reservation and records the save: saving or
// uploading in the draft.
// An expired, missing, or someone else's reservation is ErrDraftInvalid.
func RenewDraft(c context.Context, id, userID string, ttl time.Duration) (*DraftReservation, error) {
	if ttl <= 0 {
		return nil, errors.New("a draft needs a positive lifetime")
	}
	return renewDraft(c, id, userID, ttl, true)
}

// ReleaseDraft deletes a user's reservation: the draft was submitted or discarded, or the notice
// of an expired one was dismissed. Releasing one that is already gone is not an error.
func ReleaseDraft(c context.Context, id, userID string) error {
	filter := bson.D{{Key: "_id", Value: id}, {Key: "user_id", Value: userID}}
	if _, err := database.Db.Collection(draftReservationCollection).DeleteOne(c, filter); err != nil {
		return err
	}
	_, err := database.Db.Collection(expiredDraftCollection).DeleteOne(c, filter)
	return err
}

// GetLiveDraft returns a user's unexpired reservation, or ErrDraftInvalid.
func GetLiveDraft(c context.Context, id, userID string) (*DraftReservation, error) {
	var d DraftReservation
	err := database.Db.Collection(draftReservationCollection).FindOne(c, bson.D{{Key: "_id", Value: id}, {Key: "user_id", Value: userID},
		{Key: "expires_at", Value: bson.D{{Key: "$gt", Value: time.Now()}}}}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrDraftInvalid
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// PullBackSubmissionWithDraft pulls a submitter's submitted version back to revise it, if they
// hold a live reservation carrying that submission's slot. The reservation is how the revision
// draft counts without taking a second slot.
func PullBackSubmissionWithDraft(c context.Context, entityType, recordID string, version int, submitter, reservationID string) error {
	collection, ok := reviewCollections[entityType]
	if !ok {
		return fmt.Errorf("unknown entity type %q", entityType)
	}
	if submitter == "" {
		return ErrVersionNotFound
	}
	var doc struct {
		ID           string `bson:"_id"`
		SubmissionID string `bson:"submission_id"`
		SubmittedBy  string `bson:"submitted_by"`
	}
	err := database.Db.Collection(collection).FindOne(c, VersionRef{recordID, version}.filter()).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) || (err == nil && doc.SubmittedBy != submitter) {
		return ErrVersionNotFound
	}
	if err != nil {
		return err
	}
	slot := doc.SubmissionID
	if slot == "" {
		slot = doc.ID
	}
	d, err := GetLiveDraft(c, reservationID, submitter)
	if err != nil {
		return err
	}
	if d.Type != entityType || d.SlotID != slot {
		return ErrDraftInvalid
	}
	return PullBackSubmission(c, entityType, recordID, version, submitter)
}

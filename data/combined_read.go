package data

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// CombinedView is what a reviewer chooses between. It holds submitters, so only reviewers may
// see it.
type CombinedView struct {
	Current     int
	Submissions []ViewSubmission
	Slots       []ViewSlot
}

// ViewSubmission is one submitted version in a view.
type ViewSubmission struct {
	Version     int       `bson:"version"`
	SubmittedBy string    `bson:"submitted_by"`
	SubmittedAt time.Time `bson:"submitted_at"`
}

// ViewSlot is one choice. Field and Key are what a Pick names. A nil content means absent.
type ViewSlot struct {
	Field, Key string
	// Kind is value, item (on or off a list), or name (one entry per tag or property name).
	Kind      string
	Current   any
	Proposals []ViewProposal
	// LiveChanged are the versions whose base differs from the current content.
	LiveChanged []int
	NeedsChoice bool
}

// ViewProposal is one proposed content and the versions that proposed it. A Pick's Option is its
// index.
type ViewProposal struct {
	Content any
	By      []int
}

var slotKindNames = map[slotKind]string{slotValue: "value", slotItem: "item", slotName: "name"}

// ViewCombinedReview lists the record's submitted edits and the choices they ask for. A volume
// needs its current credits. A record that was never published is ErrVersionNotFound.
func ViewCombinedReview(c context.Context, entityType, recordID string, currentCredits *[]models.Credit) (*CombinedView, error) {
	ct, ok := combinedTypes[entityType]
	if !ok {
		return nil, errors.New("unknown entity type " + strconv.Quote(entityType))
	}
	if entityType == "volume" && currentCredits == nil {
		return nil, ErrCurrentCreditsRequired
	}
	var meta struct {
		Current int `bson:"current_version"`
	}
	err := database.Db.Collection(ct.metaCollection).FindOne(c, bson.D{{Key: "_id", Value: recordID}}).Decode(&meta)
	if errors.Is(err, mongo.ErrNoDocuments) || (err == nil && meta.Current == 0) {
		return nil, ErrVersionNotFound
	}
	if err != nil {
		return nil, err
	}
	versions, err := submittedVersionNumbers(c, ct, recordID)
	if err != nil {
		return nil, err
	}
	view := &CombinedView{Current: meta.Current}
	if len(versions) == 0 {
		return view, nil
	}
	in, err := loadCombinedInput(c, ct, recordID, meta.Current, versions, CombinedRequest{CurrentCredits: currentCredits})
	if err != nil {
		return nil, err
	}
	cur, err := database.Db.Collection(ct.versionCollection).Find(c, bson.D{{Key: "record_id", Value: recordID},
		{Key: "version", Value: bson.D{{Key: "$in", Value: versions}}}})
	if err != nil {
		return nil, err
	}
	if err := cur.All(c, &view.Submissions); err != nil {
		return nil, err
	}
	for _, s := range NewCombinedPlan(in).Slots {
		slot := ViewSlot{Field: s.Ref.Field, Key: s.Ref.Key, Kind: slotKindNames[s.Kind], Current: s.Current,
			LiveChanged: versionNumbers(s.LiveChanged), NeedsChoice: s.needsChoice()}
		for _, p := range s.Proposals {
			slot.Proposals = append(slot.Proposals, ViewProposal{Content: p.Content, By: versionNumbers(p.By)})
		}
		view.Slots = append(view.Slots, slot)
	}
	return view, nil
}

// versionNumbers turns the model's submission IDs back into version numbers.
func versionNumbers(ids []string) []int {
	var out []int
	for _, id := range ids {
		v, _ := strconv.Atoi(id)
		out = append(out, v)
	}
	return out
}

// SubmissionOutcome is how a submission ended in a combined review.
type SubmissionOutcome struct {
	State            models.VersionState
	ResultingVersion *int
	Note             *string
	// Records have the keys field, key, proposed, outcome, and result.
	Records []bson.M
}

// GetSubmissionOutcome returns a version's outcome to its submitter or a reviewer. Anyone else,
// and a version no combined review decided, gets ErrVersionNotFound.
func GetSubmissionOutcome(c context.Context, entityType, recordID string, version int, reader VersionReader) (*SubmissionOutcome, error) {
	ct, ok := combinedTypes[entityType]
	if !ok || (!reader.Reviewer && reader.UserID == "") {
		return nil, ErrVersionNotFound
	}
	filter := append(VersionRef{recordID, version}.filter(), bson.E{Key: "outcome", Value: bson.D{{Key: "$exists", Value: true}}})
	if !reader.Reviewer {
		filter = append(filter, bson.E{Key: "submitted_by", Value: reader.UserID})
	}
	var doc struct {
		State            models.VersionState `bson:"state"`
		ResultingVersion *int                `bson:"resulting_version"`
		Note             *string             `bson:"review_note"`
		Records          []bson.M            `bson:"outcome"`
	}
	err := database.Db.Collection(ct.versionCollection).FindOne(c, filter).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrVersionNotFound
	}
	if err != nil {
		return nil, err
	}
	return &SubmissionOutcome{State: doc.State, ResultingVersion: doc.ResultingVersion, Note: doc.Note, Records: doc.Records}, nil
}

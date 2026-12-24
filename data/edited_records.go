package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// ErrUnknownEntityType is returned for an entity type with no combined review.
var ErrUnknownEntityType = errors.New("unknown entity type")

// EditedRecord is a published record with at least one submitted edit awaiting review.
type EditedRecord struct {
	Type, RecordID, Name string
	// Current is the live version the edits are reviewed against.
	Current int
	// Submissions counts the submitted edits; OldestSubmittedAt is the earliest of them.
	Submissions       int
	OldestSubmittedAt time.Time
	// Unfinished is true while any combined plan is stored for the record. A held plan whose
	// submissions already closed is gone, so the record drops out of the list with them.
	Unfinished bool
}

// ListEditedRecords pages the published records of one type that have submitted edits, oldest
// waiting first, with the total. It names no submitter. The caller must be a reviewer.
func ListEditedRecords(c context.Context, entityType string, start int64, limit int) ([]EditedRecord, int64, error) {
	ct, ok := combinedTypes[entityType]
	if !ok {
		return nil, 0, fmt.Errorf("%w %q", ErrUnknownEntityType, entityType)
	}
	start, limit = pageWindow(start, limit)
	filter, err := excludeSoftDeleted(c, ct.metaCollection, bson.D{
		{Key: "state", Value: "submitted"}, {Key: "base_version", Value: bson.D{{Key: "$ne", Value: nil}}}})
	if err != nil {
		return nil, 0, err
	}
	coll := database.Db.Collection(ct.versionCollection)
	// ponytail: the state+submitted_at index narrows this to submitted versions, which are few at
	// any time; add {state, base_version, record_id} if the queue ever grows to tens of thousands.
	group := bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$record_id"},
		{Key: "n", Value: bson.D{{Key: "$sum", Value: 1}}}, {Key: "oldest", Value: bson.D{{Key: "$min", Value: "$submitted_at"}}}}}}
	match := bson.D{{Key: "$match", Value: filter}}

	var counted []struct {
		N int64 `bson:"n"`
	}
	cur, err := coll.Aggregate(c, bson.A{match, group, bson.D{{Key: "$count", Value: "n"}}})
	if err != nil {
		return nil, 0, err
	}
	if err := cur.All(c, &counted); err != nil {
		return nil, 0, err
	}
	if len(counted) == 0 {
		return []EditedRecord{}, 0, nil
	}
	cur, err = coll.Aggregate(c, bson.A{match, group,
		bson.D{{Key: "$sort", Value: bson.D{{Key: "oldest", Value: 1}, {Key: "_id", Value: 1}}}},
		bson.D{{Key: "$skip", Value: start}}, bson.D{{Key: "$limit", Value: limit}}},
		options.Aggregate().SetAllowDiskUse(true))
	if err != nil {
		return nil, 0, err
	}
	var groups []struct {
		ID     string    `bson:"_id"`
		N      int       `bson:"n"`
		Oldest time.Time `bson:"oldest"`
	}
	if err := cur.All(c, &groups); err != nil {
		return nil, 0, err
	}
	if len(groups) == 0 {
		return []EditedRecord{}, counted[0].N, nil
	}
	out := make([]EditedRecord, len(groups))
	ids := bson.A{}
	for i, g := range groups {
		out[i] = EditedRecord{Type: entityType, RecordID: g.ID, Submissions: g.N, OldestSubmittedAt: g.Oldest}
		ids = append(ids, g.ID)
	}
	if err := fillEdited(c, ct, entityType, out, ids); err != nil {
		return nil, 0, err
	}
	return out, counted[0].N, nil
}

// fillEdited adds each record's current version, name, and unfinished flag.
func fillEdited(c context.Context, ct combinedType, entityType string, out []EditedRecord, ids bson.A) error {
	var metas []struct {
		ID      string `bson:"_id"`
		Current int    `bson:"current_version"`
	}
	cur, err := database.Db.Collection(ct.metaCollection).Find(c, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}},
		options.Find().SetProjection(bson.D{{Key: "current_version", Value: 1}}))
	if err != nil {
		return err
	}
	if err := cur.All(c, &metas); err != nil {
		return err
	}
	current := map[string]int{}
	for _, m := range metas {
		current[m.ID] = m.Current
	}
	pairs := bson.A{}
	for i := range out {
		out[i].Current = current[out[i].RecordID]
		pairs = append(pairs, bson.D{{Key: "record_id", Value: out[i].RecordID}, {Key: "version", Value: out[i].Current}})
	}
	var live []struct {
		RecordID string `bson:"record_id"`
		Name     string `bson:"name"`
		Title    string `bson:"title"`
	}
	titled := entityType == "volume" || entityType == "license"
	cur, err = database.Db.Collection(ct.versionCollection).Find(c, bson.D{{Key: "$or", Value: pairs}},
		options.Find().SetProjection(bson.D{{Key: "record_id", Value: 1}, {Key: "name", Value: 1}, {Key: "title", Value: 1}}))
	if err != nil {
		return err
	}
	if err := cur.All(c, &live); err != nil {
		return err
	}
	names := map[string]string{}
	for _, v := range live {
		names[v.RecordID] = v.Name
		if titled {
			names[v.RecordID] = v.Title
		}
	}
	var plans []struct {
		RecordID string `bson:"record_id"`
	}
	cur, err = database.Db.Collection(combinedPlanCollection).Find(c, bson.D{{Key: "type", Value: entityType},
		{Key: "record_id", Value: bson.D{{Key: "$in", Value: ids}}}}, options.Find().SetProjection(bson.D{{Key: "record_id", Value: 1}}))
	if err != nil {
		return err
	}
	if err := cur.All(c, &plans); err != nil {
		return err
	}
	unfinished := map[string]bool{}
	for _, p := range plans {
		unfinished[p.RecordID] = true
	}
	for i := range out {
		out[i].Name, out[i].Unfinished = names[out[i].RecordID], unfinished[out[i].RecordID]
	}
	return nil
}

package data

import (
	"context"
	"fmt"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// newSubmissionID names a new submission. A resubmission keeps its submission's ID, so slots
// count each submission once however many of its versions are open at the same moment.
func newSubmissionID() string { return primitive.NewObjectID().Hex() }

type slotIDKey struct{}

// ContextWithSlotID makes the next submission written with the returned context take slotID as
// its submission ID, so a submission made from a draft reservation counts under the
// reservation's slot and a crash between the two writes counts once.
func ContextWithSlotID(c context.Context, slotID string) context.Context {
	return context.WithValue(c, slotIDKey{}, slotID)
}

// submissionIDFor is the ID a new submission gets: the slot of its draft reservation if the
// context carries one, otherwise a new one.
func submissionIDFor(c context.Context) string {
	if id, ok := c.Value(slotIDKey{}).(string); ok && id != "" {
		return id
	}
	return newSubmissionID()
}

// openSubmissionStates are the states that hold a slot: under review, or returned for changes
// (by a reviewer, or pulled back by its submitter).
var openSubmissionStates = bson.A{string(models.VersionStateSubmitted), string(models.VersionStateReturned)}

// CountOpenSubmissions counts the slots a user holds for one entity type ("volume", "publisher",
// "studio", "person", or "license"): the distinct submission IDs among their submitted and
// returned versions, new records and edits alike. A version stored before submission IDs existed
// counts under its own document ID. The count is one aggregation in the database.
func CountOpenSubmissions(c context.Context, entityType, userID string) (int64, error) {
	collection, ok := reviewCollections[entityType]
	if !ok {
		return 0, fmt.Errorf("unknown entity type %q", entityType)
	}
	return countOpenSubmissions(c, collection, userID)
}

func countOpenSubmissions(c context.Context, collection, userID string) (int64, error) {
	ids, err := openSubmissionIDs(c, collection, userID)
	return int64(len(ids)), err
}

// openSubmissionIDs are the distinct slot IDs of a user's open submissions in one collection.
func openSubmissionIDs(c context.Context, collection, userID string) ([]string, error) {
	pipeline := bson.A{
		bson.D{{Key: "$match", Value: bson.D{
			{Key: "submitted_by", Value: userID},
			{Key: "state", Value: bson.D{{Key: "$in", Value: openSubmissionStates}}},
		}}},
		bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$submission_id", "$_id"}}}}}}},
	}
	cur, err := database.Db.Collection(collection).Aggregate(c, pipeline)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cur.Close(c) }()
	var out []struct {
		ID string `bson:"_id"`
	}
	if err := cur.All(c, &out); err != nil {
		return nil, err
	}
	ids := make([]string, len(out))
	for i, o := range out {
		ids[i] = o.ID
	}
	return ids, nil
}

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
	pipeline := bson.A{
		bson.D{{Key: "$match", Value: bson.D{
			{Key: "submitted_by", Value: userID},
			{Key: "state", Value: bson.D{{Key: "$in", Value: openSubmissionStates}}},
		}}},
		bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$submission_id", "$_id"}}}}}}},
		bson.D{{Key: "$count", Value: "slots"}},
	}
	cur, err := database.Db.Collection(collection).Aggregate(c, pipeline)
	if err != nil {
		return 0, err
	}
	defer func() { _ = cur.Close(c) }()
	var out []struct {
		Slots int64 `bson:"slots"`
	}
	if err := cur.All(c, &out); err != nil {
		return 0, err
	}
	if len(out) == 0 {
		return 0, nil
	}
	return out[0].Slots, nil
}

package data

import (
	"context"
	"slices"
	"time"

	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// ListUserDrafts returns a user's reservations of one type: the live one, if any, and those that
// expired within ExpiredDraftRetention, latest expiry first. Compare ExpiresAt with the time to
// tell them apart. Reading doesn't restart an expiry.
func ListUserDrafts(c context.Context, entityType, userID string) ([]DraftReservation, error) {
	if userID == "" {
		return nil, nil
	}
	filter := bson.D{{Key: "user_id", Value: userID}, {Key: "type", Value: entityType},
		{Key: "expires_at", Value: bson.D{{Key: "$gt", Value: time.Now().Add(-ExpiredDraftRetention)}}}}
	var out []DraftReservation
	for _, name := range []string{draftReservationCollection, expiredDraftCollection} {
		cur, err := database.Db.Collection(name).Find(c, filter)
		if err != nil {
			return nil, err
		}
		var found []DraftReservation
		if err := cur.All(c, &found); err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	slices.SortFunc(out, func(a, b DraftReservation) int { return b.ExpiresAt.Compare(a.ExpiresAt) })
	// A crash between retiring and removing a reservation leaves it in both places.
	return slices.CompactFunc(out, func(a, b DraftReservation) bool { return a.ID == b.ID }), nil
}

// retireDraft keeps a copy of an expired reservation before it is replaced. Safe to repeat.
func retireDraft(c context.Context, d DraftReservation) error {
	_, err := database.Db.Collection(expiredDraftCollection).ReplaceOne(c,
		bson.D{{Key: "_id", Value: d.ID}}, d, options.Replace().SetUpsert(true))
	return err
}

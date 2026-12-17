package data

import (
	"context"
	"fmt"

	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

const contributionCollection = "contributions"

// EnsureContributionIndexes creates the indexes behind the contribution lookups by volume and by
// person. Creating an index that already exists is a no-op.
func EnsureContributionIndexes(c context.Context) error {
	for _, field := range []string{"volume_id", "person_id"} {
		if _, err := database.Db.Collection(contributionCollection).Indexes().CreateOne(c, mongo.IndexModel{
			Keys: bson.D{{Key: field, Value: 1}},
		}); err != nil {
			return fmt.Errorf("contributions: create %s index: %w", field, err)
		}
	}
	return nil
}

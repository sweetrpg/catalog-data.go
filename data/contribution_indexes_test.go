package data

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/sweetrpg/common.go/logging"
	dbconstants "github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

func TestEnsureContributionIndexesCreatesVolumeAndPersonIndexes(t *testing.T) {
	_ = os.Setenv(dbconstants.DB_URI, os.Getenv("TEST_DB_URI"))
	logging.Init()
	database.SetupDatabase()

	assert.NoError(t, EnsureContributionIndexes(t.Context()))
	assert.NoError(t, EnsureContributionIndexes(t.Context()), "a second run is a no-op")

	cur, err := database.Db.Collection(contributionCollection).Indexes().List(t.Context())
	assert.NoError(t, err)
	var specs []bson.M
	assert.NoError(t, cur.All(t.Context(), &specs))
	names := map[string]bool{}
	for _, s := range specs {
		names[s["name"].(string)] = true
	}
	assert.True(t, names["volume_id_1"])
	assert.True(t, names["person_id_1"])
}

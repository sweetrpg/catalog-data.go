package data

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	dbconstants "github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/event"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func setupCountsDB(t *testing.T) {
	t.Helper()
	_ = os.Setenv(dbconstants.DB_URI, os.Getenv("TEST_DB_URI"))
	logging.Init()
	database.SetupDatabase()
}

// addCountedPublisher submits a pending publisher and removes its rows when the test ends, so
// reruns on a persistent database start from the same totals.
func addCountedPublisher(t *testing.T, name, owner string) {
	t.Helper()
	id, err := AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: name}, owner)
	assert.NoError(t, err)
	if id == nil {
		return
	}
	t.Cleanup(func() {
		_, _ = database.Db.Collection(publisherMetaCollection).DeleteOne(context.Background(), bson.M{"_id": *id})
		_, _ = database.Db.Collection(publisherVersionCollection).DeleteMany(context.Background(), bson.M{"record_id": *id})
	})
}

func TestCountPendingMatchesTheListTotalsAndRisesWithASubmission(t *testing.T) {
	setupCountsDB(t)
	reviewer := VersionReader{UserID: "auth0|counts-reviewer", Reviewer: true}
	before, err := CountPending(t.Context(), reviewer)
	assert.NoError(t, err)
	_, publisherTotal, err := ListPendingPublishers(t.Context(), reviewer, 0, 1)
	assert.NoError(t, err)
	_, volumeTotal, err := ListPendingVolumes(t.Context(), reviewer, 0, 1)
	assert.NoError(t, err)
	assert.Equal(t, publisherTotal, before.Publisher)
	assert.Equal(t, volumeTotal, before.Volume)

	addCountedPublisher(t, "Counted Pending Press", "auth0|counts-owner")

	after, err := CountPending(t.Context(), reviewer)
	assert.NoError(t, err)
	assert.Equal(t, before.Publisher+1, after.Publisher)
	assert.Equal(t, before.Volume, after.Volume)
}

func TestCountPendingScopesANonReviewerToTheirOwn(t *testing.T) {
	setupCountsDB(t)
	owner := fmt.Sprintf("auth0|counts-scoped-%d", time.Now().UnixNano())
	addCountedPublisher(t, "Scoped Count Press", owner)
	addCountedPublisher(t, "Someone Else Press", owner+"-other")

	own, err := CountPending(t.Context(), VersionReader{UserID: owner})
	assert.NoError(t, err)
	_, noIDErr := CountPending(t.Context(), VersionReader{})

	assert.Equal(t, int64(1), own.Publisher)
	assert.ErrorIs(t, noIDErr, ErrSubmitterRequired)
}

func TestCountPendingReadsNoRecords(t *testing.T) {
	setupCountsDB(t)
	var mu sync.Mutex
	commands := map[string]int{}
	monitor := &event.CommandMonitor{Started: func(_ context.Context, e *event.CommandStartedEvent) {
		mu.Lock()
		commands[e.CommandName]++
		mu.Unlock()
	}}
	client, err := mongo.Connect(t.Context(), options.Client().ApplyURI(os.Getenv("TEST_DB_URI")).SetMonitor(monitor))
	assert.NoError(t, err)
	original := database.Db
	database.Db = client.Database(original.Name())
	defer func() {
		database.Db = original
		_ = client.Disconnect(context.Background())
	}()

	_, err = CountPending(t.Context(), VersionReader{UserID: "auth0|counts-reviewer", Reviewer: true})

	assert.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	assert.Zero(t, commands["find"], "no records are read")
	assert.Equal(t, 5, commands["aggregate"], "one count per type")
}

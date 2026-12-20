package data

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	dbconstants "github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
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

	_, err = AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Counted Pending Press"}, "auth0|counts-owner")
	assert.NoError(t, err)

	after, err := CountPending(t.Context(), reviewer)
	assert.NoError(t, err)
	assert.Equal(t, before.Publisher+1, after.Publisher)
	assert.Equal(t, before.Volume, after.Volume)
}

func TestCountPendingScopesANonReviewerToTheirOwn(t *testing.T) {
	setupCountsDB(t)
	owner := "auth0|counts-scoped-owner"
	_, err := AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Scoped Count Press"}, owner)
	assert.NoError(t, err)
	_, err = AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Someone Else Press"}, "auth0|counts-other")
	assert.NoError(t, err)

	own, err := CountPending(t.Context(), VersionReader{UserID: owner})
	assert.NoError(t, err)
	_, err = CountPending(t.Context(), VersionReader{})

	assert.Equal(t, int64(1), own.Publisher)
	assert.ErrorIs(t, err, ErrSubmitterRequired)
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

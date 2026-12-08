package data

import (
	"sync"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func (s *PendingQueriesTestSuite) TestOnlyOneHolderOfARecordAtATime() {
	t, ctx := s.T(), s.T().Context()
	record := primitive.NewObjectID().Hex()
	var wg sync.WaitGroup
	tokens := make([]string, 5)
	for i := range tokens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tokens[i], _ = ClaimRecord(ctx, "volume", record, "rev")
		}()
	}
	wg.Wait()
	var won []string
	for _, token := range tokens {
		if token != "" {
			won = append(won, token)
		}
	}
	require.Len(t, won, 1)

	_, err := ClaimRecord(ctx, "volume", record, "other")
	require.ErrorIs(t, err, ErrReviewInProgress)
	require.NoError(t, RenewRecordClaim(ctx, "volume", record, won[0]))
	again, err := ClaimRecord(ContextWithClaim(ctx, won[0]), "volume", record, "rev")
	require.NoError(t, err)
	require.Equal(t, won[0], again)

	require.NoError(t, ReleaseRecordClaim(ctx, "volume", record, "not-the-holder"))
	_, err = ClaimRecord(ctx, "volume", record, "other")
	require.ErrorIs(t, err, ErrReviewInProgress)
	require.NoError(t, ReleaseRecordClaim(ctx, "volume", record, won[0]))
	_, err = ClaimRecord(ctx, "volume", record, "other")
	require.NoError(t, err)
}

func (s *PendingQueriesTestSuite) TestAnExpiredRecordClaimCanBeTakenAndNotRenewed() {
	t, ctx := s.T(), s.T().Context()
	record := primitive.NewObjectID().Hex()
	old, err := ClaimRecord(ctx, "volume", record, "rev")
	require.NoError(t, err)
	_, err = database.Db.Collection(recordClaimCollection).UpdateOne(ctx,
		bson.M{"_id": "volume/" + record}, bson.M{"$set": bson.M{"expires_at": time.Now().Add(-time.Second)}})
	require.NoError(t, err)

	require.ErrorIs(t, RenewRecordClaim(ctx, "volume", record, old), ErrReviewInProgress)
	fresh, err := ClaimRecord(ctx, "volume", record, "other")
	require.NoError(t, err)
	require.NoError(t, ReleaseRecordClaim(ctx, "volume", record, old))
	require.NoError(t, RenewRecordClaim(ctx, "volume", record, fresh), "a late release leaves the new claim")

	cancelled, err := CancelRecordClaim(ctx, "volume", record, "admin")
	require.NoError(t, err)
	require.True(t, cancelled)
}

func (s *PendingQueriesTestSuite) TestARecordClaimAndACombinedPlanExcludeEachOther() {
	t, ctx := s.T(), s.T().Context()
	record := primitive.NewObjectID().Hex()
	_, err := database.Db.Collection(combinedPlanCollection).InsertOne(ctx,
		bson.M{"_id": "plan-" + record, "type": "volume", "record_id": record, "claim_token": "plan-token"})
	require.NoError(t, err)

	_, err = ClaimRecord(ctx, "volume", record, "rev")
	require.ErrorIs(t, err, ErrReviewInProgress)
	token, err := ClaimRecord(ContextWithClaim(ctx, "plan-token"), "volume", record, "rev")
	require.NoError(t, err, "the plan's holder may claim the record")

	require.ErrorIs(t, checkNoOtherRecordClaim(ctx, "volume", record, "another"), ErrReviewInProgress)
	require.NoError(t, checkNoOtherRecordClaim(ctx, "volume", record, token))
	_, err = database.Db.Collection(combinedPlanCollection).DeleteOne(ctx, bson.M{"_id": "plan-" + record})
	require.NoError(t, err)
}

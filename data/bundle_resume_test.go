package data

import (
	"context"
	"errors"

	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

func (s *PendingQueriesTestSuite) TestABundleRemovesAReturnedEntry() {
	t, ctx := s.T(), s.T().Context()
	publisher := s.pendingPublisher("Returned Then Removed", "alice")
	require.NoError(t, ReturnSubmission(ctx, "publisher", publisher, 1, "rev", nil))
	volumeID, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Bundle"}, "alice", nil, nil)
	require.NoError(t, err)
	volume := VersionRef{*volumeID, 1}
	token, err := StartBundle(ctx, volume, []EntryRef{{"publisher", VersionRef{publisher, 1}}}, models.AcceptRecord{}, "rev")
	require.NoError(t, err)

	require.ErrorIs(t, WithdrawSubmission(ctx, "publisher", publisher, 1, "alice"), ErrReviewInProgress)
	require.NoError(t, RemoveReturnedSubmission(ContextWithClaim(ctx, token), "publisher", publisher, 1, "rev", nil))
	got, err := GetPublisherVersion(ctx, publisher, 1, VersionReader{Reviewer: true})
	require.NoError(t, err)
	require.Equal(t, string(models.VersionStateRejected), string(got.State))
	require.NoError(t, FinishBundle(ctx, volume, token))
}

func (s *PendingQueriesTestSuite) TestABundleResumesAFirstPublicationWhosePointerNeverMoved() {
	t, ctx := s.T(), s.T().Context()
	volumeID, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Half Published"}, "alice", nil, nil)
	require.NoError(t, err)
	token, err := StartBundle(ctx, VersionRef{*volumeID, 1}, nil, models.AcceptRecord{}, "rev")
	require.NoError(t, err)
	held := ContextWithClaim(ctx, token)
	_, _, err = AcceptVolumeVersion(held, *volumeID, 1, nil, "rev", nil, nil, nil)
	require.NoError(t, err)
	_, err = database.Db.Collection(volumeMetaCollection).UpdateOne(ctx, bson.D{{Key: "_id", Value: *volumeID}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "current_version", Value: 0}}}})
	require.NoError(t, err)

	_, _, err = AcceptVolumeVersion(held, *volumeID, 1, nil, "rev", nil, nil, nil)
	require.NoError(t, err)
	got, err := GetVolume(ctx, *volumeID)
	require.NoError(t, err)
	require.NotNil(t, got)
}

func (s *PendingQueriesTestSuite) TestABundleResumesAnEditWhosePointerNeverMoved() {
	t, ctx := s.T(), s.T().Context()
	volumeID, err := AddVolume(ctx, &vo.VolumeVO{Title: "Before"})
	require.NoError(t, err)
	edit, err := CreateSubmittedVolumeVersionWithStagedAssets(ctx, *volumeID, &vo.VolumeVO{Title: "After"}, "alice", nil, nil)
	require.NoError(t, err)
	token, err := StartBundle(ctx, VersionRef{*volumeID, edit.Version}, nil, models.AcceptRecord{}, "rev")
	require.NoError(t, err)
	held := ContextWithClaim(ctx, token)

	orig := pointerMover
	s.T().Cleanup(func() { pointerMover = orig })
	pointerMover = func(context.Context, string, int, int, string) error { return errors.New("timeout") }
	_, _, err = AcceptVolumeVersion(held, *volumeID, edit.Version, nil, "rev", nil, nil, nil)
	require.Error(t, err)
	pointerMover = orig

	_, _, err = AcceptVolumeVersion(ctx, *volumeID, edit.Version, nil, "other", nil, nil, nil)
	require.ErrorIs(t, err, ErrReviewInProgress)
	_, _, err = AcceptVolumeVersion(held, *volumeID, edit.Version, nil, "rev", nil, nil, nil)
	require.NoError(t, err)
	got, err := GetVolume(ctx, *volumeID)
	require.NoError(t, err)
	require.Equal(t, "After", got.Title)
}

func (s *PendingQueriesTestSuite) TestUnfinishedBundlesStayListedAfterTheVolumeLeavesReview() {
	t, ctx := s.T(), s.T().Context()
	volumeID, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Unfinished"}, "alice", nil, nil)
	require.NoError(t, err)
	volume := VersionRef{*volumeID, 1}
	record := models.AcceptRecord{Decisions: []models.AcceptDecision{{EntryType: "volume", EntryID: *volumeID, Decision: "reject_return"}}}
	token, err := StartBundle(ctx, volume, nil, record, "rev")
	require.NoError(t, err)
	require.NoError(t, ReturnSubmission(ContextWithClaim(ctx, token), "volume", *volumeID, 1, "rev", nil))

	// Other tests leave plans behind, so look for this one.
	find := func() *UnfinishedBundle {
		listed, total, err := ListUnfinishedBundles(ctx, 0, maxPendingPageSize)
		require.NoError(t, err)
		require.EqualValues(t, len(listed), total)
		for _, b := range listed {
			if b.VersionRef == volume {
				return b
			}
		}
		return nil
	}
	listed := find()
	require.NotNil(t, listed)
	require.Equal(t, models.VersionStateReturned, listed.State)
	require.Equal(t, record, listed.Record)

	require.NoError(t, FinishBundle(ctx, volume, token))
	require.Nil(t, find())
}

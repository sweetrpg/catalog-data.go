package data

import (
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func (s *PendingQueriesTestSuite) TestABundleHoldsItsVersionsForItsTokenOnly() {
	t, ctx := s.T(), s.T().Context()
	publisher := s.pendingPublisher("Bundled", "alice")
	volumeID, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Bundle"}, "alice", nil, nil)
	require.NoError(t, err)
	volume := VersionRef{*volumeID, 1}
	entries := []EntryRef{{"publisher", VersionRef{publisher, 1}}}
	record := models.AcceptRecord{Decisions: []models.AcceptDecision{{EntryType: "publisher", EntryID: publisher, Decision: models.AcceptDecisionPublish}}}

	token, err := StartBundle(ctx, volume, entries, record, "rev")
	require.NoError(t, err)

	_, err = StartBundle(ctx, volume, entries, record, "other")
	require.ErrorIs(t, err, ErrReviewInProgress)
	_, _, err = AcceptPublisherVersion(ctx, publisher, 1, nil, "other", nil)
	require.ErrorIs(t, err, ErrReviewInProgress)
	require.ErrorIs(t, ReturnSubmission(ctx, "publisher", publisher, 1, "other", nil), ErrReviewInProgress)

	got, err := GetBundle(ctx, volume)
	require.NoError(t, err)
	require.Equal(t, token, got.Token)
	require.Equal(t, record, got.Record)

	held := ContextWithClaim(ctx, token)
	_, _, err = AcceptPublisherVersion(held, publisher, 1, nil, "rev", nil)
	require.NoError(t, err)
	_, err = GetBundle(ctx, volume)
	require.NoError(t, err, "accepting an entry keeps the volume's claim")

	require.NoError(t, FinishBundle(ctx, volume, token))
	_, err = GetBundle(ctx, volume)
	require.ErrorIs(t, err, ErrNoBundle)
}

func (s *PendingQueriesTestSuite) TestABundleThatCannotClaimEverythingClaimsNothing() {
	t, ctx := s.T(), s.T().Context()
	publisher := s.pendingPublisher("Withdrawn", "alice")
	require.NoError(t, WithdrawSubmission(ctx, "publisher", publisher, 1, "alice"))
	volumeID, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Bundle"}, "alice", nil, nil)
	require.NoError(t, err)
	volume := VersionRef{*volumeID, 1}

	_, err = StartBundle(ctx, volume, []EntryRef{{"publisher", VersionRef{publisher, 1}}}, models.AcceptRecord{}, "rev")

	require.ErrorIs(t, err, ErrWrongState)
	_, err = GetBundle(ctx, volume)
	require.ErrorIs(t, err, ErrNoBundle)
	require.NoError(t, WithdrawSubmission(ctx, "volume", *volumeID, 1, "alice"))
}

func (s *PendingQueriesTestSuite) TestAnEntryReturnedInABundleCannotBeResubmittedUntilItEnds() {
	t, ctx := s.T(), s.T().Context()
	publisher := s.pendingPublisher("Returned", "alice")
	volumeID, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Bundle"}, "alice", nil, nil)
	require.NoError(t, err)
	volume := VersionRef{*volumeID, 1}
	token, err := StartBundle(ctx, volume, []EntryRef{{"publisher", VersionRef{publisher, 1}}}, models.AcceptRecord{}, "rev")
	require.NoError(t, err)
	require.NoError(t, ReturnSubmission(ContextWithClaim(ctx, token), "publisher", publisher, 1, "rev", nil))

	_, err = ResubmitSubmission(ctx, "publisher", publisher, 1, "alice", nil)
	require.ErrorIs(t, err, ErrReviewInProgress)

	require.NoError(t, CancelBundle(ctx, volume, token))
	_, err = ResubmitSubmission(ctx, "publisher", publisher, 1, "alice", nil)
	require.NoError(t, err)
}

func (s *PendingQueriesTestSuite) TestARecordFromACancelledClaimIsNotALaterBundle() {
	t, ctx := s.T(), s.T().Context()
	volumeID, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Bundle"}, "alice", nil, nil)
	require.NoError(t, err)
	volume := VersionRef{*volumeID, 1}
	_, err = StartBundle(ctx, volume, nil, models.AcceptRecord{}, "rev")
	require.NoError(t, err)
	_, err = CancelReviewClaim(ctx, "volume", *volumeID, 1, "other")
	require.NoError(t, err)
	_, err = claimVersions(ctx, volumeVersionCollection, []VersionRef{volume}, "other")
	require.NoError(t, err)

	_, err = GetBundle(ctx, volume)

	require.ErrorIs(t, err, ErrNoBundle)
}

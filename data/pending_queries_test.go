package data

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	"github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

type PendingQueriesTestSuite struct {
	suite.Suite
}

func (s *PendingQueriesTestSuite) SetupTest() {
	_ = os.Setenv(constants.DB_URI, os.Getenv("TEST_DB_URI"))
	logging.Init()
	database.SetupDatabase()
	require.NoError(s.T(), EnsurePublisherVersioningIndexes(s.T().Context()))
	require.NoError(s.T(), EnsureVolumeVersioningIndexes(s.T().Context()))
}

func (s *PendingQueriesTestSuite) cleanup(meta, versions, id string) {
	s.T().Cleanup(func() {
		_, _ = database.Db.Collection(meta).DeleteOne(context.Background(), bson.M{"_id": id})
		_, _ = database.Db.Collection(versions).DeleteMany(context.Background(), bson.M{"record_id": id})
	})
}

func (s *PendingQueriesTestSuite) pendingPublisher(name, by string) string {
	id, err := AddPendingPublisher(s.T().Context(), &vo.PublisherVO{Name: name}, by)
	require.NoError(s.T(), err)
	s.cleanup(publisherMetaCollection, publisherVersionCollection, *id)
	return *id
}

func (s *PendingQueriesTestSuite) pendingVolume(by string, publisherID string) string {
	id, err := AddPendingVolume(s.T().Context(), &vo.VolumeVO{Title: "Vol " + by}, by, nil, nil)
	require.NoError(s.T(), err)
	s.cleanup(volumeMetaCollection, volumeVersionCollection, *id)
	_, err = database.Db.Collection(volumeVersionCollection).UpdateOne(s.T().Context(),
		bson.M{"record_id": *id}, bson.M{"$set": bson.M{"publisher_ids": []string{publisherID}}})
	require.NoError(s.T(), err)
	return *id
}

func recordIDs[V any](items []*V, id func(*V) string) []string {
	out := make([]string, len(items))
	for i, v := range items {
		out[i] = id(v)
	}
	return out
}

func (s *PendingQueriesTestSuite) TestSubmitterListsOnlyTheirOwnPendingRecords() {
	t, ctx := s.T(), s.T().Context()
	mine := s.pendingPublisher("Mine", "alice")
	theirs := s.pendingPublisher("Theirs", "bob")

	items, total, err := ListPendingPublishers(ctx, VersionReader{UserID: "alice"}, 0, 0)
	require.NoError(t, err)
	ids := recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID })
	require.Contains(t, ids, mine)
	require.NotContains(t, ids, theirs)
	require.Equal(t, int64(len(items)), total)
}

func (s *PendingQueriesTestSuite) TestReviewerListsEverySubmittersRecords() {
	t, ctx := s.T(), s.T().Context()
	a := s.pendingPublisher("A", "alice")
	b := s.pendingPublisher("B", "bob")

	items, _, err := ListPendingPublishers(ctx, VersionReader{UserID: "rev", Reviewer: true}, 0, 0)
	require.NoError(t, err)
	ids := recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID })
	require.Contains(t, ids, a)
	require.Contains(t, ids, b)
}

func (s *PendingQueriesTestSuite) TestSignedOutReaderFailsClosed() {
	s.pendingPublisher("Hidden", "alice")
	_, _, err := ListPendingPublishers(s.T().Context(), VersionReader{}, 0, 0)
	require.ErrorIs(s.T(), err, ErrSubmitterRequired)
	_, _, err = ListPendingVolumes(s.T().Context(), VersionReader{}, 0, 0)
	require.ErrorIs(s.T(), err, ErrSubmitterRequired)
}

func (s *PendingQueriesTestSuite) TestPagesWindowAndCountAgree() {
	t, ctx := s.T(), s.T().Context()
	user := fmt.Sprintf("pager-%d", os.Getpid())
	for i := 0; i < 3; i++ {
		s.pendingPublisher(fmt.Sprintf("P%d", i), user)
	}
	items, total, err := ListPendingPublishers(ctx, VersionReader{UserID: user}, 1, 1)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, int64(3), total)
}

func (s *PendingQueriesTestSuite) TestPublishedAndSecondVersionsAreNotPendingNewRecords() {
	t, ctx := s.T(), s.T().Context()
	user := fmt.Sprintf("mixed-%d", os.Getpid())
	id := s.pendingPublisher("Accepted", user)
	_, _, err := AcceptPublisherVersion(ctx, id, 1, nil, "rev", nil)
	require.NoError(t, err)

	items, total, err := ListPendingPublishers(ctx, VersionReader{UserID: user}, 0, 0)
	require.NoError(t, err)
	require.Empty(t, items)
	require.Zero(t, total)
}

func (s *PendingQueriesTestSuite) TestPendingVolumesCanBeLookedUpByReference() {
	t, ctx := s.T(), s.T().Context()
	pub := s.pendingPublisher("Ref Press", "alice")
	mine := s.pendingVolume("alice", pub)
	other := s.pendingVolume("bob", pub)

	items, _, err := ListPendingVolumesReferencing(ctx, VersionReader{UserID: "alice"}, ReferencePublisher, pub, 0, 0)
	require.NoError(t, err)
	require.Equal(t, []string{mine}, recordIDs(items, func(v *vo.VolumeVersionVO) string { return v.RecordID }))

	items, _, err = ListPendingVolumesReferencing(ctx, VersionReader{UserID: "rev", Reviewer: true}, ReferencePublisher, pub, 0, 0)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{mine, other}, recordIDs(items, func(v *vo.VolumeVersionVO) string { return v.RecordID }))

	_, _, err = ListPendingVolumesReferencing(ctx, VersionReader{UserID: "alice"}, "system", pub, 0, 0)
	require.ErrorIs(t, err, ErrUnknownReferenceKind)
}

func (s *PendingQueriesTestSuite) TestNameMatchIgnoresCaseAndHidesOthersPendingRecords() {
	t, ctx := s.T(), s.T().Context()
	name := fmt.Sprintf("Dragon Press %d", os.Getpid())
	live, err := AddPublisher(ctx, &vo.PublisherVO{Name: name, CreatedBy: "carol"})
	require.NoError(t, err)
	s.cleanup(publisherMetaCollection, publisherVersionCollection, *live)
	mine := s.pendingPublisher(name, "alice")
	theirs := s.pendingPublisher(name, "bob")

	ids := func(r VersionReader) []string {
		items, err := FindPublisherNameMatches(ctx, r, "DRAGON press "+fmt.Sprint(os.Getpid()))
		require.NoError(t, err)
		return recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID })
	}
	require.ElementsMatch(t, []string{*live, mine}, ids(VersionReader{UserID: "alice"}))
	require.ElementsMatch(t, []string{*live, mine, theirs}, ids(VersionReader{UserID: "rev", Reviewer: true}))
	require.Equal(t, []string{*live}, ids(VersionReader{}))
}

func TestPendingQueriesTestSuite(t *testing.T) {
	suite.Run(t, new(PendingQueriesTestSuite))
}

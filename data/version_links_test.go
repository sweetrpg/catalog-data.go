package data

import (
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func (s *PendingQueriesTestSuite) TestStoredLinksIncludeUnpublishedOnes() {
	t, ctx := s.T(), s.T().Context()
	publisher := s.pendingPublisher("Unpublished", "alice")
	id, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Linked", Publishers: []*vo.PublisherVO{{ID: publisher}}}, "alice", nil, nil)
	require.NoError(t, err)

	links, err := VolumeVersionLinks(ctx, *id, 1)

	require.NoError(t, err)
	require.Equal(t, []string{publisher}, links.PublisherIDs)
	missing, err := VolumeVersionLinks(ctx, *id, 9)
	require.NoError(t, err)
	require.Nil(t, missing)
}

package data

import (
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func (s *FirstPublicationTestSuite) TestReturnedVolumeKeepsItsStagedFilesAndDigests() {
	t := s.T()
	cover, digest := "alice-returned-1", "abc"
	ctx := ContextWithStagedDigests(t.Context(), &digest, []string{"def"})
	id, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Returned"}, "alice", &cover, []string{"alice-returned-2"})
	require.NoError(t, err)
	require.NoError(t, PullBackSubmission(t.Context(), "volume", *id, 1, "alice"))

	pending, err := ListPendingStagedAssetIds(t.Context())
	require.NoError(t, err)
	require.Contains(t, pending.CoverAssetIds, cover)
	require.Contains(t, pending.SampleAssetIds, "alice-returned-2")

	version, err := GetVolumeVersion(t.Context(), *id, 1, VersionReader{UserID: "alice"})
	require.NoError(t, err)
	require.Equal(t, &digest, version.StagedCoverDigest)
	require.Equal(t, []string{"def"}, version.StagedSampleDigests)
}

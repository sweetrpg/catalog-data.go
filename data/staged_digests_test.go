package data

import (
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func (s *FirstPublicationTestSuite) TestReturnedVolumeKeepsItsStagedFilesAndDigests() {
	t := s.T()
	cover, digest := "digest-owner-1", "abc"
	ctx := ContextWithStagedDigests(t.Context(), &digest, []string{"def"})
	id, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Returned"}, "digest-owner", &cover, []string{"digest-owner-2"})
	require.NoError(t, err)
	require.NoError(t, PullBackSubmission(t.Context(), "volume", *id, 1, "digest-owner"))

	pending, err := ListPendingStagedAssetIds(t.Context())
	require.NoError(t, err)
	require.Contains(t, pending.CoverAssetIds, cover)
	require.Contains(t, pending.SampleAssetIds, "digest-owner-2")

	version, err := GetVolumeVersion(t.Context(), *id, 1, VersionReader{UserID: "digest-owner"})
	require.NoError(t, err)
	require.Equal(t, &digest, version.StagedCoverDigest)
	require.Equal(t, []string{"def"}, version.StagedSampleDigests)
}

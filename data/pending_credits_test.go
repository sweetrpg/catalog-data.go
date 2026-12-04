package data

import (
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func (s *PendingQueriesTestSuite) TestAPendingVolumeKeepsItsCredits() {
	t, ctx := s.T(), s.T().Context()
	credits := []models.Credit{{PersonID: "p1", Role: "author"}}

	id, err := AddPendingVolumeWithCredits(ctx, &vo.VolumeVO{Title: "Credited"}, "alice", nil, nil, credits)
	require.NoError(t, err)

	version, err := GetVolumeVersion(ctx, *id, 1, VersionReader{UserID: "alice"})
	require.NoError(t, err)
	require.Equal(t, []vo.CreditVO{{PersonID: "p1", Role: "author"}}, version.PendingCredits)

	reviewer, err := GetVolumeVersion(ctx, *id, 1, VersionReader{UserID: "rev", Reviewer: true})
	require.NoError(t, err)
	require.Len(t, reviewer.PendingCredits, 1)
}

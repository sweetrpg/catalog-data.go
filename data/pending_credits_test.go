package data

import (
	"testing"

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

func (s *PendingQueriesTestSuite) TestASubmittedEditStoresItsCreditsAndTheirBase() {
	t, ctx := s.T(), s.T().Context()
	id, err := AddVolume(ctx, &vo.VolumeVO{Title: "Edited credits"})
	require.NoError(t, err)
	person, err := AddPerson(ctx, &vo.PersonVO{Name: "Credited"})
	require.NoError(t, err)
	_, err = AddContribution(ctx, *person, *id, "author", "editor")
	require.NoError(t, err)
	held := []models.Credit{{PersonID: *person, Role: "author"}}

	for _, tc := range []struct {
		name    string
		credits *[]models.Credit
		pending []models.Credit
		changed bool
	}{
		{"unchanged", nil, held, false},
		{"removed", &[]models.Credit{}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created, err := CreateSubmittedVolumeEdit(ctx, *id, &vo.VolumeVO{Title: "Edited " + tc.name}, "alice", nil, nil, tc.credits)
			require.NoError(t, err)

			stored, err := getVolumeVersion(ctx, *id, created.Version)
			require.NoError(t, err)
			require.Equal(t, held, stored.BaseCredits)
			require.ElementsMatch(t, tc.pending, stored.PendingCredits)
			links, err := VolumeVersionLinks(ctx, *id, created.Version)
			require.NoError(t, err)
			require.Equal(t, tc.changed, links.CreditsChanged)
			require.Empty(t, links.PendingPersonIDs, "credits already held aren't additions")
		})
	}
}

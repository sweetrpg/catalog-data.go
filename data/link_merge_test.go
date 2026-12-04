package data

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/sweetrpg/catalog-objects.go/models"
)

func TestMergeIDs(t *testing.T) {
	tests := []struct {
		name                string
		base, sub, cur      []string
		vetoAdd, vetoRemove []string
		want                []string
	}{
		{"add applies to current", []string{"a"}, []string{"a", "b"}, []string{"a", "c"}, nil, nil, []string{"a", "c", "b"}},
		{"remove applies to current", []string{"a", "b"}, []string{"a"}, []string{"a", "b", "c"}, nil, nil, []string{"a", "c"}},
		{"vetoed add is left out", []string{"a"}, []string{"a", "b"}, []string{"a"}, []string{"b"}, nil, []string{"a"}},
		{"vetoed removal keeps the item", []string{"a", "b"}, []string{"a"}, []string{"a", "b"}, nil, []string{"b"}, []string{"a", "b"}},
		{"vetoed removal never restores one removed live", []string{"a", "b"}, []string{"a"}, []string{"a"}, nil, []string{"b"}, []string{"a"}},
		{"add already live is not duplicated", []string{"a"}, []string{"a", "b"}, []string{"a", "b"}, nil, nil, []string{"a", "b"}},
		{"remove already gone is a no-op", []string{"a", "b"}, []string{"a"}, []string{"a"}, nil, nil, []string{"a"}},
		{"replace is remove plus add", []string{"a"}, []string{"b"}, []string{"a"}, nil, nil, []string{"b"}},
		{"unchanged submission keeps live changes", []string{"a"}, []string{"a"}, []string{"a", "c"}, nil, nil, []string{"a", "c"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeIDs(tt.base, tt.sub, tt.cur, setOf(tt.vetoAdd), setOf(tt.vetoRemove))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMergeCredits(t *testing.T) {
	a := models.Credit{PersonID: "p1", Role: "author"}
	b := models.Credit{PersonID: "p2", Role: "artist"}
	b2 := models.Credit{PersonID: "p2", Role: "editor"}
	c := models.Credit{PersonID: "p3", Role: "author"}

	t.Run("adds and removes against base", func(t *testing.T) {
		got := mergeCredits([]models.Credit{a, b}, []models.Credit{a, c}, []models.Credit{a, b}, LinkVetoes{})
		assert.Equal(t, []models.Credit{a, c}, got)
	})
	t.Run("credit added after submission started is not a removal", func(t *testing.T) {
		got := mergeCredits([]models.Credit{a}, []models.Credit{a}, []models.Credit{a, c}, LinkVetoes{})
		assert.Equal(t, []models.Credit{a, c}, got)
	})
	t.Run("vetoing a person drops all of that person's added credits", func(t *testing.T) {
		got := mergeCredits([]models.Credit{a}, []models.Credit{a, b, b2}, []models.Credit{a}, LinkVetoes{AddedPersonIDs: []string{"p2"}})
		assert.Equal(t, []models.Credit{a}, got)
	})
	t.Run("vetoed credit removal keeps it", func(t *testing.T) {
		got := mergeCredits([]models.Credit{a, b}, []models.Credit{a}, []models.Credit{a, b}, LinkVetoes{RemovedCredits: []models.Credit{b}})
		assert.Equal(t, []models.Credit{a, b}, got)
	})
	t.Run("vetoed removal does not restore a credit already removed live", func(t *testing.T) {
		got := mergeCredits([]models.Credit{a, b}, []models.Credit{a}, []models.Credit{a}, LinkVetoes{RemovedCredits: []models.Credit{b}})
		assert.Equal(t, []models.Credit{a}, got)
	})
}

func TestCheckVetoesFit(t *testing.T) {
	base := linkLists{Publishers: []string{"a"}, Credits: []models.Credit{{PersonID: "p1", Role: "author"}}}
	sub := linkLists{Publishers: []string{"a", "b"}, Credits: []models.Credit{{PersonID: "p2", Role: "artist"}}}

	assert.NoError(t, checkVetoesFit(base, sub, LinkVetoes{AddedPublisherIDs: []string{"b"}, AddedPersonIDs: []string{"p2"}, RemovedCredits: []models.Credit{{PersonID: "p1", Role: "author"}}}))
	assert.ErrorIs(t, checkVetoesFit(base, sub, LinkVetoes{AddedPublisherIDs: []string{"zzz"}}), ErrStaleReview)
	assert.ErrorIs(t, checkVetoesFit(base, sub, LinkVetoes{RemovedPublisherIDs: []string{"b"}}), ErrStaleReview)
	assert.ErrorIs(t, checkVetoesFit(base, sub, LinkVetoes{AddedPersonIDs: []string{"p1"}}), ErrStaleReview)
	assert.ErrorIs(t, checkVetoesFit(base, sub, LinkVetoes{RemovedCredits: []models.Credit{{PersonID: "p9", Role: "x"}}}), ErrStaleReview)
}

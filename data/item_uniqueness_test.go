package data

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	modelcore "github.com/sweetrpg/model-core.go/models"
)

func tags(names ...string) []modelcore.Tag {
	out := make([]modelcore.Tag, len(names))
	for i, n := range names {
		out[i] = modelcore.Tag{Name: n}
	}
	return out
}

func TestValidateItemsTags(t *testing.T) {
	for _, tc := range []struct {
		name    string
		next    []modelcore.Tag
		base    []modelcore.Tag
		wantErr bool
	}{
		{"distinct names", tags("a", "b"), nil, false},
		{"same name", tags("a", "a"), nil, true},
		{"case differs", tags("Fantasy", "fantasy"), nil, true},
		{"whitespace differs", tags("fantasy", " fantasy "), nil, true},
		{"same name, different values", []modelcore.Tag{{Name: "a", Value: "1"}, {Name: "a", Value: "2"}}, nil, true},
		{"repeat already on the base is tolerated", tags("a", "A"), tags("a", "A"), false},
		{"a new repeat beside an old one is refused", tags("a", "A", "b", "B"), tags("a", "A"), true},
		{"empty", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateItems(tc.next, nil, tc.base, nil)
			if !tc.wantErr {
				assert.NoError(t, err)
				return
			}
			var dup *DuplicateItemError
			require.ErrorAs(t, err, &dup)
			assert.Equal(t, "tag", dup.Kind)
			assert.True(t, errors.Is(err, ErrDuplicateItem))
		})
	}
}

func TestValidateItemsProperties(t *testing.T) {
	p := func(name, value string) modelcore.Property {
		return modelcore.Property{Name: name, Kind: "text", Value: value}
	}
	for _, tc := range []struct {
		name    string
		next    []modelcore.Property
		base    []modelcore.Property
		wantErr bool
	}{
		{"same name, different values", []modelcore.Property{p("Level", "1"), p("Level", "2")}, nil, false},
		{"name differs only by case and space, different values", []modelcore.Property{p("Level", "1"), p(" level ", "2")}, nil, false},
		{"same name and value", []modelcore.Property{p("Level", "1"), p("Level", "1")}, nil, true},
		{"name case and spacing differ, same value", []modelcore.Property{p("Level", "1"), p(" level ", "1")}, nil, true},
		{"kind doesn't make it distinct", []modelcore.Property{{Name: "a", Kind: "x", Value: "1"}, {Name: "a", Kind: "y", Value: "1"}}, nil, true},
		{"repeat already on the base is tolerated", []modelcore.Property{p("a", "1"), p("a", "1")}, []modelcore.Property{p("a", "1"), p("A", "1")}, false},
		{"different values are distinct items", []modelcore.Property{p("a", "1"), p("a", "2"), p("a", "3")}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateItems(nil, tc.next, nil, tc.base)
			if !tc.wantErr {
				assert.NoError(t, err)
				return
			}
			var dup *DuplicateItemError
			require.ErrorAs(t, err, &dup)
			assert.Equal(t, "property", dup.Kind)
		})
	}
}

func TestDuplicateItemErrorMessageNamesTheItem(t *testing.T) {
	err := &DuplicateItemError{Kind: "tag", Name: "Fantasy"}
	assert.Contains(t, err.Error(), "tag")
	assert.Contains(t, err.Error(), "Fantasy")
}

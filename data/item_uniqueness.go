package data

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/sweetrpg/catalog-objects.go/models"
	modelcore "github.com/sweetrpg/model-core.go/models"
)

// ErrDuplicateItem matches any *DuplicateItemError, so callers can map it to a 400.
var ErrDuplicateItem = errors.New("duplicate tag or property")

// DuplicateItemError reports a tag whose name repeats on a record, or a property whose name and
// value both repeat.
type DuplicateItemError struct {
	Kind  string // "tag" or "property"
	Name  string
	Value string // properties only
}

func (e *DuplicateItemError) Error() string {
	if e.Kind == "property" {
		return fmt.Sprintf("duplicate property %q with value %q", e.Name, e.Value)
	}
	return fmt.Sprintf("duplicate tag %q", e.Name)
}

func (e *DuplicateItemError) Is(target error) bool { return target == ErrDuplicateItem }

func tagKey(t modelcore.Tag) string { return strings.ToLower(strings.TrimSpace(t.Name)) }

func propertyKey(p modelcore.Property) string {
	return strings.ToLower(strings.TrimSpace(p.Name)) + "\x00" + p.Value
}

// repeats returns the keys that occur more than once.
func repeats[T any](items []T, key func(T) string) map[string]bool {
	seen, out := map[string]bool{}, map[string]bool{}
	for _, it := range items {
		k := key(it)
		if seen[k] {
			out[k] = true
		}
		seen[k] = true
	}
	return out
}

// firstNewRepeat returns the first item whose key repeats in next but not in base.
func firstNewRepeat[T any](next, base []T, key func(T) string) (T, bool) {
	inBase := repeats(base, key)
	inNext := repeats(next, key)
	for _, it := range next {
		if k := key(it); inNext[k] && !inBase[k] {
			return it, true
		}
	}
	var zero T
	return zero, false
}

// validateItems refuses a version whose tag names repeat (trimmed, ignoring case) or whose
// properties repeat by trimmed, case-insensitive name plus value. A repeat that the base
// version already has is tolerated, so a record that predates the rule stays editable; the rule
// bites only when a write adds a repeat. Pass nil bases for a new record. Reads never validate.
func validateItems(tagsNext []modelcore.Tag, propsNext []modelcore.Property, tagsBase []modelcore.Tag, propsBase []modelcore.Property) error {
	if t, ok := firstNewRepeat(tagsNext, tagsBase, tagKey); ok {
		return &DuplicateItemError{Kind: "tag", Name: t.Name}
	}
	if p, ok := firstNewRepeat(propsNext, propsBase, propertyKey); ok {
		return &DuplicateItemError{Kind: "property", Name: p.Name, Value: p.Value}
	}
	return nil
}

// validateAgainstCurrent checks next against the record's current version as the base. A record
// with no current version (never published, pointer 0) has no base, so any repeat is new.
func validateAgainstCurrent(c context.Context, recordID string, currentVersion int, next *models.VolumeVersion) error {
	var base models.VolumeVersion
	current, err := getVolumeVersion(c, recordID, currentVersion)
	if err != nil {
		return err
	}
	if current != nil {
		base = *current
	}
	return validateItems(next.Tags, next.Properties, base.Tags, base.Properties)
}

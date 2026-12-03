package data

import (
	"reflect"
	"sort"
	"strings"

	"github.com/sweetrpg/catalog-objects.go/models"
	modelcore "github.com/sweetrpg/model-core.go/models"
)

// slotKind says how a field's pieces are chosen in a combined review.
type slotKind int

const (
	// slotValue is a field chosen as one value: every field that isn't a list of items, including
	// the cover and the whole ordered sample set.
	slotValue slotKind = iota
	// slotItem is one item of a list, chosen on or off: links, credits, and properties when a
	// name repeats.
	slotItem
	// slotName is one entry per name, chosen among each proposed content: tags, and properties
	// whose names are all unique.
	slotName
)

var linkListFields = map[string]bool{"publisher_ids": true, "studio_ids": true, "license_ids": true}

// slotRef names one choice in a review: a field, and the item or name inside it. A value field's
// key is empty.
type slotRef struct{ Field, Key string }

// slotList is one field's content: keyed pieces in list order. An absent key is not in the list.
type slotList struct {
	kind slotKind
	keys []string
	by   map[string]any
}

func newSlotList(kind slotKind) *slotList { return &slotList{kind: kind, by: map[string]any{}} }

// add keeps the first piece for a key: a repeated tag name or property is one entry.
func (l *slotList) add(key string, content any) {
	if _, dup := l.by[key]; dup {
		return
	}
	l.keys = append(l.keys, key)
	l.by[key] = content
}

// fieldSet is one version's content, as the slots a review chooses between.
type fieldSet map[string]*slotList

func (f fieldSet) content(r slotRef) any {
	if l := f[r.Field]; l != nil {
		return l.by[r.Key]
	}
	return nil
}

func propertyNameKey(p modelcore.Property) string { return strings.ToLower(strings.TrimSpace(p.Name)) }

func creditKey(c models.Credit) string { return c.PersonID + "\x00" + c.Role }

// propertiesByItem reports whether properties are chosen as on/off items: a name repeats with
// different values in any of the sets. Otherwise a property name is one choice.
func propertiesByItem(sets ...[]modelcore.Property) bool {
	for _, props := range sets {
		values := map[string]string{}
		for _, p := range props {
			if v, seen := values[propertyNameKey(p)]; seen && v != p.Value {
				return true
			}
			values[propertyNameKey(p)] = p.Value
		}
	}
	return false
}

// versionFields is the content of one version that a review compares: the value of each field
// named in fields (read with get), and its credits if any.
type versionFields struct {
	fields  []string
	get     func(field string) any
	credits []models.Credit
}

// newFieldSet builds the slots of one version. propsByItem says how properties are keyed, and
// must be the same for every version in one review.
func newFieldSet(v versionFields, propsByItem bool) fieldSet {
	out := fieldSet{}
	for _, field := range v.fields {
		switch val := v.get(field).(type) {
		case []modelcore.Tag:
			l := newSlotList(slotName)
			for _, t := range val {
				l.add(tagKey(t), t)
			}
			out[field] = l
		case []modelcore.Property:
			out[field] = propertySlots(val, propsByItem)
		case []string:
			if linkListFields[field] {
				l := newSlotList(slotItem)
				for _, id := range val {
					l.add(id, true)
				}
				out[field] = l
				continue
			}
			out[field] = valueSlot(val)
		default:
			out[field] = valueSlot(val)
		}
	}
	pairSystems(out, v)
	credits := newSlotList(slotItem)
	for _, c := range v.credits {
		credits.add(creditKey(c), c)
	}
	out[creditsField] = credits
	return out
}

func valueSlot(v any) *slotList {
	l := newSlotList(slotValue)
	l.add("", v)
	return l
}

func propertySlots(props []modelcore.Property, byItem bool) *slotList {
	if byItem {
		l := newSlotList(slotItem)
		for _, p := range props {
			l.add(propertyKey(p), p)
		}
		return l
	}
	l := newSlotList(slotName)
	for _, p := range props {
		l.add(propertyNameKey(p), p)
	}
	return l
}

// sameContent compares two slot contents. A property with no kind has the kind of the content it
// is compared with, so a client that sends only name and value isn't proposing to clear it.
func sameContent(a, b any) bool {
	a, b = normalize(a), normalize(b)
	if pa, ok := a.(modelcore.Property); ok {
		if pb, ok := b.(modelcore.Property); ok {
			if pa.Kind == "" {
				pa.Kind = pb.Kind
			}
			if pb.Kind == "" {
				pb.Kind = pa.Kind
			}
			return pa == pb
		}
	}
	return reflect.DeepEqual(a, b)
}

// sortedRefs lists the slot refs of every field in a stable order: by field, then by key.
func sortedRefs(set map[slotRef]bool) []slotRef {
	refs := make([]slotRef, 0, len(set))
	for r := range set {
		refs = append(refs, r)
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Field != refs[j].Field {
			return refs[i].Field < refs[j].Field
		}
		return refs[i].Key < refs[j].Key
	})
	return refs
}

// fillPropertyKind gives a proposed property with no kind the kind of the content it replaces: the
// current one, or the one in the submission's base.
func fillPropertyKind(proposed, current, base any) any {
	p, ok := proposed.(modelcore.Property)
	if !ok || p.Kind != "" {
		return proposed
	}
	if cp, ok := current.(modelcore.Property); ok {
		p.Kind = cp.Kind
	} else if bp, ok := base.(modelcore.Property); ok {
		p.Kind = bp.Kind
	}
	return p
}

// versionFields reads one version of an entity type for a combined review.
func (cfg entityVersioningConfig[T]) versionFields(v *T) versionFields {
	fields := make([]string, 0, len(cfg.fields))
	for f := range cfg.fields {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	return versionFields{fields: fields, get: func(f string) any { return cfg.fieldValue(v, f) }}
}

// volumeVersionFields reads a volume version. Credits aren't versioned: a submission carries the
// ones it started from and proposes, and the live ones are passed in by the caller.
func volumeVersionFields(v *models.VolumeVersion, credits []models.Credit) versionFields {
	return versionFields{
		fields:  volumeVersionSubstantiveFields,
		get:     func(f string) any { return volumeVersionFieldValue(v, f) },
		credits: credits,
	}
}

// SystemSelection is a volume's systems with their display names. The two are chosen together: a
// reviewer can't take one submission's systems with another's names.
type SystemSelection struct {
	IDs    []string
	Titles map[string]string
}

// pairSystems replaces the system_ids and system_titles slots with one value slot holding both.
func pairSystems(out fieldSet, v versionFields) {
	if out["system_ids"] == nil || out["system_titles"] == nil {
		return
	}
	ids, _ := v.get("system_ids").([]string)
	titles, _ := v.get("system_titles").(map[string]string)
	out["system_ids"] = valueSlot(SystemSelection{IDs: ids, Titles: titles})
	delete(out, "system_titles")
}

// normalize makes an absent list or map and an empty one the same, so a field stored as nil and
// one stored as empty don't read as a change.
func normalize(v any) any {
	switch x := v.(type) {
	case []string:
		if x == nil {
			return []string{}
		}
	case SystemSelection:
		if x.IDs == nil {
			x.IDs = []string{}
		}
		if x.Titles == nil {
			x.Titles = map[string]string{}
		}
		return x
	}
	return v
}

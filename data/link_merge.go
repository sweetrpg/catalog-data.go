package data

import (
	"errors"
	"fmt"

	"github.com/sweetrpg/catalog-objects.go/models"
)

// ErrStaleReview is returned when a veto names a link the submission doesn't add or remove
// (compared with its stored base), so the reviewer decided on something that has changed.
// catalog-api maps it to 409 stale_review.
var ErrStaleReview = errors.New("stale_review")

// LinkVetoes are the links a reviewer refuses while accepting the rest of a volume submission.
// Vetoing an addition leaves the item out; vetoing a removal keeps the item, but never restores
// one already removed from the live version. Vetoing a person drops every credit the submission
// adds for that person; a single role isn't separately vetoable.
type LinkVetoes struct {
	AddedPublisherIDs, RemovedPublisherIDs []string
	AddedStudioIDs, RemovedStudioIDs       []string
	AddedLicenseIDs, RemovedLicenseIDs     []string
	AddedPersonIDs                         []string
	RemovedCredits                         []models.Credit
}

// linkLists is the four link lists of one version. Credits aren't versioned (contributions are
// separate documents), so a submission carries the credits it started from.
type linkLists struct {
	Publishers, Studios, Licenses []string
	Credits                       []models.Credit
}

func (v LinkVetoes) empty() bool {
	return len(v.AddedPublisherIDs)+len(v.RemovedPublisherIDs)+len(v.AddedStudioIDs)+len(v.RemovedStudioIDs)+
		len(v.AddedLicenseIDs)+len(v.RemovedLicenseIDs)+len(v.AddedPersonIDs)+len(v.RemovedCredits) == 0
}

func setOf[T comparable](items []T) map[T]bool {
	set := make(map[T]bool, len(items))
	for _, item := range items {
		set[item] = true
	}
	return set
}

// mergeList applies what submitted changed against base onto current: items added (and not
// vetoed) are appended, items removed (and not vetoed) are dropped. Changes already in current
// are no-ops, and live changes the submission didn't touch are kept.
func mergeList[T comparable](base, submitted, current []T, vetoAdd, vetoRemove map[T]bool, skipAdd func(T) bool) []T {
	inBase, inSub, inCur := setOf(base), setOf(submitted), setOf(current)
	out := make([]T, 0, len(current)+len(submitted))
	for _, item := range current {
		if inBase[item] && !inSub[item] && !vetoRemove[item] {
			continue
		}
		out = append(out, item)
	}
	for _, item := range submitted {
		if !inBase[item] && !inCur[item] && !vetoAdd[item] && (skipAdd == nil || !skipAdd(item)) {
			out = append(out, item)
			inCur[item] = true
		}
	}
	return out
}

func mergeIDs(base, submitted, current []string, vetoAdd, vetoRemove map[string]bool) []string {
	return mergeList(base, submitted, current, vetoAdd, vetoRemove, nil)
}

func mergeCredits(base, submitted, current []models.Credit, v LinkVetoes) []models.Credit {
	people := setOf(v.AddedPersonIDs)
	return mergeList(base, submitted, current, nil, setOf(v.RemovedCredits),
		func(c models.Credit) bool { return people[c.PersonID] })
}

// mergeLinks merges all four lists.
func mergeLinks(base, submitted, current linkLists, v LinkVetoes) linkLists {
	return linkLists{
		Publishers: mergeIDs(base.Publishers, submitted.Publishers, current.Publishers, setOf(v.AddedPublisherIDs), setOf(v.RemovedPublisherIDs)),
		Studios:    mergeIDs(base.Studios, submitted.Studios, current.Studios, setOf(v.AddedStudioIDs), setOf(v.RemovedStudioIDs)),
		Licenses:   mergeIDs(base.Licenses, submitted.Licenses, current.Licenses, setOf(v.AddedLicenseIDs), setOf(v.RemovedLicenseIDs)),
		Credits:    mergeCredits(base.Credits, submitted.Credits, current.Credits, v),
	}
}

// checkVetoesFit refuses a veto of something the submission doesn't change against its base.
func checkVetoesFit(base, submitted linkLists, v LinkVetoes) error {
	added := func(b, s []string) map[string]bool { return setOf(diffIDs(s, b)) }
	removed := func(b, s []string) map[string]bool { return setOf(diffIDs(b, s)) }
	addedPeople := map[string]bool{}
	for _, c := range diffList(submitted.Credits, base.Credits) {
		addedPeople[c.PersonID] = true
	}
	removedCredits := setOf(diffList(base.Credits, submitted.Credits))

	checks := []struct {
		kind  string
		vetos []string
		fits  map[string]bool
	}{
		{"added publisher", v.AddedPublisherIDs, added(base.Publishers, submitted.Publishers)},
		{"removed publisher", v.RemovedPublisherIDs, removed(base.Publishers, submitted.Publishers)},
		{"added studio", v.AddedStudioIDs, added(base.Studios, submitted.Studios)},
		{"removed studio", v.RemovedStudioIDs, removed(base.Studios, submitted.Studios)},
		{"added license", v.AddedLicenseIDs, added(base.Licenses, submitted.Licenses)},
		{"removed license", v.RemovedLicenseIDs, removed(base.Licenses, submitted.Licenses)},
		{"added person", v.AddedPersonIDs, addedPeople},
	}
	for _, c := range checks {
		for _, id := range c.vetos {
			if !c.fits[id] {
				return fmt.Errorf("%s %s: %w", c.kind, id, ErrStaleReview)
			}
		}
	}
	for _, credit := range v.RemovedCredits {
		if !removedCredits[credit] {
			return fmt.Errorf("removed credit %s/%s: %w", credit.PersonID, credit.Role, ErrStaleReview)
		}
	}
	return nil
}

func diffList[T comparable](items, minus []T) []T {
	drop := setOf(minus)
	var out []T
	for _, item := range items {
		if !drop[item] {
			out = append(out, item)
		}
	}
	return out
}

func diffIDs(items, minus []string) []string { return diffList(items, minus) }

// LinkReview is what a reviewer adds when accepting a volume whose links changed.
type LinkReview struct {
	Vetoes LinkVetoes
	// CurrentCredits are the volume's credits now; contributions aren't versioned, so the caller
	// reads them.
	CurrentCredits []models.Credit
}

// linkFields are the version fields mergeVolumeLinks takes over from the whole-field comparison.
var linkFields = map[string]bool{"publisher_ids": true, "studio_ids": true, "license_ids": true}

// mergeVolumeLinks writes the merged link lists onto derived and returns target without them, so
// the field loop doesn't also compare them whole. A selection that leaves a list out leaves it
// unmerged. Credits merge when the submission stored any.
func mergeVolumeLinks(derived, submitted, base, current *models.VolumeVersion, target []string, r LinkReview) ([]string, error) {
	b := linkLists{base.PublisherIds, base.StudioIds, base.LicenseIds, submitted.BaseCredits}
	s := linkLists{submitted.PublisherIds, submitted.StudioIds, submitted.LicenseIds, submitted.PendingCredits}
	if err := checkVetoesFit(b, s, r.Vetoes); err != nil {
		return nil, err
	}
	merged := mergeLinks(b, s, linkLists{current.PublisherIds, current.StudioIds, current.LicenseIds, r.CurrentCredits}, r.Vetoes)
	rest := target[:0:0]
	for _, f := range target {
		switch f {
		case "publisher_ids":
			derived.PublisherIds = merged.Publishers
		case "studio_ids":
			derived.StudioIds = merged.Studios
		case "license_ids":
			derived.LicenseIds = merged.Licenses
		default:
			rest = append(rest, f)
		}
	}
	derived.PendingCredits, derived.BaseCredits = merged.Credits, nil
	return rest, nil
}

package data

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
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

// ErrCurrentCreditsRequired is returned when a link review gives no current credits. Merging
// against a missing list would drop every credit the volume has.
var ErrCurrentCreditsRequired = errors.New("current credits are required to merge credits")

// ErrConcurrentAccept is returned when another accept moved the volume's current version first.
// Nothing of this accept is published; the reviewer reloads and decides again. catalog-api maps
// it to 409 stale_review.
var ErrConcurrentAccept = fmt.Errorf("another accept changed the volume: %w", ErrStaleReview)

// creditsField is the pseudo-field that selects a submission's credit changes in selectedFields.
const creditsField = "credits"

// LinkReview is what a reviewer adds when accepting a volume whose links changed.
//
// Vetoes are checked against the submission's stored base only. A live change since the base
// doesn't make a veto stale here; the review token catalog-api checks covers that.
type LinkReview struct {
	Vetoes LinkVetoes
	// CurrentCredits are the volume's credits now; contributions aren't versioned, so the caller
	// reads them. Required, and nil is refused rather than read as "no credits". A retry after a
	// crash passes the credits as they now stand: an addition already present and a removal
	// already gone are no-ops, so the merge gives the same result.
	CurrentCredits *[]models.Credit
}

// mergeVolumeLinks writes the merged link lists onto derived and returns target without them, so
// the field loop doesn't also compare them whole. A list merges only if the selection includes it
// (target) and the submission changed it. Credits merge when selectedFields is nil or names
// "credits"; otherwise they stay as they are now. An unchanged submission has PendingCredits equal
// to BaseCredits, which merges as no change.
func mergeVolumeLinks(derived, submitted, base, current *models.VolumeVersion, target, selectedFields []string, r LinkReview) ([]string, error) {
	if r.CurrentCredits == nil {
		return nil, ErrCurrentCreditsRequired
	}
	b := linkLists{base.PublisherIds, base.StudioIds, base.LicenseIds, submitted.BaseCredits}
	s := linkLists{submitted.PublisherIds, submitted.StudioIds, submitted.LicenseIds, submitted.PendingCredits}
	if err := checkVetoesFit(b, s, r.Vetoes); err != nil {
		return nil, err
	}
	merged := mergeLinks(b, s, linkLists{current.PublisherIds, current.StudioIds, current.LicenseIds, *r.CurrentCredits}, r.Vetoes)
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
	derived.BaseCredits = nil
	if selectedFields == nil || slices.Contains(selectedFields, creditsField) {
		derived.PendingCredits = merged.Credits
	} else {
		derived.PendingCredits = *r.CurrentCredits
	}
	return rest, nil
}

// firstPublicationLinks is the submission's link lists with the vetoed additions left out. A
// never-published record has no base and nothing live, so it publishes whole minus the vetoes.
func firstPublicationLinks(submitted *models.VolumeVersion, v LinkVetoes) (linkLists, error) {
	s := linkLists{submitted.PublisherIds, submitted.StudioIds, submitted.LicenseIds, submitted.PendingCredits}
	if err := checkVetoesFit(linkLists{}, s, v); err != nil {
		return linkLists{}, err
	}
	return mergeLinks(linkLists{}, s, linkLists{}, v), nil
}

// pointerMover is replaced in tests to fail the move; such tests must not use t.Parallel().
var pointerMover = moveVolumePointer

// moveVolumePointer moves a volume's current-version pointer from one version to another and
// refuses with ErrConcurrentAccept if another accept moved it first. It is the commit point of an
// accept.
func moveVolumePointer(c context.Context, id string, from, to int, actingUserID string) error {
	res, err := database.Db.Collection(volumeMetaCollection).UpdateOne(c,
		bson.D{{Key: "_id", Value: id}, {Key: "current_version", Value: from}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "current_version", Value: to},
			{Key: "updated_at", Value: time.Now()},
			{Key: "updated_by", Value: actingUserID},
		}}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrConcurrentAccept
	}
	return nil
}

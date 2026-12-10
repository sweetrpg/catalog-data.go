package data

import "context"

// StoredVolumeLinks are the ids a volume version stores. Version reads resolve publishers,
// studios, and licenses and leave out unpublished ones, so they can't show what an accept would
// link.
type StoredVolumeLinks struct {
	PublisherIDs, StudioIDs, LicenseIDs []string
	// PendingPersonIDs are the people the version's pending credits add to its base.
	PendingPersonIDs []string
	// CreditsChanged is set when an edit's pending credits differ from its base, which includes
	// removing them all. Only then does an accept apply them. Read it from the submitted version:
	// a version an accept derives has no base credits, so it reports false even after a removal.
	CreditsChanged bool
}

// VolumeVersionLinks returns what a version stores, or nil if there is no such version. It checks
// no reader: it is for a service deciding whether an accept is allowed, not for returning to users.
func VolumeVersionLinks(c context.Context, id string, version int) (*StoredVolumeLinks, error) {
	v, err := getVolumeVersion(c, id, version)
	if err != nil || v == nil {
		return nil, err
	}
	links := &StoredVolumeLinks{PublisherIDs: v.PublisherIds, StudioIDs: v.StudioIds, LicenseIDs: v.LicenseIds,
		CreditsChanged: v.BaseVersion != nil && !sameCredits(v.PendingCredits, v.BaseCredits)}
	seen := map[string]bool{}
	for _, credit := range diffList(v.PendingCredits, v.BaseCredits) {
		if !seen[credit.PersonID] {
			seen[credit.PersonID] = true
			links.PendingPersonIDs = append(links.PendingPersonIDs, credit.PersonID)
		}
	}
	return links, nil
}

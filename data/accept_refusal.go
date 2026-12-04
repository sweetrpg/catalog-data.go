package data

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/sweetrpg/catalog-objects.go/models"
)

// ErrNoChangesAccepted is returned when a single-version accept would apply nothing: every selected
// field conflicts, nothing selected differs, or the submission changes nothing. Nothing is written.
// catalog-api maps it to 400 no_changes_accepted.
var ErrNoChangesAccepted = errors.New("no_changes_accepted")

const (
	coverField   = "cover_asset_id"
	samplesField = "sample_asset_ids"
)

// withImageFields adds the image fields that have a new file to the changed fields. A staged file
// goes live under the record's own ID, so the version's asset IDs alone may not show the change.
func withImageFields(changed []string, cover, samples bool) []string {
	if cover && !slices.Contains(changed, coverField) {
		changed = append(changed, coverField)
	}
	if samples && !slices.Contains(changed, samplesField) {
		changed = append(changed, samplesField)
	}
	return changed
}

func hasStagedCover(v *models.VolumeVersion) bool {
	return v.StagedCoverAssetId != nil && *v.StagedCoverAssetId != ""
}

// changesNothing reports a submission with no field, link, image, or credit change to publish over
// current.
func changesNothing(proposed, current *models.VolumeVersion, newImages bool) bool {
	return !newImages && len(volumeVersionChangedFields(proposed, current)) == 0 &&
		sameCredits(proposed.PendingCredits, proposed.BaseCredits)
}

// StagedImagesToApply reports which of a submission's staged images AcceptVolumeVersion would apply
// for selectedFields (nil selects all): those that are selected and don't conflict. The caller
// copies only these, because copying overwrites the live files.
func StagedImagesToApply(c context.Context, id string, version int, selectedFields []string) (cover, samples bool, err error) {
	submitted, err := getVolumeVersion(c, id, version)
	if err != nil {
		return false, false, err
	}
	if submitted == nil {
		return false, false, fmt.Errorf("volume %s: version %d not found", id, version)
	}
	cover = hasStagedCover(submitted)
	samples = len(submitted.StagedSampleAssetIds) > 0
	// A first publication has nothing live to conflict with and is accepted whole.
	if submitted.BaseVersion == nil || (!cover && !samples) {
		return cover, samples, nil
	}
	meta, err := getVolumeMeta(c, id)
	if err != nil {
		return false, false, err
	}
	if meta == nil {
		return false, false, fmt.Errorf("volume %s: meta record not found", id)
	}
	base, err := getVolumeVersion(c, id, *submitted.BaseVersion)
	if err != nil {
		return false, false, err
	}
	current, err := getVolumeVersion(c, id, meta.CurrentVersion)
	if err != nil {
		return false, false, err
	}
	if base == nil || current == nil {
		return false, false, fmt.Errorf("volume %s: base or current version not found", id)
	}
	applies := func(field string) bool {
		return (selectedFields == nil || slices.Contains(selectedFields, field)) &&
			sameFieldValue(volumeVersionFieldValue(current, field), volumeVersionFieldValue(base, field))
	}
	return cover && applies(coverField), samples && applies(samplesField), nil
}

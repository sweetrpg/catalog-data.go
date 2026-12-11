package data

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/sweetrpg/catalog-objects.go/models"
)

// A volume submission's new images wait in staged files: its asset ID fields still hold the live
// values. A combined review therefore compares the staged IDs as the proposed value. A chosen one
// is published under the record's own ID (the cover as the volume ID, samples as "<id>-<n>"), the
// naming an accept uses, and the plan keeps the staged IDs so the caller can copy the files.
// Staged IDs name their uploader, so they never reach another submitter's outcome.

// ErrStagedImages is returned when ApplyCombinedReview would publish staged images: only a held
// review's caller can copy the files.
var ErrStagedImages = errors.New("staged images need a held review")

// stagedImages are the submissions' new files, by submission ID.
type stagedImages struct {
	covers  map[string]string
	samples map[string][]string
}

func stagedImagesOf(v *models.VolumeVersion) (cover string, samples []string) {
	if hasStagedCover(v) {
		cover = *v.StagedCoverAssetId
	}
	return cover, v.StagedSampleAssetIds
}

// proposeStaged makes a submission's staged files its proposed image values.
func (s *stagedImages) proposeStaged(id string, sub *combinedRead) {
	cover, samples := sub.stagedCover, sub.stagedSamples
	if cover == "" && len(samples) == 0 {
		return
	}
	get := sub.fields.get
	sub.fields.get = func(field string) any {
		switch {
		case field == coverField && cover != "":
			return cover
		case field == samplesField && len(samples) > 0:
			return samples
		}
		return get(field)
	}
	if cover != "" {
		s.covers[id] = cover
	}
	if len(samples) > 0 {
		s.samples[id] = samples
	}
}

// publishUnder replaces each staged value in the resolution with the live ID it will have, and
// records the chosen files on the plan. A submission with chosen files isn't promoted: its stored
// content doesn't name the live IDs.
func (s stagedImages) publishUnder(plan *combinedPlanDoc, res *Resolution) {
	live := map[string]any{}
	if cover, ok := resultValue(res.Result, coverField).(string); ok {
		for _, staged := range s.covers {
			if staged == cover {
				plan.CoverFrom, live[coverField] = cover, plan.RecordID
			}
		}
	}
	if samples, ok := resultValue(res.Result, samplesField).([]string); ok {
		for _, staged := range s.samples {
			if slices.Equal(staged, samples) {
				plan.SamplesFrom = samples
				ids := make([]string, len(samples))
				for i := range samples {
					ids[i] = fmt.Sprintf("%s-%d", plan.RecordID, i)
				}
				live[samplesField] = ids
			}
		}
	}
	for field, value := range live {
		res.Result[field].by[""] = value
	}
	for i := range res.Submissions {
		sr := &res.Submissions[i]
		for j, r := range sr.Records {
			if value, ok := live[r.Field]; ok {
				sr.Records[j].Result = value
			}
		}
		if res.Promoted == sr.ID && len(live) > 0 {
			res.Promoted, sr.State = "", models.VersionStatePartiallyAccepted
		}
	}
	// A kept or rejected staged value must not stay in a result either.
	for i := range res.Submissions {
		for j, r := range res.Submissions[i].Records {
			if s.isStaged(r.Result) && !s.proposedBy(res.Submissions[i].ID, r.Result) {
				res.Submissions[i].Records[j].Result = nil
			}
		}
	}
}

func resultValue(set fieldSet, field string) any {
	return set.content(slotRef{Field: field})
}

func (s stagedImages) isStaged(v any) bool {
	for id := range s.covers {
		if s.proposedBy(id, v) {
			return true
		}
	}
	for id := range s.samples {
		if s.proposedBy(id, v) {
			return true
		}
	}
	return false
}

func (s stagedImages) proposedBy(id string, v any) bool {
	switch x := v.(type) {
	case string:
		return x != "" && s.covers[id] == x
	case []string:
		return len(x) > 0 && slices.Equal(s.samples[id], x)
	}
	return false
}

func newStagedImages() stagedImages {
	return stagedImages{covers: map[string]string{}, samples: map[string][]string{}}
}

func submissionID(version int) string { return strconv.Itoa(version) }

package data

import (
	"context"

	"github.com/sweetrpg/catalog-objects.go/models"
)

type stagedDigestsKey struct{}

type stagedDigests struct {
	cover   *string
	samples []string
}

// ContextWithStagedDigests carries the SHA-256 hex digests of a submission's staged files, so a
// create stores them in the same write as the file IDs. samples is in staged sample ID order. A
// resubmission sets staged_cover_digest and staged_sample_digests in its changes instead.
func ContextWithStagedDigests(c context.Context, cover *string, samples []string) context.Context {
	return context.WithValue(c, stagedDigestsKey{}, stagedDigests{cover, samples})
}

func applyStagedDigests(c context.Context, v *models.VolumeVersion) {
	d, _ := c.Value(stagedDigestsKey{}).(stagedDigests)
	v.StagedCoverDigest, v.StagedSampleDigests = d.cover, d.samples
}

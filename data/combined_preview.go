package data

import (
	"context"
	"fmt"
	"slices"
	"strconv"
)

// PreviewContent is one field's (or one keyed entry's) content after a review.
type PreviewContent struct {
	Field, Key string
	Content    any
}

// CombinedPreview is what a decision would do, computed without storing or claiming anything.
type CombinedPreview struct {
	// Current is the version the review is against.
	Current int
	// ChangesCurrent is false when nothing differs from the current version, so no version is made.
	ChangesCurrent bool
	// Promoted is the submitted version that would go live as it is, or 0. When ChangesCurrent
	// and Promoted is 0, a derived version is made; its number is taken at publication.
	Promoted       int
	CreditsChanged bool
	// Result is the record's content after the review. Staged image IDs stay staged IDs; the
	// live IDs exist only once the review publishes.
	Result      []PreviewContent
	Submissions []SubmissionResult
}

// PreviewCombinedReview resolves a decision exactly as PlanCombinedReview would, and reports the
// result. It writes nothing and takes no claims. Errors are those of PlanCombinedReview's
// validation: ErrStaleReview, ErrChoiceRequired, ErrBadChoice, ErrModeRequired.
func PreviewCombinedReview(c context.Context, entityType, recordID string, req CombinedRequest) (*CombinedPreview, error) {
	ct, ok := combinedTypes[entityType]
	if !ok {
		return nil, fmt.Errorf("unknown entity type %q", entityType)
	}
	r, err := resolveCombined(c, ct, entityType, recordID, req)
	if err != nil {
		return nil, err
	}
	out := &CombinedPreview{Current: r.current, ChangesCurrent: r.res.ChangesCurrent, Submissions: r.res.Submissions}
	if r.res.Promoted != "" {
		out.Promoted, _ = strconv.Atoi(r.res.Promoted)
	}
	if entityType == "volume" {
		out.CreditsChanged = !sameList(r.cp.in.Current[creditsField], r.res.Result[creditsField])
	}
	fields := make([]string, 0, len(r.res.Result))
	for f := range r.res.Result {
		fields = append(fields, f)
	}
	slices.Sort(fields)
	for _, f := range fields {
		list := r.res.Result[f]
		for _, k := range list.keys {
			out.Result = append(out.Result, PreviewContent{Field: f, Key: k, Content: list.by[k]})
		}
	}
	return out, nil
}

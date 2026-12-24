package data

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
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
	// CoverFrom and SamplesFrom are the staged files the decision chooses to publish.
	CoverFrom   string
	SamplesFrom []string
	// Result is the record's content after the review, with chosen staged images under the live
	// IDs they will have.
	Result      []PreviewContent
	Submissions []SubmissionResult
}

// PreviewCombinedReview resolves a decision as PlanCombinedReview does and reports the result. It
// writes nothing and takes no claims. It refuses what PlanCombinedReview refuses without writing:
// ErrStaleReview, ErrChoiceRequired, ErrBadChoice, ErrCurrentCreditsRequired, and
// ErrReviewInProgress when a plan, a record claim, or a claim on a submitted version exists.
// A submission with nothing applied and no reject mode is not refused: its state is StateNeedsMode.
// Deliberately not checked: the entries (req.Record and req.Entries are not read, so the caller
// validates decisions such as entry_must_publish), a version number clash while the derived
// version is held (ErrConcurrentAccept), and a claim taken between this call and the real one.
func PreviewCombinedReview(c context.Context, entityType, recordID string, req CombinedRequest) (*CombinedPreview, error) {
	ct, ok := combinedTypes[entityType]
	if !ok {
		return nil, fmt.Errorf("unknown entity type %q", entityType)
	}
	r, err := resolveCombined(c, ct, entityType, recordID, req, true)
	if err != nil {
		return nil, err
	}
	if err := checkUnclaimed(c, ct, entityType, recordID, r.versions); err != nil {
		return nil, err
	}
	// The plan document is only a scratch pad for what storedPlan would record.
	scratch := &combinedPlanDoc{ID: "preview", Type: entityType, RecordID: recordID, From: r.current, To: r.current}
	r.cp.in.staged.publishUnder(scratch, r.res)
	out := &CombinedPreview{Current: r.current, ChangesCurrent: r.res.ChangesCurrent, Submissions: r.res.Submissions,
		CoverFrom: scratch.CoverFrom, SamplesFrom: scratch.SamplesFrom}
	if r.res.Promoted != "" {
		// The ID is a submitted version number, set by Resolve.
		out.Promoted, _ = strconv.Atoi(r.res.Promoted)
	} else if r.res.ChangesCurrent {
		// Builds the derived version in memory, so a current version that can't be read fails here.
		if _, err := derivedDoc(c, ct, scratch, r.res, r.cp, entityType == "volume"); err != nil {
			return nil, err
		}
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

// checkUnclaimed is ErrReviewInProgress while a plan, a record claim, or a claim on one of the
// submitted versions would stop the real review from starting. A record claim the caller holds
// (see ContextWithClaim) is its own; a plan never is.
func checkUnclaimed(c context.Context, ct combinedType, entityType, recordID string, versions []int) error {
	if err := checkNoOtherCombinedPlan(c, entityType, recordID, ""); err != nil {
		return err
	}
	if err := checkNoOtherRecordClaim(c, entityType, recordID, heldClaim(c)); err != nil {
		return err
	}
	n, err := database.Db.Collection(ct.versionCollection).CountDocuments(c, bson.D{{Key: "record_id", Value: recordID},
		{Key: "version", Value: bson.D{{Key: "$in", Value: versions}}}, {Key: "claim", Value: bson.D{{Key: "$exists", Value: true}}}})
	if err == nil && n > 0 {
		err = fmt.Errorf("%s %s: %w", entityType, recordID, ErrReviewInProgress)
	}
	return err
}

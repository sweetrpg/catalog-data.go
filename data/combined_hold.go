package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// A held combined review is for a caller with writes of its own around the commit (publishing new
// entries, copying files, credits, entry rejections):
//
//	PlanCombinedReview → caller's first steps → FenceCombinedReview (before overwriting a live
//	file) → ResumeCombinedReview → caller's last steps → FinishCombinedReview
//
// A crash anywhere leaves the plan, and repeating from GetCombinedPlan finishes it.

type planEntry struct {
	Type     string `bson:"type"`
	RecordID string `bson:"record_id"`
	Version  int    `bson:"version"`
}

// CombinedPlanInfo is a stored review that hasn't finished.
type CombinedPlanInfo struct {
	EntityType, RecordID, Reviewer string
	// Token is the plan's claim token, for ContextWithClaim.
	Token     string
	Record    models.AcceptRecord
	Entries   []EntryRef
	Submitted []int
	// From is the version reviewed and To the version the review leaves current.
	From, To int
	// Credits are a volume's credits after the review; apply them only when CreditsChanged.
	Credits        []models.Credit
	CreditsChanged bool
	// CoverFrom and SamplesFrom are the staged files the review chose. The caller copies them to
	// the volume ID and "<id>-<n>" after FenceCombinedReview and before ResumeCombinedReview.
	CoverFrom   string
	SamplesFrom []string
	// Committing means the review can no longer be cancelled.
	Committing bool
	// Abandoned means the decision never took: it was cancelled, or never got every claim. The
	// caller must write nothing for it and call ResumeCombinedReview, which drops it.
	Abandoned bool
	CreatedAt time.Time
}

func (p *combinedPlanDoc) info() *CombinedPlanInfo {
	out := &CombinedPlanInfo{EntityType: p.Type, RecordID: p.RecordID, Reviewer: p.Reviewer, Token: p.ClaimToken,
		Record: p.Record, From: p.From, To: p.To, Credits: p.Credits, CreditsChanged: p.CreditsChanged,
		CoverFrom: p.CoverFrom, SamplesFrom: p.SamplesFrom,
		Committing: p.Committing, Abandoned: p.Cancelled || (p.Held && !p.Ready), CreatedAt: p.CreatedAt}
	for _, e := range p.Entries {
		out.Entries = append(out.Entries, EntryRef{EntityType: e.Type, VersionRef: VersionRef{e.RecordID, e.Version}})
	}
	for _, cl := range p.Closings {
		out.Submitted = append(out.Submitted, cl.Version)
	}
	return out
}

// PlanCombinedReview validates the decision, stores the plan, and claims the submissions and
// req.Entries, or nothing. It publishes nothing. An entry that is neither submitted nor returned
// is ErrStaleReview; one claimed elsewhere is ErrReviewInProgress.
func PlanCombinedReview(c context.Context, entityType, recordID string, req CombinedRequest) (*CombinedPlanInfo, error) {
	for _, e := range req.Entries {
		if _, ok := reviewCollections[e.EntityType]; !ok {
			return nil, fmt.Errorf("unknown entity type %q", e.EntityType)
		}
	}
	ct, plan, err := startCombinedReview(c, entityType, recordID, req, true)
	if err != nil {
		return nil, err
	}
	if err := holdEntries(c, plan, req); err != nil {
		cancelCombined(c, ct, plan)
		return nil, claimError(err)
	}
	return plan.info(), nil
}

// holdEntries stores the decisions before claiming, so cancel can always release the claims. A
// plan cancelled meanwhile is ErrStaleReview: the caller then releases what it claimed.
func holdEntries(c context.Context, plan *combinedPlanDoc, req CombinedRequest) error {
	plan.Record = req.Record
	for _, e := range req.Entries {
		plan.Entries = append(plan.Entries, planEntry{e.EntityType, e.RecordID, e.Version})
	}
	set := func(fields bson.D) error {
		res, err := database.Db.Collection(combinedPlanCollection).UpdateOne(c,
			bson.D{{Key: "_id", Value: plan.ID}, {Key: "cancelled", Value: bson.D{{Key: "$ne", Value: true}}}},
			bson.D{{Key: "$set", Value: fields}})
		if err == nil && res.MatchedCount != 1 {
			return ErrStaleReview
		}
		return err
	}
	if err := set(bson.D{{Key: "record", Value: plan.Record}, {Key: "entries", Value: plan.Entries}}); err != nil {
		return err
	}
	if err := combinedStepHook("holding"); err != nil {
		return err
	}
	for _, e := range req.Entries {
		if err := claimStatesWith(c, reviewCollections[e.EntityType], []VersionRef{e.VersionRef}, plan.Reviewer, plan.ClaimToken,
			models.VersionStateSubmitted, models.VersionStateReturned); err != nil {
			return err
		}
	}
	plan.Ready = true
	return set(bson.D{{Key: "ready", Value: true}})
}

func releasePlanEntries(c context.Context, plan *combinedPlanDoc) {
	for _, e := range plan.Entries {
		releaseClaims(c, reviewCollections[e.Type], []VersionRef{{e.RecordID, e.Version}}, plan.ClaimToken)
	}
}

// GetCombinedPlan returns the record's unfinished review, or ErrNoCombinedPlan.
func GetCombinedPlan(c context.Context, entityType, recordID string) (*CombinedPlanInfo, error) {
	plan, _, err := findPlan(c, entityType, recordID)
	if err != nil {
		return nil, err
	}
	return plan.info(), nil
}

// ListCombinedPlans pages the unfinished reviews, oldest first, with the total. The caller must
// be a reviewer.
func ListCombinedPlans(c context.Context, start int64, limit int) ([]*CombinedPlanInfo, int64, error) {
	start, limit = pageWindow(start, limit)
	coll := database.Db.Collection(combinedPlanCollection)
	total, err := coll.CountDocuments(c, bson.D{})
	if err != nil {
		return nil, 0, err
	}
	cur, err := coll.Find(c, bson.D{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}, {Key: "_id", Value: 1}}).
		SetSkip(start).SetLimit(int64(limit)))
	if err != nil {
		return nil, 0, err
	}
	var plans []combinedPlanDoc
	if err := cur.All(c, &plans); err != nil {
		return nil, 0, err
	}
	out := make([]*CombinedPlanInfo, len(plans))
	for i := range plans {
		out[i] = plans[i].info()
	}
	return out, total, nil
}

// FenceCombinedReview stops the review from being cancelled, for a caller about to make a write
// that can't be undone. A cancelled review is ErrNoCombinedPlan; one still being planned, or
// abandoned while it was, is ErrStaleReview.
func FenceCombinedReview(c context.Context, entityType, recordID string) error {
	plan, _, err := findPlan(c, entityType, recordID)
	if err != nil {
		return err
	}
	if plan.Held && !plan.Ready {
		return fmt.Errorf("%s %s: %w", entityType, recordID, ErrStaleReview)
	}
	won, err := fencePlan(c, plan)
	if err == nil && !won {
		err = fmt.Errorf("%s %s: %w", entityType, recordID, ErrNoCombinedPlan)
	}
	return err
}

// FinishCombinedReview releases the entry claims and drops a held plan, once the review is
// published and the caller's steps are done. Before that it is ErrWrongState.
func FinishCombinedReview(c context.Context, entityType, recordID string) error {
	plan, ct, err := findPlan(c, entityType, recordID)
	if errors.Is(err, ErrNoCombinedPlan) {
		return nil
	}
	if err != nil {
		return err
	}
	open, err := database.Db.Collection(ct.versionCollection).CountDocuments(c, bson.D{{Key: "record_id", Value: recordID},
		{Key: "claim.token", Value: plan.ClaimToken}, {Key: "state", Value: string(models.VersionStateSubmitted)}})
	if err != nil {
		return err
	}
	if open > 0 || !plan.Committing {
		return fmt.Errorf("%s %s: %w", entityType, recordID, ErrWrongState)
	}
	releasePlanEntries(c, plan)
	dropPlan(c, plan.ID)
	return nil
}

// combinedLease outlasts a request; a crashed holder blocks a resume for no longer.
const combinedLease = 2 * time.Minute

// LeaseCombinedReview lets one caller at a time run a held plan's steps, whose writes outside
// this package (credits) aren't safe to run twice at once. A leased plan is
// ErrReviewInProgress. Call release when done.
func LeaseCombinedReview(c context.Context, entityType, recordID string) (release func(context.Context), err error) {
	plan, _, err := findPlan(c, entityType, recordID)
	if err != nil {
		return nil, err
	}
	token, now := primitive.NewObjectID().Hex(), time.Now()
	coll := database.Db.Collection(combinedPlanCollection)
	res, err := coll.UpdateOne(c, bson.D{{Key: "_id", Value: plan.ID}, {Key: "$or", Value: bson.A{
		bson.D{{Key: "lease_until", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "lease_until", Value: bson.D{{Key: "$lt", Value: now}}}},
	}}}, bson.D{{Key: "$set", Value: bson.D{{Key: "lease", Value: token}, {Key: "lease_until", Value: now.Add(combinedLease)}}}})
	if err != nil {
		return nil, err
	}
	if res.MatchedCount == 0 {
		return nil, fmt.Errorf("%s %s: %w", entityType, recordID, ErrReviewInProgress)
	}
	return func(c context.Context) {
		// A failed release only delays the next resume until the lease ends.
		_, _ = coll.UpdateOne(context.WithoutCancel(c), bson.D{{Key: "_id", Value: plan.ID}, {Key: "lease", Value: token}},
			bson.D{{Key: "$unset", Value: bson.D{{Key: "lease", Value: ""}, {Key: "lease_until", Value: ""}}}})
	}, nil
}

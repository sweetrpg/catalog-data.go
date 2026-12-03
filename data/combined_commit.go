package data

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	modelcore "github.com/sweetrpg/model-core.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// storedPlan turns a resolution into the plan document: the derived version (or the promoted
// submission), the pointer move, and how each submission closes.
func storedPlan(c context.Context, ct combinedType, entityType, recordID string, current int, versions []int, res *Resolution, cp *CombinedPlan, req CombinedRequest) (*combinedPlanDoc, error) {
	plan := &combinedPlanDoc{ID: newPlanID(), Type: entityType, RecordID: recordID, Reviewer: req.Reviewer, From: current, To: current, CreatedAt: time.Now()}
	switch {
	case res.Promoted != "":
		v, _ := strconv.Atoi(res.Promoted)
		plan.Promoted, plan.To = &v, v
	case res.ChangesCurrent:
		next, err := nextVersionInCollection(c, database.Db.Collection(ct.versionCollection), recordID)
		if err != nil {
			return nil, err
		}
		plan.To = next
		if plan.Derived, err = derivedDoc(c, ct, plan, res, cp, entityType == "volume"); err != nil {
			return nil, err
		}
	}
	for _, sr := range res.Submissions {
		v, _ := strconv.Atoi(sr.ID)
		cl := closingDoc{Version: v, State: string(sr.State), Note: req.Notes[v]}
		if sr.State == models.VersionStatePartiallyAccepted {
			to := plan.To
			cl.ResultingVersion = &to
		}
		for _, rec := range sr.Records {
			raw, err := bson.Marshal(rec)
			if err != nil {
				return nil, err
			}
			cl.Records = append(cl.Records, raw)
		}
		plan.Closings = append(plan.Closings, cl)
	}
	return plan, nil
}

// derivedDoc is the version a review publishes when no single submission is the result: the
// current version with the changed fields replaced, and no submitter, since it may combine several.
func derivedDoc(c context.Context, ct combinedType, plan *combinedPlanDoc, res *Resolution, cp *CombinedPlan, volume bool) (bson.M, error) {
	var raw bson.M
	err := database.Db.Collection(ct.versionCollection).FindOne(c, bson.D{{Key: "record_id", Value: plan.RecordID}, {Key: "version", Value: plan.From}}).Decode(&raw)
	if err != nil {
		return nil, err
	}
	for field, list := range res.Result {
		switch {
		case field == creditsField && !volume:
		case field == creditsField:
			raw["pending_credits"] = listValues[models.Credit](list)
			delete(raw, "base_credits")
		case !sameList(cp.in.Current[field], list):
			setRawField(raw, field, list)
		}
	}
	now := time.Now()
	for _, k := range []string{"review_note", "resulting_version", "claim", "accept_record", "submission_id", "resubmitted_from", "resubmitted_to",
		"staged_cover_asset_id", "staged_sample_asset_ids", "staged_cover_digest", "staged_sample_digests"} {
		delete(raw, k)
	}
	raw["_id"], raw["version"], raw["state"] = plan.ID+"-d", plan.To, string(models.VersionStateArchived)
	raw["base_version"], raw["submitted_by"], raw["submitted_at"] = plan.From, "", now
	raw["reviewed_by"], raw["reviewed_at"] = plan.Reviewer, now
	return raw, nil
}

func listValues[T any](l *slotList) []T {
	out := []T{}
	for _, k := range l.keys {
		out = append(out, l.by[k].(T))
	}
	return out
}

func setRawField(raw bson.M, field string, l *slotList) {
	switch {
	case l.kind == slotValue:
		if sel, ok := l.by[""].(SystemSelection); ok {
			raw["system_ids"], raw["system_titles"] = sel.IDs, sel.Titles
			return
		}
		raw[field] = l.by[""]
	case field == "tags":
		raw[field] = listValues[modelcore.Tag](l)
	case field == "properties":
		raw[field] = listValues[modelcore.Property](l)
	default:
		raw[field] = append([]string{}, l.keys...)
	}
}

func sameList(a, b *slotList) bool {
	if a == nil || b == nil {
		return a == b
	}
	return equalFieldSets(fieldSet{"f": a}, fieldSet{"f": b})
}

// moveMetaPointer moves a record's current-version pointer from one version to another, only if
// it is still on from. It does nothing if the pointer is already on to, so a resumed review agrees.
func moveMetaPointer(c context.Context, metaCollection, id string, from, to int, by string) error {
	res, err := database.Db.Collection(metaCollection).UpdateOne(c,
		bson.D{{Key: "_id", Value: id}, {Key: "current_version", Value: from}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "current_version", Value: to}, {Key: "updated_at", Value: time.Now()}, {Key: "updated_by", Value: by}}}})
	if err != nil || res.MatchedCount == 1 {
		return err
	}
	var meta struct {
		Current int `bson:"current_version"`
	}
	if err := database.Db.Collection(metaCollection).FindOne(c, bson.D{{Key: "_id", Value: id}}).Decode(&meta); err != nil {
		return err
	}
	if meta.Current == to {
		return nil
	}
	return ErrConcurrentAccept
}

// finishCombinedReview runs the writes of a stored plan. Every step is safe to repeat. The pointer
// move is the commit point: a loser of that race (ErrConcurrentAccept) undoes what it wrote.
func finishCombinedReview(c context.Context, ct combinedType, plan *combinedPlanDoc) (*CombinedResult, error) {
	versions := database.Db.Collection(ct.versionCollection)
	now := time.Now()
	switch {
	case plan.Promoted != nil:
		if err := setPlanVersionState(c, versions, plan, *plan.Promoted, models.VersionStateLive, now); err != nil {
			return nil, err
		}
	case plan.Derived != nil:
		if _, err := versions.InsertOne(c, plan.Derived); err != nil && !mongo.IsDuplicateKeyError(err) {
			return nil, err
		}
	}
	if err := combinedStepHook("written"); err != nil {
		return nil, err
	}
	if plan.To != plan.From {
		if !plan.Committed {
			if err := moveMetaPointer(c, ct.metaCollection, plan.RecordID, plan.From, plan.To, plan.Reviewer); err != nil {
				if errors.Is(err, ErrConcurrentAccept) {
					cancelCombined(c, ct, plan)
				}
				return nil, err
			}
			if _, err := database.Db.Collection(combinedPlanCollection).UpdateOne(c, bson.D{{Key: "_id", Value: plan.ID}},
				bson.D{{Key: "$set", Value: bson.D{{Key: "committed", Value: true}}}}); err != nil {
				return nil, err
			}
			plan.Committed = true
		}
		if err := combinedStepHook("moved"); err != nil {
			return nil, err
		}
		if err := publishOnPointer(c, ct, versions, plan, now); err != nil {
			return nil, err
		}
	}
	if err := combinedStepHook("published"); err != nil {
		return nil, err
	}
	result := &CombinedResult{PlanID: plan.ID, Version: plan.To}
	for _, cl := range plan.Closings {
		if err := closePlanSubmission(c, versions, plan, cl, now); err != nil {
			return nil, err
		}
		result.Submissions = append(result.Submissions, ClosedSubmission{Version: cl.Version, State: models.VersionState(cl.State), ResultingVersion: cl.ResultingVersion})
	}
	if err := combinedStepHook("closed"); err != nil {
		return nil, err
	}
	dropPlan(c, plan.ID)
	return result, nil
}

// publishOnPointer makes the new version live and archives the old one, if the pointer is still on
// the new version. If another change moved it on after this review committed, those two versions
// are already in their final states, and the derived version stays as it is.
func publishOnPointer(c context.Context, ct combinedType, versions *mongo.Collection, plan *combinedPlanDoc, now time.Time) error {
	var meta struct {
		Current int `bson:"current_version"`
	}
	if err := database.Db.Collection(ct.metaCollection).FindOne(c, bson.D{{Key: "_id", Value: plan.RecordID}}).Decode(&meta); err != nil {
		return err
	}
	if meta.Current != plan.To {
		return nil
	}
	if plan.Derived != nil {
		if err := setPlanVersionState(c, versions, plan, plan.To, models.VersionStateLive, now); err != nil {
			return err
		}
	}
	return setPlanVersionState(c, versions, plan, plan.From, models.VersionStateArchived, now)
}

// setPlanVersionState sets a version's state, finding it by number except for a derived version,
// which has the plan's own ID. It is a no-op once the state is set.
func setPlanVersionState(c context.Context, versions *mongo.Collection, plan *combinedPlanDoc, version int, state models.VersionState, now time.Time) error {
	set := bson.D{{Key: "state", Value: string(state)}}
	if state == models.VersionStateLive && plan.Promoted != nil && *plan.Promoted == version {
		set = append(set, bson.E{Key: "reviewed_by", Value: plan.Reviewer}, bson.E{Key: "reviewed_at", Value: now})
	}
	_, err := versions.UpdateOne(c, bson.D{{Key: "record_id", Value: plan.RecordID}, {Key: "version", Value: version}}, bson.D{{Key: "$set", Value: set}})
	return err
}

// closePlanSubmission writes a submission's final state and outcome record. It matches the
// submission while it is still submitted (or already in its final state, for a repeat or a
// promoted submission), so a repeat changes nothing.
func closePlanSubmission(c context.Context, versions *mongo.Collection, plan *combinedPlanDoc, cl closingDoc, now time.Time) error {
	set := bson.D{{Key: "state", Value: cl.State}, {Key: "reviewed_by", Value: plan.Reviewer}, {Key: "reviewed_at", Value: now},
		{Key: "outcome", Value: cl.Records}}
	if cl.Note != nil {
		set = append(set, bson.E{Key: "review_note", Value: *cl.Note})
	}
	if cl.ResultingVersion != nil {
		set = append(set, bson.E{Key: "resulting_version", Value: *cl.ResultingVersion})
	}
	_, err := versions.UpdateOne(c, bson.D{{Key: "record_id", Value: plan.RecordID}, {Key: "version", Value: cl.Version},
		{Key: "state", Value: bson.D{{Key: "$in", Value: bson.A{string(models.VersionStateSubmitted), cl.State}}}}},
		bson.D{{Key: "$set", Value: set}, {Key: "$unset", Value: bson.D{{Key: "claim", Value: ""}}}})
	return err
}

func findPlan(c context.Context, entityType, recordID string) (*combinedPlanDoc, combinedType, error) {
	ct, ok := combinedTypes[entityType]
	if !ok {
		return nil, ct, fmt.Errorf("unknown entity type %q", entityType)
	}
	var plan combinedPlanDoc
	err := database.Db.Collection(combinedPlanCollection).FindOne(c, bson.D{{Key: "type", Value: entityType}, {Key: "record_id", Value: recordID}}).Decode(&plan)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ct, ErrNoCombinedPlan
	}
	return &plan, ct, err
}

// ResumeCombinedReview finishes a review a crash interrupted, for any reviewer. It re-claims the
// submissions if the crash came before that, and repeats every step. If another change moved the
// record's current version meanwhile it returns ErrConcurrentAccept after undoing the plan.
func ResumeCombinedReview(c context.Context, entityType, recordID string) (*CombinedResult, error) {
	plan, ct, err := findPlan(c, entityType, recordID)
	if err != nil {
		return nil, err
	}
	if plan.ClaimToken == "" {
		token, err := claimVersions(c, ct.versionCollection, plan.submittedRefs(), plan.Reviewer)
		if err != nil && !errors.Is(err, ErrReviewInProgress) {
			return nil, claimError(err)
		}
		plan.ClaimToken = token
		_, _ = database.Db.Collection(combinedPlanCollection).UpdateOne(c, bson.D{{Key: "_id", Value: plan.ID}},
			bson.D{{Key: "$set", Value: bson.D{{Key: "claim_token", Value: token}}}})
	}
	return finishCombinedReview(c, ct, plan)
}

// CancelCombinedReview abandons a review that hasn't published. Once the pointer has moved the
// review can only be completed (ErrWrongState).
func CancelCombinedReview(c context.Context, entityType, recordID string) error {
	plan, ct, err := findPlan(c, entityType, recordID)
	if err != nil {
		return err
	}
	var meta struct {
		Current int `bson:"current_version"`
	}
	if err := database.Db.Collection(ct.metaCollection).FindOne(c, bson.D{{Key: "_id", Value: recordID}}).Decode(&meta); err != nil {
		return err
	}
	if plan.Committed || (plan.To != plan.From && meta.Current == plan.To) {
		return fmt.Errorf("%s %s: %w", entityType, recordID, ErrWrongState)
	}
	cancelCombined(c, ct, plan)
	return nil
}

// cancelCombined undoes an unpublished plan: the derived version is removed, a promoted
// submission goes back to submitted, claims are released, and the plan is dropped.
func cancelCombined(c context.Context, ct combinedType, plan *combinedPlanDoc) {
	c = context.WithoutCancel(c)
	versions := database.Db.Collection(ct.versionCollection)
	if plan.Derived != nil {
		_, _ = versions.DeleteOne(c, bson.D{{Key: "_id", Value: plan.ID + "-d"}, {Key: "state", Value: string(models.VersionStateArchived)}})
	}
	if plan.Promoted != nil {
		_, _ = versions.UpdateOne(c, bson.D{{Key: "record_id", Value: plan.RecordID}, {Key: "version", Value: *plan.Promoted},
			{Key: "state", Value: string(models.VersionStateLive)}},
			bson.D{{Key: "$set", Value: bson.D{{Key: "state", Value: string(models.VersionStateSubmitted)}}},
				{Key: "$unset", Value: bson.D{{Key: "reviewed_by", Value: ""}, {Key: "reviewed_at", Value: ""}}}})
	}
	if plan.ClaimToken != "" {
		releaseClaims(c, ct.versionCollection, plan.submittedRefs(), plan.ClaimToken)
	}
	dropPlan(c, plan.ID)
}

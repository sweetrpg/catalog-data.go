package data

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	modelcore "github.com/sweetrpg/model-core.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// storedPlan turns a resolution into the plan document: the derived version (or the promoted
// submission), the pointer move, and how each submission closes.
func storedPlan(c context.Context, ct combinedType, entityType, recordID string, current int, versions []int, res *Resolution, cp *CombinedPlan, req CombinedRequest) (*combinedPlanDoc, error) {
	plan := &combinedPlanDoc{ID: newPlanID(), Type: entityType, RecordID: recordID, Reviewer: req.Reviewer, From: current, To: current, CreatedAt: time.Now()}
	cp.in.staged.publishUnder(plan, res)
	switch {
	case res.Promoted != "":
		v, _ := strconv.Atoi(res.Promoted)
		plan.Promoted, plan.To = &v, v
	case res.ChangesCurrent:
		if err := holdDerived(c, ct, plan, res, cp, entityType == "volume"); err != nil {
			return nil, err
		}
	}
	if entityType == "volume" {
		list := res.Result[creditsField]
		if plan.CreditsChanged = !sameList(cp.in.Current[creditsField], list); plan.CreditsChanged && list != nil {
			plan.Credits = listValues[models.Credit](list)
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

// holdDerived inserts the derived version, archived, before the plan is stored, so its number is
// held: a number is taken with the insert, retrying if another version has it. Until the pointer
// moves it is an archived version with no submitter, and only its content reveals what is coming.
// A crash between this insert and the plan's leaves such a version with no plan; it is harmless (a
// later review takes the next number) and can be deleted by its "-d" ID suffix.
func holdDerived(c context.Context, ct combinedType, plan *combinedPlanDoc, res *Resolution, cp *CombinedPlan, volume bool) error {
	coll := database.Db.Collection(ct.versionCollection)
	for range 3 {
		next, err := nextVersionInCollection(c, coll, plan.RecordID)
		if err != nil {
			return err
		}
		plan.To = next
		if plan.Derived, err = derivedDoc(c, ct, plan, res, cp, volume); err != nil {
			return err
		}
		if _, err := coll.InsertOne(c, plan.Derived); err != nil {
			if mongo.IsDuplicateKeyError(err) {
				continue
			}
			return err
		}
		taken, err := numberTaken(c, coll, plan.RecordID, next, plan.ID+"-d")
		if !taken || err != nil {
			return err
		}
		dropDerived(c, ct, plan)
	}
	return ErrConcurrentAccept
}

// numberTaken reports whether a version that must be respected holds number v. Another review's
// held derived version with a larger ID doesn't count: of two reviews that picked one number, the
// one with the smaller ID keeps it and the other backs off, so they can't both give way. This
// relies on the unique (record_id, version) index in production to keep an orphaned held version
// (see holdDerived) from sharing a number with a plan's; without it, as in the test database, the
// two can coexist until the orphan is deleted.
func numberTaken(c context.Context, coll *mongo.Collection, recordID string, v int, myID string) (bool, error) {
	cur, err := coll.Find(c, bson.D{{Key: "record_id", Value: recordID}, {Key: "version", Value: v},
		{Key: "_id", Value: bson.D{{Key: "$ne", Value: myID}}}}, options.Find().SetProjection(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return false, err
	}
	var others []struct {
		ID string `bson:"_id"`
	}
	if err := cur.All(c, &others); err != nil {
		return false, err
	}
	for _, o := range others {
		if !strings.HasSuffix(o.ID, "-d") || o.ID <= myID {
			return true, nil
		}
	}
	return false, nil
}

func dropDerived(c context.Context, ct combinedType, plan *combinedPlanDoc) {
	if plan.Derived != nil {
		_, _ = database.Db.Collection(ct.versionCollection).DeleteOne(context.WithoutCancel(c),
			bson.D{{Key: "_id", Value: plan.ID + "-d"}, {Key: "state", Value: string(models.VersionStateArchived)}})
	}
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
	resetToDerived(raw, plan, now)
	raw["reviewed_by"], raw["reviewed_at"] = plan.Reviewer, now
	return raw, nil
}

// resetToDerived turns a copy of the current version's document into the derived version: it
// drops the review and submission bookkeeping and the submitter, including the submitter's name.
func resetToDerived(raw bson.M, plan *combinedPlanDoc, now time.Time) {
	for _, k := range []string{"review_note", "resulting_version", "claim", "accept_record", "submission_id", "resubmitted_from", "resubmitted_to",
		"outcome", "staged_cover_asset_id", "staged_sample_asset_ids", "staged_cover_digest", "staged_sample_digests"} {
		delete(raw, k)
	}
	raw["_id"], raw["version"], raw["state"] = plan.ID+"-d", plan.To, string(models.VersionStateArchived)
	raw["base_version"], raw["submitted_by"], raw["submitted_at"] = plan.From, "", now
	delete(raw, "submitted_by_name")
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

// pointerState is what a record's meta says: the current version, and the plans whose pointer move
// it took. A plan ID is recorded in the same write that moves the pointer, so "did this review
// commit" has an exact answer, whatever else changed the record since.
type pointerState struct {
	Current int      `bson:"current_version"`
	Plans   []string `bson:"combined_plans"`
}

func readPointer(c context.Context, ct combinedType, recordID string) (pointerState, error) {
	var st pointerState
	err := database.Db.Collection(ct.metaCollection).FindOne(c, bson.D{{Key: "_id", Value: recordID}}).Decode(&st)
	return st, err
}

// moveMetaPointer moves the pointer from one version to another, only if it is still on from, and
// records the plan in the same write. If the plan's move already happened (a resume) it does
// nothing. A pointer anywhere else is ErrConcurrentAccept.
func moveMetaPointer(c context.Context, ct combinedType, plan *combinedPlanDoc) error {
	res, err := database.Db.Collection(ct.metaCollection).UpdateOne(c,
		bson.D{{Key: "_id", Value: plan.RecordID}, {Key: "current_version", Value: plan.From}},
		bson.D{
			{Key: "$set", Value: bson.D{{Key: "current_version", Value: plan.To}, {Key: "updated_at", Value: time.Now()}, {Key: "updated_by", Value: plan.Reviewer}}},
			{Key: "$push", Value: bson.D{{Key: "combined_plans", Value: bson.D{{Key: "$each", Value: bson.A{plan.ID}}, {Key: "$slice", Value: -50}}}}},
		})
	if err != nil || res.MatchedCount == 1 {
		return err
	}
	if moved, err := planMoved(c, ct, plan); err != nil || moved {
		return err
	}
	return ErrConcurrentAccept
}

func planMoved(c context.Context, ct combinedType, plan *combinedPlanDoc) (bool, error) {
	st, err := readPointer(c, ct, plan.RecordID)
	return slices.Contains(st.Plans, plan.ID), err
}

// fencePlan marks the plan committing, unless a cancel got there first. Exactly one of a cancel and
// a commit wins, so a cancel can't delete the version a finishing review just made current.
func fencePlan(c context.Context, plan *combinedPlanDoc) (bool, error) {
	res, err := database.Db.Collection(combinedPlanCollection).UpdateOne(c,
		bson.D{{Key: "_id", Value: plan.ID}, {Key: "cancelled", Value: bson.D{{Key: "$ne", Value: true}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "committing", Value: true}}}})
	return err == nil && res.MatchedCount == 1, err
}

// finishCombinedReview runs the writes of a stored plan. Every step is safe to repeat. The pointer
// move is the commit point, fenced against a cancel; a review that loses the pointer race
// (ErrConcurrentAccept) undoes what it wrote.
//
// A promoted submission is set live before the pointer moves, as the single-version accept does,
// so a reader may briefly see two live versions and none is ever missing.
func finishCombinedReview(c context.Context, ct combinedType, plan *combinedPlanDoc) (*CombinedResult, error) {
	versions := database.Db.Collection(ct.versionCollection)
	now := time.Now()
	// Only a still-submitted version is set live: a resumed held plan may find it archived by a
	// later edit, and it must stay so.
	if plan.Promoted != nil {
		if err := setPlanVersionState(c, versions, plan, *plan.Promoted, models.VersionStateLive, now,
			bson.E{Key: "state", Value: string(models.VersionStateSubmitted)}); err != nil {
			return nil, err
		}
	}
	if err := combinedStepHook("written"); err != nil {
		return nil, err
	}
	if err := commitPlan(c, ct, plan); err != nil {
		return nil, err
	}
	if err := combinedStepHook("moved"); err != nil {
		return nil, err
	}
	if plan.To != plan.From {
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
	if !plan.Held {
		dropPlan(c, plan.ID)
	}
	return result, nil
}

// commitPlan fences the plan against a cancel and moves the pointer. A plan that was cancelled, or
// whose version number another version took, is undone.
func commitPlan(c context.Context, ct combinedType, plan *combinedPlanDoc) error {
	if moved, err := planMoved(c, ct, plan); err != nil || moved {
		return err
	}
	won, err := fencePlan(c, plan)
	if err != nil {
		return err
	}
	if !won {
		cancelCombined(c, ct, plan)
		return fmt.Errorf("%s %s: %w", plan.Type, plan.RecordID, ErrNoCombinedPlan)
	}
	if plan.To == plan.From {
		return nil
	}
	if plan.Derived != nil {
		taken, err := numberTaken(c, database.Db.Collection(ct.versionCollection), plan.RecordID, plan.To, plan.ID+"-d")
		if err != nil {
			return err
		}
		if taken {
			cancelCombined(c, ct, plan)
			return ErrConcurrentAccept
		}
	}
	if err := moveMetaPointer(c, ct, plan); err != nil {
		if errors.Is(err, ErrConcurrentAccept) {
			cancelCombined(c, ct, plan)
		}
		return err
	}
	return nil
}

// publishOnPointer makes the new version live and archives the old one, if the pointer is still on
// the new version. If another change moved it on after this review committed, those two versions
// are already in their final states, and the derived version stays as it is.
func publishOnPointer(c context.Context, ct combinedType, versions *mongo.Collection, plan *combinedPlanDoc, now time.Time) error {
	meta, err := readPointer(c, ct, plan.RecordID)
	if err != nil {
		return err
	}
	// The old version is archived whatever happened since; the new one goes live only if the
	// pointer is still on it, or it would be live without being current.
	if meta.Current == plan.To && plan.Derived != nil {
		if err := setPlanVersionState(c, versions, plan, plan.To, models.VersionStateLive, now); err != nil {
			return err
		}
	}
	return setPlanVersionState(c, versions, plan, plan.From, models.VersionStateArchived, now)
}

// setPlanVersionState sets a version's state, finding it by number except for a derived version,
// which has the plan's own ID. It is a no-op once the state is set.
func setPlanVersionState(c context.Context, versions *mongo.Collection, plan *combinedPlanDoc, version int, state models.VersionState, now time.Time, match ...bson.E) error {
	set := bson.D{{Key: "state", Value: string(state)}}
	if state == models.VersionStateLive && plan.Promoted != nil && *plan.Promoted == version {
		set = append(set, bson.E{Key: "reviewed_by", Value: plan.Reviewer}, bson.E{Key: "reviewed_at", Value: now})
	}
	filter := append(bson.D{{Key: "record_id", Value: plan.RecordID}, {Key: "version", Value: version}}, match...)
	_, err := versions.UpdateOne(c, filter, bson.D{{Key: "$set", Value: set}})
	return err
}

// closePlanSubmission writes a submission's final state and outcome record. It matches the
// submission while it is still submitted (or already in its final state, for a repeat or a
// promoted submission), so a repeat changes nothing.
func closePlanSubmission(c context.Context, versions *mongo.Collection, plan *combinedPlanDoc, cl closingDoc, now time.Time) error {
	set := bson.D{{Key: "reviewed_by", Value: plan.Reviewer}, {Key: "reviewed_at", Value: now}, {Key: "outcome", Value: cl.Records}}
	if cl.Note != nil {
		set = append(set, bson.E{Key: "review_note", Value: *cl.Note})
	}
	if cl.ResultingVersion != nil {
		set = append(set, bson.E{Key: "resulting_version", Value: *cl.ResultingVersion})
	}
	from := bson.A{string(models.VersionStateSubmitted), cl.State}
	// A promoted submission is already live, or archived by a later edit: record its outcome and
	// leave its state alone.
	if plan.Promoted != nil && *plan.Promoted == cl.Version {
		from = bson.A{cl.State, string(models.VersionStateArchived)}
	} else {
		set = append(set, bson.E{Key: "state", Value: cl.State})
	}
	_, err := versions.UpdateOne(c, bson.D{{Key: "record_id", Value: plan.RecordID}, {Key: "version", Value: cl.Version},
		{Key: "state", Value: bson.D{{Key: "$in", Value: from}}}},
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

// ResumeCombinedReview finishes a review a crash interrupted, for any reviewer. It takes the
// claims again, since a crash may have come before them, and repeats every step. A review that was
// cancelled is undone, and one that lost the pointer race meanwhile returns ErrConcurrentAccept
// after undoing the plan.
func ResumeCombinedReview(c context.Context, entityType, recordID string) (*CombinedResult, error) {
	plan, ct, err := findPlan(c, entityType, recordID)
	if err != nil {
		return nil, err
	}
	if plan.Cancelled {
		cancelCombined(c, ct, plan)
		return nil, ErrNoCombinedPlan
	}
	moved, err := planMoved(c, ct, plan)
	if err != nil {
		return nil, err
	}
	// A held plan that never got every claim was never handed to its caller, so nothing followed it.
	// Marking it cancelled only while not ready keeps this from dropping a plan that became ready
	// since it was read, or that its planner is about to mark ready.
	if plan.Held && !plan.Ready {
		res, err := database.Db.Collection(combinedPlanCollection).UpdateOne(c,
			bson.D{{Key: "_id", Value: plan.ID}, {Key: "ready", Value: bson.D{{Key: "$ne", Value: true}}}},
			bson.D{{Key: "$set", Value: bson.D{{Key: "cancelled", Value: true}}}})
		if err != nil {
			return nil, err
		}
		if res.MatchedCount == 0 {
			return ResumeCombinedReview(c, entityType, recordID)
		}
		cancelCombined(c, ct, plan)
		return nil, ErrStaleReview
	}
	if moved || plan.Committing {
		reclaim(c, ct, plan)
		return finishCombinedReview(c, ct, plan)
	}
	// Before the commit every submission must still be in review: one withdrawn or pulled back
	// since the plan was stored would otherwise have its changes published.
	refs, err := refsToClaim(c, ct, plan)
	if err != nil {
		return nil, err
	}
	if err := claimVersionsWith(c, ct.versionCollection, refs, plan.Reviewer, plan.ClaimToken); err != nil {
		cancelCombined(c, ct, plan)
		return nil, claimError(err)
	}
	return finishCombinedReview(c, ct, plan)
}

// refsToClaim are the plan's versions that must still be in review. A promoted submission the plan
// already set live is part of the plan, not a departure from it, and keeps the claim it took.
func refsToClaim(c context.Context, ct combinedType, plan *combinedPlanDoc) ([]VersionRef, error) {
	refs := plan.submittedRefs()
	if plan.Promoted == nil {
		return refs, nil
	}
	var doc struct {
		State string `bson:"state"`
	}
	err := database.Db.Collection(ct.versionCollection).FindOne(c, VersionRef{plan.RecordID, *plan.Promoted}.filter()).Decode(&doc)
	if err != nil {
		return nil, err
	}
	if doc.State != string(models.VersionStateLive) {
		return refs, nil
	}
	return slices.DeleteFunc(refs, func(r VersionRef) bool { return r.Version == *plan.Promoted }), nil
}

// reclaim takes the claims of the plan's still-submitted versions under its stored token. A
// version someone else claimed, or that is already closed, is left as it is.
func reclaim(c context.Context, ct combinedType, plan *combinedPlanDoc) {
	claim := bson.D{{Key: "by", Value: plan.Reviewer}, {Key: "token", Value: plan.ClaimToken}, {Key: "at", Value: time.Now()}}
	for _, ref := range plan.submittedRefs() {
		_, _ = database.Db.Collection(ct.versionCollection).UpdateOne(c, append(ref.filter(),
			bson.E{Key: "state", Value: string(models.VersionStateSubmitted)},
			bson.E{Key: "$or", Value: bson.A{
				bson.D{{Key: "claim", Value: bson.D{{Key: "$exists", Value: false}}}},
				bson.D{{Key: "claim.token", Value: plan.ClaimToken}},
			}}), bson.D{{Key: "$set", Value: bson.D{{Key: "claim", Value: claim}}}})
	}
}

// CancelCombinedReview abandons a review that hasn't committed. It and the review's commit are
// fenced on the plan, so exactly one wins: once the review is committing it can only be completed
// (ErrWrongState).
func CancelCombinedReview(c context.Context, entityType, recordID string) error {
	plan, ct, err := findPlan(c, entityType, recordID)
	if err != nil {
		return err
	}
	res, err := database.Db.Collection(combinedPlanCollection).UpdateOne(c,
		bson.D{{Key: "_id", Value: plan.ID}, {Key: "committing", Value: bson.D{{Key: "$ne", Value: true}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "cancelled", Value: true}}}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		if _, _, err := findPlan(c, entityType, recordID); err != nil {
			return err
		}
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
		releasePlanEntries(c, plan)
	}
	dropPlan(c, plan.ID)
}

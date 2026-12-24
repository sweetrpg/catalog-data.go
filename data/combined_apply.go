package data

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// This file is the write path of a combined review (see combined_review.go for the model). It is
// resumable: the whole decision is stored as a plan before anything is published, and every step
// after that is safe to repeat, so any reviewer can finish a review a crash interrupted.
//
// Order of writes, with one plan per record as the record-level claim:
//
//	plan stored (unique per record) → submissions claimed
//	→ derived version inserted archived → pointer moved (the commit point)
//	→ derived live, base archived → each submission closed with its outcome record
//	→ plan deleted
//
// A promoted submission goes live itself in place of the derived version. Staged files, entries,
// credits-as-contributions, events, and caches belong to catalog-api: this layer publishes the
// version and closes the submissions.

const combinedPlanCollection = "combined_review_plans"

// ErrNoCombinedPlan is returned when a record has no review in progress.
var ErrNoCombinedPlan = errors.New("no combined review in progress")

// combinedType reads the versions of one entity type for a review.
type combinedType struct {
	metaCollection, versionCollection string
	read                              func(c context.Context, recordID string, version int) (*combinedRead, error)
}

// combinedRead is one stored version as a review needs it.
type combinedRead struct {
	fields      versionFields
	state       models.VersionState
	baseVersion *int
	submittedAt time.Time
	// pending and base are the credits a submission proposes and started from (volumes only).
	pending, base []models.Credit
	// stagedCover and stagedSamples are a volume submission's new files.
	stagedCover   string
	stagedSamples []string
}

func genericCombinedType[T any](cfg entityVersioningConfig[T]) combinedType {
	return combinedType{cfg.metaCollection, cfg.versionCollection, func(c context.Context, id string, version int) (*combinedRead, error) {
		v, err := cfg.getVersion(c, id, version)
		if err != nil || v == nil {
			return nil, err
		}
		lc := cfg.lifecycle(v)
		return &combinedRead{fields: cfg.versionFields(v), state: lc.State, baseVersion: lc.BaseVersion, submittedAt: lc.SubmittedAt}, nil
	}}
}

var combinedTypes = map[string]combinedType{
	"publisher": genericCombinedType(publisherVersioning),
	"studio":    genericCombinedType(studioVersioning),
	"person":    genericCombinedType(personVersioning),
	"license":   genericCombinedType(licenseVersioning),
	"volume": {volumeMetaCollection, volumeVersionCollection, func(c context.Context, id string, version int) (*combinedRead, error) {
		v, err := getVolumeVersion(c, id, version)
		if err != nil || v == nil {
			return nil, err
		}
		cover, samples := stagedImagesOf(v)
		return &combinedRead{fields: volumeVersionFields(v, nil), state: v.State, baseVersion: v.BaseVersion, submittedAt: v.SubmittedAt,
			pending: v.PendingCredits, base: v.BaseCredits, stagedCover: cover, stagedSamples: samples}, nil
	}},
}

// Pick is a reviewer's choice for one field or item: an index into the slot's proposals, or
// PickKeep.
type Pick struct {
	Field, Key string
	Option     int
}

// CombinedRequest is a reviewer's whole decision for one record.
type CombinedRequest struct {
	Reviewer string
	// ExpectedCurrent and ExpectedSubmitted are what the reviewer saw: the current version and
	// every submitted version. If either has changed the review is stale.
	ExpectedCurrent   int
	ExpectedSubmitted []int
	Picks             []Pick
	// ExpectedCredits are the volume's credits the reviewer saw; credits aren't versioned, so a
	// change in them makes the review stale. Required for volumes.
	ExpectedCredits *[]models.Credit
	// Modes and Notes are per submitted version number.
	Modes map[int]RejectMode
	Notes map[int]*string
	// CurrentCredits are a volume's credits now; contributions aren't versioned, so the caller
	// reads them. Required for volumes.
	CurrentCredits *[]models.Credit
	// Record and Entries are the caller's decisions on unpublished records the submissions use.
	// Only PlanCombinedReview takes them: the plan stores Record and claims Entries.
	Record  models.AcceptRecord
	Entries []EntryRef
}

// ClosedSubmission is how one submitted version ended.
type ClosedSubmission struct {
	Version          int
	State            models.VersionState
	ResultingVersion *int
}

// CombinedResult is what a combined review published.
type CombinedResult struct {
	PlanID string
	// Version is the record's current version after the review.
	Version     int
	Submissions []ClosedSubmission
}

type closingDoc struct {
	Version          int        `bson:"version"`
	State            string     `bson:"state"`
	Note             *string    `bson:"note,omitempty"`
	ResultingVersion *int       `bson:"resulting_version,omitempty"`
	Records          []bson.Raw `bson:"records"`
}

// combinedPlanDoc is the stored decision.
type combinedPlanDoc struct {
	ID         string       `bson:"_id"`
	Type       string       `bson:"type"`
	RecordID   string       `bson:"record_id"`
	Reviewer   string       `bson:"reviewer"`
	From       int          `bson:"from"`
	To         int          `bson:"to"`
	Promoted   *int         `bson:"promoted,omitempty"`
	Derived    bson.M       `bson:"derived,omitempty"`
	Closings   []closingDoc `bson:"closings"`
	ClaimToken string       `bson:"claim_token"`
	// Committing and Cancelled fence a cancel against a finishing review: each is set only if the
	// other isn't, so exactly one wins. Once Committing is set the review can't be cancelled,
	// only completed or, if it lost the pointer race, undone.
	Committing bool      `bson:"committing"`
	Cancelled  bool      `bson:"cancelled"`
	CreatedAt  time.Time `bson:"created_at"`
	// Held plans stay until FinishCombinedReview, so the caller's own steps can be resumed.
	// Ready is set once a held plan has every claim.
	Held    bool                `bson:"held,omitempty"`
	Ready   bool                `bson:"ready,omitempty"`
	Record  models.AcceptRecord `bson:"record"`
	Entries []planEntry         `bson:"entries,omitempty"`
	// Credits are a volume's credits after the review, when CreditsChanged.
	Credits        []models.Credit `bson:"credits,omitempty"`
	CreditsChanged bool            `bson:"credits_changed,omitempty"`
	// CoverFrom and SamplesFrom are the chosen staged files.
	CoverFrom   string   `bson:"cover_from,omitempty"`
	SamplesFrom []string `bson:"samples_from,omitempty"`
}

// EnsureCombinedReviewIndexes creates the unique (type, record) index that makes a plan the
// record's claim. It must run at startup: without it two reviews can plan one record at once.
func EnsureCombinedReviewIndexes(c context.Context) error {
	_, err := database.Db.Collection(combinedPlanCollection).Indexes().CreateOne(c, mongo.IndexModel{
		Keys: bson.D{{Key: "type", Value: 1}, {Key: "record_id", Value: 1}}, Options: options.Index().SetUnique(true)})
	if err != nil {
		return fmt.Errorf("combined review plans: create type+record index: %w", err)
	}
	return nil
}

// ApplyCombinedReview decides every submitted edit of a published record at once and publishes
// the result. A stale request (ErrStaleReview) changes nothing; a record already under review is
// ErrReviewInProgress. If the call fails after the plan was stored, ResumeCombinedReview finishes it.
func ApplyCombinedReview(c context.Context, entityType, recordID string, req CombinedRequest) (*CombinedResult, error) {
	ct, plan, err := startCombinedReview(c, entityType, recordID, req, false)
	if err != nil {
		return nil, err
	}
	return finishCombinedReview(c, ct, plan)
}

// startCombinedReview stores the plan and takes the submissions' claims.
func startCombinedReview(c context.Context, entityType, recordID string, req CombinedRequest, held bool) (combinedType, *combinedPlanDoc, error) {
	ct, ok := combinedTypes[entityType]
	if !ok {
		return ct, nil, fmt.Errorf("unknown entity type %q", entityType)
	}
	plan, err := buildCombinedPlan(c, ct, entityType, recordID, req)
	if err != nil {
		return ct, nil, err
	}
	plan.Held = held
	if !held && (plan.CoverFrom != "" || len(plan.SamplesFrom) > 0) {
		dropDerived(c, ct, plan)
		return ct, nil, ErrStagedImages
	}
	// The token is stored with the plan before any claim is taken, so a crash can't lose it and
	// cancel can always release the claims.
	// A caller holding the record claim lends its token, so the two claims don't exclude each other.
	if plan.ClaimToken = heldClaim(c); plan.ClaimToken == "" {
		plan.ClaimToken = primitive.NewObjectID().Hex()
	}
	if _, err := database.Db.Collection(combinedPlanCollection).InsertOne(c, plan); err != nil {
		dropDerived(c, ct, plan)
		if mongo.IsDuplicateKeyError(err) {
			return ct, nil, fmt.Errorf("%s %s: %w", entityType, recordID, ErrReviewInProgress)
		}
		return ct, nil, err
	}
	// Plan first, then look: ClaimRecord claims first, then looks. Of two racing, at least one
	// sees the other.
	if err := checkNoOtherRecordClaim(c, entityType, recordID, plan.ClaimToken); err != nil {
		dropPlan(c, plan.ID)
		dropDerived(c, ct, plan)
		return ct, nil, err
	}
	if err := combinedStepHook("planned"); err != nil {
		return ct, nil, err
	}
	if err := claimVersionsWith(c, ct.versionCollection, plan.submittedRefs(), req.Reviewer, plan.ClaimToken); err != nil {
		cancelCombined(c, ct, plan)
		return ct, nil, claimError(err)
	}
	return ct, plan, nil
}

// combinedStepHook is replaced in tests to stop a review between steps, as a crash would; such
// tests must not use t.Parallel().
var combinedStepHook = func(step string) error { return nil }

// claimError is what a failed claim means to the caller: a version that is no longer submitted
// means the review is stale.
func claimError(err error) error {
	if errors.Is(err, errNotClaimable) || errors.Is(err, errClaimMissing) {
		return ErrStaleReview
	}
	return err
}

func dropPlan(c context.Context, id string) {
	_, _ = database.Db.Collection(combinedPlanCollection).DeleteOne(context.WithoutCancel(c), bson.D{{Key: "_id", Value: id}})
}

func (p *combinedPlanDoc) submittedRefs() []VersionRef {
	refs := make([]VersionRef, len(p.Closings))
	for i, cl := range p.Closings {
		refs[i] = VersionRef{p.RecordID, cl.Version}
	}
	return refs
}

// buildCombinedPlan reads the record, checks the request against it, resolves the decision, and
// returns the plan to store. It writes nothing.
func buildCombinedPlan(c context.Context, ct combinedType, entityType, recordID string, req CombinedRequest) (*combinedPlanDoc, error) {
	r, err := resolveCombined(c, ct, entityType, recordID, req, false)
	if err != nil {
		return nil, err
	}
	return storedPlan(c, ct, entityType, recordID, r.current, r.versions, r.res, r.cp, req)
}

// resolvedCombined is a request checked against the record and resolved.
type resolvedCombined struct {
	current  int
	versions []int
	cp       *CombinedPlan
	res      *Resolution
}

// resolveCombined checks the request against the record and resolves the decision. It writes nothing.
// lenient is for a preview: see CombinedPlan.resolve.
func resolveCombined(c context.Context, ct combinedType, entityType, recordID string, req CombinedRequest, lenient bool) (*resolvedCombined, error) {
	if entityType == "volume" && (req.CurrentCredits == nil || req.ExpectedCredits == nil) {
		return nil, ErrCurrentCreditsRequired
	}
	if entityType == "volume" && !sameCredits(*req.CurrentCredits, *req.ExpectedCredits) {
		return nil, ErrStaleReview
	}
	var meta struct {
		Current int `bson:"current_version"`
	}
	err := database.Db.Collection(ct.metaCollection).FindOne(c, bson.D{{Key: "_id", Value: recordID}}).Decode(&meta)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrVersionNotFound
	}
	if err != nil {
		return nil, err
	}
	versions, err := submittedVersionNumbers(c, ct, recordID)
	if err != nil {
		return nil, err
	}
	if meta.Current == 0 || meta.Current != req.ExpectedCurrent || !slices.Equal(versions, sortedCopy(req.ExpectedSubmitted)) {
		return nil, ErrStaleReview
	}
	in, err := loadCombinedInput(c, ct, recordID, meta.Current, versions, req)
	if err != nil {
		return nil, err
	}
	cp := NewCombinedPlan(in)
	picks := map[slotRef]int{}
	for _, p := range req.Picks {
		picks[slotRef{p.Field, p.Key}] = p.Option
	}
	modes := map[string]RejectMode{}
	for v, m := range req.Modes {
		modes[strconv.Itoa(v)] = m
	}
	res, err := cp.resolve(picks, modes, lenient)
	if err != nil {
		return nil, err
	}
	return &resolvedCombined{current: meta.Current, versions: versions, cp: cp, res: res}, nil
}

// sameCredits compares two credit lists as sets.
func sameCredits(a, b []models.Credit) bool {
	key := func(c models.Credit) string { return creditKey(c) }
	sorted := func(l []models.Credit) []string {
		out := make([]string, len(l))
		for i, c := range l {
			out[i] = key(c)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(sorted(a), sorted(b))
}

func sortedCopy(v []int) []int {
	out := slices.Clone(v)
	slices.Sort(out)
	return out
}

// submittedVersionNumbers lists the record's submitted versions, ascending. A version a review
// already claims is part of that review, so it is listed too and the plan insert refuses.
func submittedVersionNumbers(c context.Context, ct combinedType, recordID string) ([]int, error) {
	cur, err := database.Db.Collection(ct.versionCollection).Find(c, bson.D{{Key: "record_id", Value: recordID},
		{Key: "state", Value: string(models.VersionStateSubmitted)}}, options.Find().SetProjection(bson.D{{Key: "version", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var docs []struct {
		Version int `bson:"version"`
	}
	if err := cur.All(c, &docs); err != nil {
		return nil, err
	}
	out := make([]int, len(docs))
	for i, d := range docs {
		out[i] = d.Version
	}
	slices.Sort(out)
	return out, nil
}

// loadCombinedInput reads the current version and each submission with its base. Submissions are
// ordered oldest first, as the model needs.
func loadCombinedInput(c context.Context, ct combinedType, recordID string, current int, versions []int, req CombinedRequest) (CombinedInput, error) {
	cur, err := ct.read(c, recordID, current)
	if err != nil || cur == nil {
		return CombinedInput{}, errors.Join(err, ErrVersionNotFound)
	}
	cur.fields.credits = nil
	if req.CurrentCredits != nil {
		cur.fields.credits = *req.CurrentCredits
	}
	var subs []SubmissionVersions
	staged := newStagedImages()
	for _, v := range versions {
		sub, err := ct.read(c, recordID, v)
		if err != nil || sub == nil {
			return CombinedInput{}, errors.Join(err, ErrVersionNotFound)
		}
		if sub.baseVersion == nil {
			return CombinedInput{}, fmt.Errorf("%s version %d has no base: not an edit of a published record", recordID, v)
		}
		base, err := ct.read(c, recordID, *sub.baseVersion)
		if err != nil || base == nil {
			return CombinedInput{}, errors.Join(err, ErrVersionNotFound)
		}
		base.fields.credits, sub.fields.credits = sub.base, sub.pending
		staged.proposeStaged(submissionID(v), sub)
		subs = append(subs, SubmissionVersions{ID: submissionID(v), SubmittedAt: sub.submittedAt, Base: base.fields, Content: sub.fields})
	}
	slices.SortStableFunc(subs, func(a, b SubmissionVersions) int { return a.SubmittedAt.Compare(b.SubmittedAt) })
	in, err := NewCombinedInput(cur.fields, subs)
	in.staged = staged
	return in, err
}

func newPlanID() string { return primitive.NewObjectID().Hex() }

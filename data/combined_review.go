package data

import (
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	modelcore "github.com/sweetrpg/model-core.go/models"
)

// A combined review decides every submitted edit of one published record at once. The reviewer
// chooses values, never submissions: each submission's outcome is derived from the one result.
// This file is the model: what each submission changes against its own base, what the reviewer
// chooses, and what comes out. It does no I/O; the write path applies a Resolution.

// PickKeep is the pick that keeps the current content of a slot.
const PickKeep = -1

var (
	// ErrChoiceRequired is returned when a slot with proposals has no pick. Nothing is
	// preselected, keeping the current value included.
	ErrChoiceRequired = errors.New("a choice is required for every changed field or item")
	// ErrBadChoice is returned for a pick that isn't one of a slot's options.
	ErrBadChoice = errors.New("choice is not one of the options")
	// ErrModeRequired is returned when a submission has nothing applied and no reject mode.
	ErrModeRequired = errors.New("a reject mode is required for a submission with nothing applied")
)

// RejectMode says what happens to a submission none of whose changes applied.
type RejectMode string

const (
	// ModeReturn returns the submission to its submitter, who keeps its slot.
	ModeReturn RejectMode = "return"
	// ModeRemove rejects it and frees the slot.
	ModeRemove RejectMode = "remove"
)

// ChangeOutcome is what became of one change a submission proposed.
type ChangeOutcome string

const (
	// OutcomeApplied: the result has the proposed value, or the item as proposed.
	OutcomeApplied ChangeOutcome = "applied"
	// OutcomeReplaced: the result has another submission's value for the field or name.
	OutcomeReplaced ChangeOutcome = "replaced"
	// OutcomeNotApplied: the result keeps the current value, or the item isn't as proposed.
	OutcomeNotApplied ChangeOutcome = "not_applied"
)

// CombinedSubmission is one submitted edit: its content, and the content of the version it was
// based on, which is what its changes are measured against.
type CombinedSubmission struct {
	ID      string
	Base    fieldSet
	Content fieldSet
}

// CombinedInput is a record's current version and its submitted edits, oldest first.
type CombinedInput struct {
	Current     fieldSet
	Submissions []CombinedSubmission
	staged      stagedImages
}

// SubmissionVersions is a submitted edit as read from storage.
type SubmissionVersions struct {
	ID          string
	SubmittedAt time.Time
	Base        versionFields
	Content     versionFields
}

// ErrSubmissionOrder is returned when submissions aren't oldest first: that order decides where
// added items land.
var ErrSubmissionOrder = errors.New("submissions must be ordered oldest first")

// NewCombinedInput builds the input from the record's current version and its submitted edits,
// oldest first. It decides how properties are keyed from every version it is given, so all of
// them agree.
func NewCombinedInput(current versionFields, subs []SubmissionVersions) (CombinedInput, error) {
	all := []versionFields{current}
	for i, s := range subs {
		if i > 0 && s.SubmittedAt.Before(subs[i-1].SubmittedAt) {
			return CombinedInput{}, ErrSubmissionOrder
		}
		all = append(all, s.Base, s.Content)
	}
	var props [][]modelcore.Property
	for _, v := range all {
		if v.get != nil {
			p, _ := v.get("properties").([]modelcore.Property)
			props = append(props, p)
		}
	}
	byItem := propertiesByItem(props...)
	in := CombinedInput{Current: newFieldSet(current, byItem)}
	for _, s := range subs {
		in.Submissions = append(in.Submissions, CombinedSubmission{ID: s.ID, Base: newFieldSet(s.Base, byItem), Content: newFieldSet(s.Content, byItem)})
	}
	return in, nil
}

// Proposal is one distinct content proposed for a slot, with the submissions that proposed it.
// A nil Content proposes removal.
type Proposal struct {
	Content any
	By      []string
}

// Slot is one choice: a field, or one item or name of a list field.
type Slot struct {
	Ref       slotRef
	Kind      slotKind
	Current   any
	Proposals []Proposal
	// LiveChanged are the proposers whose base content differs from the current content: the
	// field changed live since they started.
	LiveChanged []string
}

// needsChoice is false when every proposal equals the current content: nothing to decide.
func (s Slot) needsChoice() bool {
	for _, p := range s.Proposals {
		if !sameContent(p.Content, s.Current) {
			return true
		}
	}
	return false
}

// CombinedPlan is the choices a combined review asks for.
type CombinedPlan struct {
	in    CombinedInput
	Slots []Slot
}

// change is one slot a submission changed against its base.
type change struct {
	ref      slotRef
	proposed any
}

func (in CombinedInput) changesOf(sub CombinedSubmission) []change {
	refs := map[slotRef]bool{}
	for field, l := range sub.Content {
		for _, k := range l.keys {
			refs[slotRef{field, k}] = true
		}
	}
	for field, l := range sub.Base {
		for _, k := range l.keys {
			refs[slotRef{field, k}] = true
		}
	}
	var out []change
	for _, r := range sortedRefs(refs) {
		proposed, base := sub.Content.content(r), sub.Base.content(r)
		if sameContent(proposed, base) {
			continue
		}
		out = append(out, change{r, in.fillKind(r, proposed, base)})
	}
	return out
}

// fillKind gives a proposed property with no kind the kind it replaces: the current one, or the
// one in the submission's base.
func (in CombinedInput) fillKind(r slotRef, proposed, base any) any {
	return fillPropertyKind(proposed, in.Current.content(r), base)
}

// NewCombinedPlan lists every slot some submission changes against its own base.
func NewCombinedPlan(in CombinedInput) *CombinedPlan {
	bySlot := map[slotRef]*Slot{}
	var refs = map[slotRef]bool{}
	for _, sub := range in.Submissions {
		for _, ch := range in.changesOf(sub) {
			slot := bySlot[ch.ref]
			if slot == nil {
				slot = &Slot{Ref: ch.ref, Kind: kindOf(in, ch.ref), Current: in.Current.content(ch.ref)}
				bySlot[ch.ref] = slot
				refs[ch.ref] = true
			}
			slot.addProposal(ch.proposed, sub.ID)
			if !sameContent(sub.Base.content(ch.ref), slot.Current) {
				slot.LiveChanged = append(slot.LiveChanged, sub.ID)
			}
		}
	}
	plan := &CombinedPlan{in: in}
	for _, r := range sortedRefs(refs) {
		plan.Slots = append(plan.Slots, *bySlot[r])
	}
	return plan
}

func kindOf(in CombinedInput, r slotRef) slotKind {
	for _, set := range append([]fieldSet{in.Current}, submissionSets(in)...) {
		if l := set[r.Field]; l != nil {
			return l.kind
		}
	}
	return slotValue
}

func submissionSets(in CombinedInput) []fieldSet {
	var sets []fieldSet
	for _, s := range in.Submissions {
		sets = append(sets, s.Content, s.Base)
	}
	return sets
}

func (s *Slot) addProposal(content any, by string) {
	for i := range s.Proposals {
		if sameContent(s.Proposals[i].Content, content) {
			s.Proposals[i].By = append(s.Proposals[i].By, by)
			return
		}
	}
	s.Proposals = append(s.Proposals, Proposal{Content: content, By: []string{by}})
}

// SubmissionResult is what a combined review decided for one submission.
type SubmissionResult struct {
	ID    string
	State models.VersionState
	// Records are the submission's outcome record: only its own proposals and the result.
	Records []OutcomeRecord
}

// OutcomeRecord is one change of a submission and what became of it. The result is the value in
// the published record; no other submission's identity or content appears.
type OutcomeRecord struct {
	Field, Key string
	Proposed   any
	Outcome    ChangeOutcome
	Result     any
}

// Resolution is the result of a combined review.
type Resolution struct {
	// Result is the record's content after the review.
	Result fieldSet
	// ChangesCurrent is false when nothing differs from the current version, so no version is made.
	ChangesCurrent bool
	// Promoted names the submission that becomes live itself: the only submission, whose base
	// content is the current content and whose content is exactly the result. Credits aren't
	// versioned, so this compares content, never version numbers. Empty when a derived version
	// is needed.
	Promoted    string
	Submissions []SubmissionResult
}

// StateNeedsMode is the state a preview reports for a submission with nothing applied and no
// reject mode. It is never stored.
const StateNeedsMode models.VersionState = "needs_mode"

// Resolve applies the reviewer's picks (an index into a slot's Proposals, or PickKeep) and reject
// modes (per submission ID).
func (p *CombinedPlan) Resolve(picks map[slotRef]int, modes map[string]RejectMode) (*Resolution, error) {
	return p.resolve(picks, modes, false)
}

// resolve is Resolve; with lenient, a submission that needs a mode and has none gets StateNeedsMode
// instead of ErrModeRequired.
func (p *CombinedPlan) resolve(picks map[slotRef]int, modes map[string]RejectMode, lenient bool) (*Resolution, error) {
	if err := p.checkKnown(picks, modes); err != nil {
		return nil, err
	}
	results, err := p.slotResults(picks)
	if err != nil {
		return nil, err
	}
	res := &Resolution{Result: p.assemble(results)}
	for _, sl := range p.Slots {
		if !sameContent(results[sl.Ref], sl.Current) {
			res.ChangesCurrent = true
		}
	}
	for _, sub := range p.in.Submissions {
		sr, applied := p.submissionResult(sub, results)
		if applied {
			if _, extra := modes[sub.ID]; extra {
				return nil, fmt.Errorf("submission %s has changes applied and takes no reject mode: %w", sub.ID, ErrBadChoice)
			}
			sr.State = models.VersionStatePartiallyAccepted
		} else if sr.State, err = closedState(sub.ID, modes); lenient && errors.Is(err, ErrModeRequired) {
			sr.State = StateNeedsMode
		} else if err != nil {
			return nil, err
		}
		res.Submissions = append(res.Submissions, sr)
	}
	if only := p.in.Submissions; len(only) == 1 && promotable(res.Submissions[0]) && equalFieldSets(only[0].Base, p.in.Current) && equalFieldSets(only[0].Content, res.Result) {
		res.Promoted = p.in.Submissions[0].ID
		res.Submissions[0].State = models.VersionStateLive
	}
	return res, nil
}

// checkKnown refuses a pick for a slot or a mode for a submission the review doesn't have.
func (p *CombinedPlan) checkKnown(picks map[slotRef]int, modes map[string]RejectMode) error {
	known := map[slotRef]bool{}
	for _, sl := range p.Slots {
		known[sl.Ref] = true
	}
	for r := range picks {
		if !known[r] {
			return fmt.Errorf("%s %q is not in this review: %w", r.Field, r.Key, ErrBadChoice)
		}
	}
	ids := map[string]bool{}
	for _, s := range p.in.Submissions {
		ids[s.ID] = true
	}
	for id := range modes {
		if !ids[id] {
			return fmt.Errorf("submission %s is not in this review: %w", id, ErrBadChoice)
		}
	}
	return nil
}

// promotable: the submission changed something and every change applied.
func promotable(sr SubmissionResult) bool {
	for _, r := range sr.Records {
		if r.Outcome != OutcomeApplied {
			return false
		}
	}
	return len(sr.Records) > 0
}

func equalFieldSets(a, b fieldSet) bool {
	if len(a) != len(b) {
		return false
	}
	for f, la := range a {
		lb := b[f]
		// Order counts: a submission whose list order differs from the result isn't promoted
		// as is, since going live would change the order of the live items.
		if lb == nil || !reflect.DeepEqual(la.keys, lb.keys) {
			return false
		}
		for k, v := range la.by {
			if w, ok := lb.by[k]; !ok || !reflect.DeepEqual(normalize(v), normalize(w)) {
				return false
			}
		}
	}
	return true
}

func closedState(id string, modes map[string]RejectMode) (models.VersionState, error) {
	switch modes[id] {
	case ModeReturn:
		return models.VersionStateReturned, nil
	case ModeRemove:
		return models.VersionStateRejected, nil
	}
	return "", fmt.Errorf("%s: %w", id, ErrModeRequired)
}

// slotResults is the content each changed slot ends with.
func (p *CombinedPlan) slotResults(picks map[slotRef]int) (map[slotRef]any, error) {
	results := map[slotRef]any{}
	for _, sl := range p.Slots {
		if !sl.needsChoice() {
			results[sl.Ref] = sl.Current
			continue
		}
		pick, ok := picks[sl.Ref]
		if !ok {
			return nil, fmt.Errorf("%s %q: %w", sl.Ref.Field, sl.Ref.Key, ErrChoiceRequired)
		}
		switch {
		case pick == PickKeep:
			results[sl.Ref] = sl.Current
		case pick >= 0 && pick < len(sl.Proposals):
			results[sl.Ref] = sl.Proposals[pick].Content
		default:
			return nil, fmt.Errorf("%s %q: %w", sl.Ref.Field, sl.Ref.Key, ErrBadChoice)
		}
	}
	return results, nil
}

// submissionResult derives one submission's outcome record from the result. applied is true if
// any change was applied or replaced.
func (p *CombinedPlan) submissionResult(sub CombinedSubmission, results map[slotRef]any) (sr SubmissionResult, applied bool) {
	sr.ID = sub.ID
	for _, ch := range p.in.changesOf(sub) {
		outcome := p.outcomeOf(sub.ID, ch, results[ch.ref])
		applied = applied || outcome != OutcomeNotApplied
		sr.Records = append(sr.Records, OutcomeRecord{Field: ch.ref.Field, Key: ch.ref.Key, Proposed: ch.proposed, Outcome: outcome, Result: results[ch.ref]})
	}
	return sr, applied
}

// outcomeOf: applied if the result is what the submission proposed; replaced if the field or name
// ends with another submission's value, different from the current one; otherwise not applied.
// An item on a list is never replaced, because the list can hold several. Credits are items keyed
// by person and role, so two submissions can't propose different content for one credit.
func (p *CombinedPlan) outcomeOf(sub string, ch change, result any) ChangeOutcome {
	if sameContent(result, ch.proposed) {
		return OutcomeApplied
	}
	slot := p.slot(ch.ref)
	if slot.Kind == slotItem || result == nil || sameContent(result, slot.Current) {
		return OutcomeNotApplied
	}
	for _, prop := range slot.Proposals {
		if sameContent(prop.Content, result) && (len(prop.By) > 1 || prop.By[0] != sub) {
			return OutcomeReplaced
		}
	}
	return OutcomeNotApplied
}

func (p *CombinedPlan) slot(r slotRef) Slot {
	for _, s := range p.Slots {
		if s.Ref == r {
			return s
		}
	}
	return Slot{}
}

// assemble builds the result content. Items the review doesn't touch keep their current state and
// order. Added items go last, oldest submission first.
func (p *CombinedPlan) assemble(results map[slotRef]any) fieldSet {
	out := fieldSet{}
	fields := map[string]bool{}
	for f := range p.in.Current {
		fields[f] = true
	}
	for _, s := range p.in.Submissions {
		for f := range s.Content {
			fields[f] = true
		}
	}
	for f := range fields {
		kind := kindOf(p.in, slotRef{Field: f})
		list := newSlotList(kind)
		if kind == slotValue {
			// A value field is always present, even when its value is nil.
			var cur any
			if l := p.in.Current[f]; l != nil {
				cur = l.by[""]
			}
			if v, touched := results[slotRef{f, ""}]; touched {
				cur = v
			}
			list.add("", cur)
			out[f] = list
			continue
		}
		decided := func(key string, current any) any {
			if v, touched := results[slotRef{f, key}]; touched {
				return v
			}
			return current
		}
		if cur := p.in.Current[f]; cur != nil {
			for _, k := range cur.keys {
				if v := decided(k, cur.by[k]); v != nil {
					list.add(k, v)
				}
			}
		}
		for _, s := range p.in.Submissions {
			if l := s.Content[f]; l != nil {
				for _, k := range l.keys {
					if v, touched := results[slotRef{f, k}]; touched && v != nil {
						list.add(k, v)
					}
				}
			}
		}
		out[f] = list
	}
	return out
}

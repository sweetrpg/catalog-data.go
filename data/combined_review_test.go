package data

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/models"
	modelcore "github.com/sweetrpg/model-core.go/models"
)

type reviewContent struct {
	notes string
	tags  []modelcore.Tag
	props []modelcore.Property
}

// reviewTypes build a version of each of the five entity types holding the content, in the form a
// review reads it.
var reviewTypes = []struct {
	name string
	read func(c reviewContent) versionFields
}{
	{"publisher", func(c reviewContent) versionFields {
		return publisherVersioning.versionFields(&models.PublisherVersion{Notes: c.notes, Tags: c.tags, Properties: c.props})
	}},
	{"studio", func(c reviewContent) versionFields {
		return studioVersioning.versionFields(&models.StudioVersion{Notes: c.notes, Tags: c.tags, Properties: c.props})
	}},
	{"person", func(c reviewContent) versionFields {
		return personVersioning.versionFields(&models.PersonVersion{Notes: c.notes, Tags: c.tags, Properties: c.props})
	}},
	{"license", func(c reviewContent) versionFields {
		return licenseVersioning.versionFields(&models.LicenseVersion{Notes: c.notes, Tags: c.tags, Properties: c.props})
	}},
	{"volume", func(c reviewContent) versionFields {
		return volumeVersionFields(&models.VolumeVersion{Notes: c.notes, Tags: c.tags, Properties: c.props}, nil)
	}},
}

// edit is one submitted edit: what it started from and what it proposes.
type edit struct {
	id         string
	base, want reviewContent
}

func buildInput(read func(reviewContent) versionFields, current reviewContent, edits ...edit) CombinedInput {
	var subs []SubmissionVersions
	t0 := time.Now()
	for i, e := range edits {
		subs = append(subs, SubmissionVersions{ID: e.id, SubmittedAt: t0.Add(time.Duration(i) * time.Second), Base: read(e.base), Content: read(e.want)})
	}
	in, err := NewCombinedInput(read(current), subs)
	if err != nil {
		panic(err)
	}
	return in
}

func outcomes(sr SubmissionResult) map[string]ChangeOutcome {
	out := map[string]ChangeOutcome{}
	for _, r := range sr.Records {
		out[r.Field+"/"+r.Key] = r.Outcome
	}
	return out
}

func eachReviewType(t *testing.T, f func(t *testing.T, read func(reviewContent) versionFields)) {
	for _, rt := range reviewTypes {
		t.Run(rt.name, func(t *testing.T) { f(t, rt.read) })
	}
}

func TestCombinedConflictingValuesTheChosenOneReplacesTheOther(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{notes: "live"}
		plan := NewCombinedPlan(buildInput(read, live,
			edit{id: "B", base: live, want: reviewContent{notes: "b"}},
			edit{id: "C", base: live, want: reviewContent{notes: "c"}}))
		require.Len(t, plan.Slots, 1)
		require.Len(t, plan.Slots[0].Proposals, 2)

		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 0}, nil)
		require.NoError(t, err)
		assert.Equal(t, "b", res.Result[plan.Slots[0].Ref.Field].by[""])
		assert.Equal(t, OutcomeApplied, outcomes(res.Submissions[0])["notes/"])
		assert.Equal(t, OutcomeReplaced, outcomes(res.Submissions[1])["notes/"])
		assert.Equal(t, models.VersionStatePartiallyAccepted, res.Submissions[1].State)
		assert.Empty(t, res.Promoted, "two submissions need a derived version")
		assert.True(t, res.ChangesCurrent)
	})
}

func TestCombinedNothingIsPreselected(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{notes: "live"}
		plan := NewCombinedPlan(buildInput(read, live, edit{id: "B", base: live, want: reviewContent{notes: "b"}}))
		_, err := plan.Resolve(nil, nil)
		assert.ErrorIs(t, err, ErrChoiceRequired)
		_, err = plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 7}, nil)
		assert.ErrorIs(t, err, ErrBadChoice)
	})
}

func TestCombinedKeepingCurrentRejectsEveryoneWithAModeAndPublishesNothing(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{notes: "live"}
		plan := NewCombinedPlan(buildInput(read, live,
			edit{id: "B", base: live, want: reviewContent{notes: "b"}},
			edit{id: "C", base: live, want: reviewContent{notes: "c"}}))
		picks := map[slotRef]int{plan.Slots[0].Ref: PickKeep}
		_, err := plan.Resolve(picks, map[string]RejectMode{"B": ModeReturn})
		assert.ErrorIs(t, err, ErrModeRequired, "C has no mode")

		res, err := plan.Resolve(picks, map[string]RejectMode{"B": ModeReturn, "C": ModeRemove})
		require.NoError(t, err)
		assert.False(t, res.ChangesCurrent, "no version is made")
		assert.Equal(t, models.VersionStateReturned, res.Submissions[0].State)
		assert.Equal(t, models.VersionStateRejected, res.Submissions[1].State)
		assert.Equal(t, OutcomeNotApplied, outcomes(res.Submissions[0])["notes/"])
	})
}

func TestCombinedASingleCleanSubmissionBecomesLiveItself(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{notes: "live"}
		e := edit{id: "B", base: live, want: reviewContent{notes: "b"}}
		plan := NewCombinedPlan(buildInput(read, live, e))
		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 0}, nil)
		require.NoError(t, err)
		assert.Equal(t, "B", res.Promoted)
		assert.Equal(t, models.VersionStateLive, res.Submissions[0].State)

		// The record moved on since its base: a derived version is needed.
		moved := buildInput(read, reviewContent{notes: "live2"}, e)
		plan = NewCombinedPlan(moved)
		assert.Equal(t, []string{"B"}, plan.Slots[0].LiveChanged, "warns that the field changed live")
		res, err = plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 0}, nil)
		require.NoError(t, err)
		assert.Empty(t, res.Promoted)
		assert.Equal(t, models.VersionStatePartiallyAccepted, res.Submissions[0].State)
	})
}

func TestCombinedAProposalEqualToTheCurrentValueNeedsNoChoiceAndCountsAsApplied(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		base := reviewContent{notes: "old"}
		plan := NewCombinedPlan(buildInput(read, reviewContent{notes: "same"},
			edit{id: "B", base: base, want: reviewContent{notes: "same"}}))
		res, err := plan.Resolve(nil, nil)
		require.NoError(t, err)
		assert.False(t, res.ChangesCurrent)
		assert.Equal(t, OutcomeApplied, outcomes(res.Submissions[0])["notes/"])
	})
}

func tag(name, value string) modelcore.Tag { return modelcore.Tag{Name: name, Value: value} }

func TestCombinedTagsOneNameIsOneChoiceIgnoringCase(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		none := reviewContent{}
		plan := NewCombinedPlan(buildInput(read, none,
			edit{id: "B", base: none, want: reviewContent{tags: []modelcore.Tag{tag("Horror", "x")}}},
			edit{id: "C", base: none, want: reviewContent{tags: []modelcore.Tag{tag(" horror", "y")}}}))
		require.Len(t, plan.Slots, 1, "one name, two contents")
		assert.Len(t, plan.Slots[0].Proposals, 2)

		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 1}, nil)
		require.NoError(t, err)
		assert.Equal(t, []any{tag(" horror", "y")}, listOf(res, "tags"))
		assert.Equal(t, OutcomeReplaced, outcomes(res.Submissions[0])["tags/horror"])
		assert.Equal(t, OutcomeApplied, outcomes(res.Submissions[1])["tags/horror"])
	})
}

func TestCombinedTagsWithDifferentNamesAreIndependentAndAddedLast(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{tags: []modelcore.Tag{tag("keep", "")}}
		plan := NewCombinedPlan(buildInput(read, live,
			edit{id: "B", base: live, want: reviewContent{tags: []modelcore.Tag{tag("keep", ""), tag("b", "")}}},
			edit{id: "C", base: live, want: reviewContent{tags: []modelcore.Tag{tag("keep", ""), tag("c", "")}}}))
		require.Len(t, plan.Slots, 2)
		picks := map[slotRef]int{}
		for _, s := range plan.Slots {
			picks[s.Ref] = 0
		}
		res, err := plan.Resolve(picks, nil)
		require.NoError(t, err)
		assert.Equal(t, []any{tag("keep", ""), tag("b", ""), tag("c", "")}, listOf(res, "tags"), "oldest submission first")
		assert.Equal(t, OutcomeApplied, outcomes(res.Submissions[0])["tags/b"])
		assert.Equal(t, OutcomeApplied, outcomes(res.Submissions[1])["tags/c"])
	})
}

func TestCombinedATagRemovalIsAppliedWhenTheItemEndsOffAndNotReplaced(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{tags: []modelcore.Tag{tag("old", "1")}}
		plan := NewCombinedPlan(buildInput(read, live,
			edit{id: "B", base: live, want: reviewContent{}},
			edit{id: "C", base: live, want: reviewContent{tags: []modelcore.Tag{tag("old", "2")}}}))
		require.Len(t, plan.Slots, 1)
		removal := -2
		for i, p := range plan.Slots[0].Proposals {
			if p.Content == nil {
				removal = i
			}
		}
		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: removal}, map[string]RejectMode{"C": ModeReturn})
		require.NoError(t, err)
		assert.Empty(t, listOf(res, "tags"))
		assert.Equal(t, OutcomeApplied, outcomes(res.Submissions[0])["tags/old"])
		assert.Equal(t, OutcomeNotApplied, outcomes(res.Submissions[1])["tags/old"], "the name ends off, so a different value isn't applied")
	})
}

func prop(name, kind, value string) modelcore.Property {
	return modelcore.Property{Name: name, Kind: kind, Value: value}
}

func TestCombinedAPropertyWithNoKindKeepsTheCurrentKind(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{props: []modelcore.Property{prop("Pages", "number", "100")}}
		plan := NewCombinedPlan(buildInput(read, live,
			edit{id: "B", base: live, want: reviewContent{props: []modelcore.Property{prop("pages", "", "120")}}}))
		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 0}, nil)
		require.NoError(t, err)
		assert.Equal(t, []any{prop("pages", "number", "120")}, listOf(res, "properties"))

		// A proposal that differs only by an empty kind isn't a change.
		same := reviewContent{props: []modelcore.Property{prop("Pages", "", "100")}}
		assert.Empty(t, NewCombinedPlan(buildInput(read, live, edit{id: "B", base: live, want: same})).Slots)
	})
}

func TestCombinedAPropertyNameIsOneChoiceAndDifferentNamesAreIndependent(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		none := reviewContent{}
		plan := NewCombinedPlan(buildInput(read, none,
			edit{id: "B", base: none, want: reviewContent{props: []modelcore.Property{prop("Author", "text", "A")}}},
			edit{id: "C", base: none, want: reviewContent{props: []modelcore.Property{prop("author", "text", "B"), prop("Year", "number", "1999")}}}))
		require.Len(t, plan.Slots, 2, "author is one choice, year another")
		assert.Equal(t, slotName, plan.Slots[0].Kind)
	})
}

func TestCombinedARepeatedPropertyNameMakesEachNameAndValueItsOwnItem(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{props: []modelcore.Property{prop("Author", "text", "A"), prop("Author", "text", "B")}}
		plan := NewCombinedPlan(buildInput(read, live,
			edit{id: "B", base: live, want: reviewContent{props: []modelcore.Property{prop("Author", "text", "A")}}}))
		require.Len(t, plan.Slots, 1)
		assert.Equal(t, slotItem, plan.Slots[0].Kind)
		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 0}, nil)
		require.NoError(t, err)
		assert.Equal(t, []any{prop("Author", "text", "A")}, listOf(res, "properties"))

		res, err = plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: PickKeep}, map[string]RejectMode{"B": ModeReturn})
		require.NoError(t, err)
		assert.Len(t, listOf(res, "properties"), 2, "nothing is dropped without a choice")
	})
}

func TestCombinedLiveChangesTheSubmissionsDidntTouchStayAndOrderHolds(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		base := reviewContent{tags: []modelcore.Tag{tag("a", "")}}
		live := reviewContent{tags: []modelcore.Tag{tag("a", ""), tag("live", "")}}
		plan := NewCombinedPlan(buildInput(read, live,
			edit{id: "B", base: base, want: reviewContent{tags: []modelcore.Tag{tag("a", ""), tag("b", "")}}}))
		require.Len(t, plan.Slots, 1)
		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 0}, nil)
		require.NoError(t, err)
		assert.Equal(t, []any{tag("a", ""), tag("live", ""), tag("b", "")}, listOf(res, "tags"))
		assert.Empty(t, res.Promoted, "the base is no longer current")
	})
}

func TestCombinedLinkItemsAreOnOrOffAndNeverReplaced(t *testing.T) {
	read := func(pubs []string, credits []models.Credit) versionFields {
		return volumeVersionFields(&models.VolumeVersion{PublisherIds: pubs}, credits)
	}
	set := func(pubs []string, cr []models.Credit) fieldSet { return newFieldSet(read(pubs, cr), false) }
	a := models.Credit{PersonID: "p1", Role: "author"}
	in := CombinedInput{Current: set([]string{"x"}, []models.Credit{a}), Submissions: []CombinedSubmission{
		{ID: "B", Base: set([]string{"x"}, []models.Credit{a}), Content: set([]string{"x", "p1"}, []models.Credit{a})},
		{ID: "C", Base: set([]string{"x"}, []models.Credit{a}), Content: set([]string{"x", "p2"}, nil)},
	}}
	plan := NewCombinedPlan(in)
	picks := map[slotRef]int{}
	for _, s := range plan.Slots {
		picks[s.Ref] = PickKeep
		if s.Ref == (slotRef{"publisher_ids", "p2"}) {
			picks[s.Ref] = 0
		}
	}
	res, err := plan.Resolve(picks, map[string]RejectMode{"B": ModeReturn})
	require.NoError(t, err)
	assert.Equal(t, []any{true, true}, listOf(res, "publisher_ids"))
	assert.Equal(t, OutcomeNotApplied, outcomes(res.Submissions[0])["publisher_ids/p1"], "an item is never replaced")
	assert.Equal(t, models.VersionStateReturned, res.Submissions[0].State)
	assert.Equal(t, OutcomeApplied, outcomes(res.Submissions[1])["publisher_ids/p2"])
	assert.Equal(t, OutcomeNotApplied, outcomes(res.Submissions[1])["credits/"+creditKey(a)], "C's removal of the credit was kept off")
}

func listOf(res *Resolution, field string) []any {
	l := res.Result[field]
	out := []any{}
	for _, k := range l.keys {
		out = append(out, l.by[k])
	}
	return out
}

func TestCombinedALiveCreditChangeStopsAnotherwiseCleanSubmissionFromBeingPromoted(t *testing.T) {
	a := models.Credit{PersonID: "p1", Role: "author"}
	live := models.Credit{PersonID: "p9", Role: "editor"}
	read := func(pubs []string, cr []models.Credit) versionFields {
		return volumeVersionFields(&models.VolumeVersion{PublisherIds: pubs}, cr)
	}
	in, err := NewCombinedInput(read([]string{"x"}, []models.Credit{a, live}), []SubmissionVersions{
		{ID: "B", Base: read([]string{"x"}, []models.Credit{a}), Content: read([]string{"x", "p1"}, []models.Credit{a})},
	})
	require.NoError(t, err)
	plan := NewCombinedPlan(in)
	res, err := plan.Resolve(map[slotRef]int{{"publisher_ids", "p1"}: 0}, nil)
	require.NoError(t, err)
	assert.Empty(t, res.Promoted, "the version number is unchanged but the live credit would be dropped")
	assert.Equal(t, models.VersionStatePartiallyAccepted, res.Submissions[0].State)
	assert.Contains(t, listOf(res, "credits"), any(live))
}

func TestCombinedANoKindPropertyIsNotPromotedAsIs(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{props: []modelcore.Property{prop("Pages", "number", "100")}}
		plan := NewCombinedPlan(buildInput(read, live,
			edit{id: "B", base: live, want: reviewContent{props: []modelcore.Property{prop("Pages", "", "120")}}}))
		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 0}, nil)
		require.NoError(t, err)
		assert.Empty(t, res.Promoted, "the result carries the kind the submission left out")
	})
}

func TestCombinedSystemsAndTheirNamesAreChosenTogether(t *testing.T) {
	read := func(ids []string, titles map[string]string) versionFields {
		return volumeVersionFields(&models.VolumeVersion{SystemIds: ids, SystemTitles: titles}, nil)
	}
	live := read([]string{"s1"}, map[string]string{"s1": "One"})
	in, err := NewCombinedInput(live, []SubmissionVersions{
		{ID: "B", Base: live, Content: read([]string{"s1", "s2"}, map[string]string{"s1": "One", "s2": "Two"})},
		{ID: "C", SubmittedAt: time.Now().Add(time.Second), Base: live, Content: read([]string{"s1", "s3"}, map[string]string{"s1": "One", "s3": "Three"})},
	})
	require.NoError(t, err)
	plan := NewCombinedPlan(in)
	require.Len(t, plan.Slots, 1, "ids and titles are one choice")
	res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 0}, nil)
	require.NoError(t, err)
	got := res.Result["system_ids"].by[""].(SystemSelection)
	assert.Equal(t, []string{"s1", "s2"}, got.IDs)
	assert.Equal(t, map[string]string{"s1": "One", "s2": "Two"}, got.Titles)
	assert.Nil(t, res.Result["system_titles"])
}

func TestCombinedRefusesPicksAndModesItDoesNotAsk(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{notes: "live"}
		plan := NewCombinedPlan(buildInput(read, live, edit{id: "B", base: live, want: reviewContent{notes: "b"}}))
		ref := plan.Slots[0].Ref
		_, err := plan.Resolve(map[slotRef]int{ref: 0, {"nope", ""}: 0}, nil)
		assert.ErrorIs(t, err, ErrBadChoice, "a slot not in the plan")
		_, err = plan.Resolve(map[slotRef]int{ref: 0}, map[string]RejectMode{"ghost": ModeReturn})
		assert.ErrorIs(t, err, ErrBadChoice, "a submission not in the review")
		_, err = plan.Resolve(map[slotRef]int{ref: 0}, map[string]RejectMode{"B": ModeReturn})
		assert.ErrorIs(t, err, ErrBadChoice, "a mode for a submission with changes applied")
	})
}

func TestCombinedSubmissionsMustBeOldestFirst(t *testing.T) {
	read := reviewTypes[0].read
	now := time.Now()
	_, err := NewCombinedInput(read(reviewContent{}), []SubmissionVersions{
		{ID: "late", SubmittedAt: now.Add(time.Minute), Base: read(reviewContent{}), Content: read(reviewContent{notes: "x"})},
		{ID: "early", SubmittedAt: now, Base: read(reviewContent{}), Content: read(reviewContent{notes: "y"})},
	})
	assert.ErrorIs(t, err, ErrSubmissionOrder)
}

func TestCombinedAValueKeptAtItsCurrentContentIsNotReplacedByAnEqualProposal(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		base := reviewContent{notes: "old"}
		plan := NewCombinedPlan(buildInput(read, reviewContent{notes: "same"},
			edit{id: "B", base: base, want: reviewContent{notes: "b"}},
			edit{id: "C", base: base, want: reviewContent{notes: "same"}}))
		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: PickKeep}, map[string]RejectMode{"B": ModeReturn})
		require.NoError(t, err)
		assert.Equal(t, OutcomeNotApplied, outcomes(res.Submissions[0])["notes/"], "the field keeps the current value")
		assert.Equal(t, OutcomeApplied, outcomes(res.Submissions[1])["notes/"])
	})
}

func TestCombinedAnOutcomeRecordHoldsNoOtherSubmissionsIdentity(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{notes: "live"}
		plan := NewCombinedPlan(buildInput(read, live,
			edit{id: "sub-bee", base: live, want: reviewContent{notes: "b"}},
			edit{id: "sub-cee", base: live, want: reviewContent{notes: "c"}}))
		res, err := plan.Resolve(map[slotRef]int{plan.Slots[0].Ref: 0}, nil)
		require.NoError(t, err)
		assert.NotContains(t, fmt.Sprintf("%+v", res.Submissions[1].Records), "sub-bee")
		assert.NotContains(t, fmt.Sprintf("%+v", res.Submissions[0].Records), "sub-cee")
	})
}

func TestCombinedASubmissionWithNoChangesIsReturnedNotPromoted(t *testing.T) {
	eachReviewType(t, func(t *testing.T, read func(reviewContent) versionFields) {
		live := reviewContent{notes: "same"}
		plan := NewCombinedPlan(buildInput(read, live, edit{id: "B", base: live, want: live}))
		res, err := plan.Resolve(nil, nil)
		assert.ErrorIs(t, err, ErrModeRequired)
		res, err = plan.Resolve(nil, map[string]RejectMode{"B": ModeReturn})
		require.NoError(t, err)
		assert.Equal(t, models.VersionStateReturned, res.Submissions[0].State)
		assert.Empty(t, res.Promoted)
	})
}

func TestCombinedNilAndEmptyListsAndSystemSelectionsAreTheSame(t *testing.T) {
	assert.True(t, sameContent(SystemSelection{}, SystemSelection{IDs: []string{}, Titles: map[string]string{}}))
	assert.True(t, sameContent([]string(nil), []string{}))
	assert.False(t, sameContent(SystemSelection{IDs: []string{"a"}}, SystemSelection{}))
}

func TestCombinedAListOrderThatDiffersFromTheResultIsNotPromoted(t *testing.T) {
	read := func(pubs []string) versionFields {
		return volumeVersionFields(&models.VolumeVersion{PublisherIds: pubs}, nil)
	}
	live := read([]string{"a", "b"})
	in, err := NewCombinedInput(live, []SubmissionVersions{{ID: "B", Base: live, Content: read([]string{"b", "a", "c"})}})
	require.NoError(t, err)
	plan := NewCombinedPlan(in)
	res, err := plan.Resolve(map[slotRef]int{{"publisher_ids", "c"}: 0}, nil)
	require.NoError(t, err)
	assert.Empty(t, res.Promoted)
	assert.Equal(t, []any{true, true, true}, listOf(res, "publisher_ids"))
	assert.Equal(t, []string{"a", "b", "c"}, res.Result["publisher_ids"].keys)
}

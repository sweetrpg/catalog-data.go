package data

import (
	"context"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

func (s *FirstPublicationTestSuite) TestPreviewReportsTheResultAndOutcomesAndWritesNothing() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		p, err := PreviewCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 1, p.Current)
		assert.True(s.T(), p.ChangesCurrent)
		assert.Zero(s.T(), p.Promoted, "two edits need a derived version")
		var notes any
		for _, r := range p.Result {
			if r.Field == "notes" {
				notes = r.Content
			}
		}
		assert.Equal(s.T(), "b", notes)
		require.Len(s.T(), p.Submissions, 2)
		assert.Equal(s.T(), int64(0), s.planCount(id), "no plan stored")
		assert.Equal(s.T(), int32(1), s.currentVersion(typ, id), "pointer unmoved")
		n, err := database.Db.Collection(typ.versionCollection).CountDocuments(s.T().Context(), bson.M{"record_id": id})
		require.NoError(s.T(), err)
		assert.EqualValues(s.T(), 3, n, "no derived version held")
		for _, v := range []int{2, 3} {
			assert.NotContains(s.T(), s.versionDocAt(typ, id, v), "claim", "version %d unclaimed", v)
		}
	})
}

func (s *FirstPublicationTestSuite) TestPreviewOfALoneCleanEditNamesThePromotedVersion() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		p, err := PreviewCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2))
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 2, p.Promoted)
		assert.Equal(s.T(), int64(0), s.planCount(id))
		assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
		assert.NotContains(s.T(), s.versionDocAt(typ, id, 2), "claim")
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])
	})
}

func (s *FirstPublicationTestSuite) TestPreviewRefusesAStaleRequestAndAMissingChoice() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		_, err := PreviewCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2))
		assert.ErrorIs(s.T(), err, ErrStaleReview)
		req := s.reviewRequest(1, 2, 3)
		req.Picks = nil
		_, err = PreviewCombinedReview(s.T().Context(), typ.name, id, req)
		assert.ErrorIs(s.T(), err, ErrChoiceRequired)
	})
}

func (s *FirstPublicationTestSuite) TestPreviewRefusesABadPick() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		req := s.reviewRequest(1, 2, 3)
		req.Picks = []Pick{{Field: "notes", Option: 99}}
		_, err := PreviewCombinedReview(s.T().Context(), typ.name, id, req)
		assert.ErrorIs(s.T(), err, ErrBadChoice)
		req.Picks = []Pick{{Field: "notes", Option: PickKeep}}
		_, err = ApplyCombinedReview(s.T().Context(), typ.name, id, req)
		assert.ErrorIs(s.T(), err, ErrModeRequired, "the decision still needs a mode")
	})
}

func (s *FirstPublicationTestSuite) TestPreviewRefusesWhileAReviewOrClaimHoldsTheRecord() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.twoEdits(typ, id)
		_, err := database.Db.Collection(typ.versionCollection).UpdateOne(ctx, bson.M{"record_id": id, "version": 3},
			bson.M{"$set": bson.M{"claim": bson.M{"by": "someone", "token": "t", "at": time.Now()}}})
		require.NoError(s.T(), err)
		_, err = PreviewCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		assert.ErrorIs(s.T(), err, ErrReviewInProgress, "a claimed submission")
		_, err = database.Db.Collection(typ.versionCollection).UpdateOne(ctx, bson.M{"record_id": id, "version": 3}, bson.M{"$unset": bson.M{"claim": ""}})
		require.NoError(s.T(), err)

		_, err = PreviewCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(s.T(), err)
		plan, err := PlanCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(s.T(), err)
		_, err = PreviewCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		assert.ErrorIs(s.T(), err, ErrReviewInProgress, "a stored plan")
		require.NoError(s.T(), CancelCombinedReview(ctx, typ.name, plan.RecordID))
	})
}

func (s *FirstPublicationTestSuite) TestPreviewReportsChangedCredits() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		if typ.name != "volume" {
			return
		}
		ctx := s.T().Context()
		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		_, err := database.Db.Collection(typ.versionCollection).UpdateOne(ctx, bson.M{"record_id": id, "version": 2},
			bson.M{"$set": bson.M{"pending_credits": []models.Credit{{PersonID: "p1", Role: "author"}}}})
		require.NoError(s.T(), err)
		req := s.reviewRequest(1, 2)
		req.Picks = append(req.Picks, Pick{Field: "credits", Key: "p1\x00author", Option: 0})
		p, err := PreviewCombinedReview(ctx, typ.name, id, req)
		require.NoError(s.T(), err)
		assert.True(s.T(), p.CreditsChanged)
		assert.Equal(s.T(), int64(0), s.planCount(id))
	})
}

func (s *FirstPublicationTestSuite) TestPreviewShowsChosenStagedImagesUnderTheirLiveIDs() {
	t, ctx := s.T(), s.T().Context()
	var typ firstPublicationType
	for _, candidate := range firstPublicationTypes() {
		if candidate.name == "volume" {
			typ = candidate
		}
	}
	id := s.liveRecord(typ)
	now := time.Now()
	for i, by := range []string{"bob", "cora"} {
		s.addEdit(typ, id, i+2, 1, by, "", now.Add(time.Duration(i)*time.Second))
		_, err := database.Db.Collection(typ.versionCollection).UpdateOne(ctx, bson.M{"record_id": id, "version": i + 2},
			bson.M{"$set": bson.M{"notes": s.versionDocAt(typ, id, 1)["notes"], "staged_cover_asset_id": by + "-cover",
				"staged_sample_asset_ids": []string{by + "-s0", by + "-s1"}}})
		require.NoError(t, err)
	}
	req := s.reviewRequest(1, 2, 3)
	req.Picks = []Pick{{Field: "cover_asset_id", Option: 0}, {Field: "sample_asset_ids", Option: 1}}
	p, err := PreviewCombinedReview(ctx, "volume", id, req)
	require.NoError(t, err)
	assert.Equal(t, "bob-cover", p.CoverFrom)
	assert.Equal(t, []string{"cora-s0", "cora-s1"}, p.SamplesFrom)
	got := map[string]any{}
	for _, r := range p.Result {
		if r.Field == "cover_asset_id" || r.Field == "sample_asset_ids" {
			got[r.Field+"/"+r.Key] = r.Content
		}
	}
	assert.Equal(t, id, got["cover_asset_id/"])
	assert.Equal(t, []string{id + "-0", id + "-1"}, got["sample_asset_ids/"])
	assert.Equal(t, int64(0), s.planCount(id))
}

func (s *FirstPublicationTestSuite) TestPreviewRefusesAnotherCallersRecordClaimButNotItsOwn() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.twoEdits(typ, id)
		token, err := ClaimRecord(ctx, typ.name, id, "someone")
		require.NoError(s.T(), err)
		s.T().Cleanup(func() { _ = ReleaseRecordClaim(context.WithoutCancel(ctx), typ.name, id, token) })

		_, err = PreviewCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		assert.ErrorIs(s.T(), err, ErrReviewInProgress, "someone else's claim")
		_, err = PreviewCombinedReview(ContextWithClaim(ctx, token), typ.name, id, s.reviewRequest(1, 2, 3))
		assert.NoError(s.T(), err, "the caller's own claim")
	})
}

func (s *FirstPublicationTestSuite) TestPreviewMarksASubmissionThatNeedsAMode() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.twoEdits(typ, id)
		req := s.reviewRequest(1, 2, 3)
		req.Picks = []Pick{{Field: "notes", Option: PickKeep}}
		p, err := PreviewCombinedReview(ctx, typ.name, id, req)
		require.NoError(s.T(), err)
		require.Len(s.T(), p.Submissions, 2)
		for _, sub := range p.Submissions {
			assert.Equal(s.T(), StateNeedsMode, sub.State)
		}
		assert.Equal(s.T(), int64(0), s.planCount(id))

		req.Modes = map[int]RejectMode{2: ModeReturn}
		p, err = PreviewCombinedReview(ctx, typ.name, id, req)
		require.NoError(s.T(), err)
		states := map[string]string{}
		for _, sub := range p.Submissions {
			states[sub.ID] = string(sub.State)
		}
		assert.Equal(s.T(), "returned", states["2"])
		assert.Equal(s.T(), string(StateNeedsMode), states["3"])
	})
}

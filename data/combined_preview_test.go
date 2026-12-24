package data

import (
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

func (s *FirstPublicationTestSuite) TestPreviewRefusesABadPickAndAMissingMode() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		req := s.reviewRequest(1, 2, 3)
		req.Picks = []Pick{{Field: "notes", Option: 99}}
		_, err := PreviewCombinedReview(s.T().Context(), typ.name, id, req)
		assert.ErrorIs(s.T(), err, ErrBadChoice)
		req.Picks = []Pick{{Field: "notes", Option: PickKeep}}
		_, err = PreviewCombinedReview(s.T().Context(), typ.name, id, req)
		assert.ErrorIs(s.T(), err, ErrModeRequired)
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
		p, err := PreviewCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2))
		require.NoError(s.T(), err)
		assert.True(s.T(), p.CreditsChanged)
		assert.Equal(s.T(), int64(0), s.planCount(id))
	})
}

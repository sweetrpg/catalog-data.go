package data

import (
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/models"
)

func (s *FirstPublicationTestSuite) TestAHeldReviewIsViewedPlannedResumedAndFinished() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		t, ctx := s.T(), s.T().Context()
		s.twoEdits(typ, id)
		var credits *[]models.Credit
		if typ.name == "volume" {
			credits = &[]models.Credit{}
		}
		view, err := ViewCombinedReview(ctx, typ.name, id, credits)
		require.NoError(t, err)
		require.Len(t, view.Submissions, 2)
		require.Len(t, view.Slots, 1)
		require.Equal(t, "notes", view.Slots[0].Field)

		req := s.reviewRequest(1, 2, 3)
		req.Record = models.AcceptRecord{Decisions: []models.AcceptDecision{{EntryType: "person", EntryID: "p", Decision: "leave_out"}}}
		_, err = PlanCombinedReview(ctx, typ.name, id, req)
		require.NoError(t, err)
		require.ErrorIs(t, FinishCombinedReview(ctx, typ.name, id), ErrWrongState)

		_, err = ResumeCombinedReview(ctx, typ.name, id)
		require.NoError(t, err)
		plan, err := GetCombinedPlan(ctx, typ.name, id)
		require.NoError(t, err)
		require.Equal(t, req.Record, plan.Record)
		require.True(t, plan.Committing)
		require.ErrorIs(t, CancelCombinedReview(ctx, typ.name, id), ErrWrongState)

		require.NoError(t, FinishCombinedReview(ctx, typ.name, id))
		_, err = GetCombinedPlan(ctx, typ.name, id)
		require.ErrorIs(t, err, ErrNoCombinedPlan)

		outcome, err := GetSubmissionOutcome(ctx, typ.name, id, 2, VersionReader{UserID: "bob"})
		require.NoError(t, err)
		require.NotEmpty(t, outcome.Records)
		_, err = GetSubmissionOutcome(ctx, typ.name, id, 2, VersionReader{UserID: "cora"})
		require.ErrorIs(t, err, ErrVersionNotFound)
	})
}

func (s *FirstPublicationTestSuite) TestAFencedOrCancelledHeldReview() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		t, ctx := s.T(), s.T().Context()
		s.twoEdits(typ, id)

		_, err := PlanCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(t, err)
		require.NoError(t, CancelCombinedReview(ctx, typ.name, id))
		_, err = PlanCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(t, err, "cancel releases the claims")

		require.NoError(t, FenceCombinedReview(ctx, typ.name, id))
		require.ErrorIs(t, CancelCombinedReview(ctx, typ.name, id), ErrWrongState)
	})
}

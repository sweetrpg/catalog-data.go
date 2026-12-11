package data

import (
	"time"

	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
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

func (s *FirstPublicationTestSuite) TestAHeldReviewResumedAfterALaterEditLeavesOneLiveVersion() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		t, ctx := s.T(), s.T().Context()
		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		req := s.reviewRequest(1, 2)
		req.Picks = nil
		_, err := PlanCombinedReview(ctx, typ.name, id, req)
		require.NoError(t, err)
		_, err = ResumeCombinedReview(ctx, typ.name, id)
		require.NoError(t, err)
		require.Equal(t, int32(2), s.currentVersion(typ, id), "the submission was promoted")

		// A later edit takes over from the promoted version.
		coll := database.Db.Collection(typ.versionCollection)
		_, err = coll.UpdateOne(ctx, bson.M{"record_id": id, "version": 2}, bson.M{"$set": bson.M{"state": "archived"}})
		require.NoError(t, err)
		_, err = database.Db.Collection(typ.metaCollection).UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"current_version": 3}})
		require.NoError(t, err)

		_, err = ResumeCombinedReview(ctx, typ.name, id)
		require.NoError(t, err)
		require.Equal(t, "archived", s.versionDocAt(typ, id, 2)["state"])
		require.NoError(t, FinishCombinedReview(ctx, typ.name, id))
	})
}

func (s *FirstPublicationTestSuite) TestAPlanAbandonedWhileBeingPlannedClaimsNothing() {
	abandon := map[string]func(typ, id string) error{
		"cancel": func(typ, id string) error { return CancelCombinedReview(s.T().Context(), typ, id) },
		"resume": func(typ, id string) error {
			_, err := ResumeCombinedReview(s.T().Context(), typ, id)
			require.ErrorIs(s.T(), err, ErrStaleReview)
			return nil
		},
	}
	for name, drop := range abandon {
		s.Run(name, func() {
			s.eachTypeLive(func(typ firstPublicationType, id string) {
				t, ctx := s.T(), s.T().Context()
				s.twoEdits(typ, id)
				combinedStepHook = func(step string) error {
					if step != "holding" {
						return nil
					}
					require.ErrorIs(t, FenceCombinedReview(ctx, typ.name, id), ErrStaleReview)
					return drop(typ.name, id)
				}
				t.Cleanup(func() { combinedStepHook = func(string) error { return nil } })

				_, err := PlanCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
				require.ErrorIs(t, err, ErrStaleReview)
				require.Nil(t, s.versionDocAt(typ, id, 2)["claim"])
				require.Equal(t, int64(0), s.planCount(id))
			})
		})
	}
}

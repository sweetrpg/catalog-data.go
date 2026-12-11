package data

import (
	"fmt"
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

func (s *FirstPublicationTestSuite) TestStagedCoversAreChosenBetweenAndPublishedUnderTheVolumeID() {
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
		// Only the staged cover differs from the base.
		s.addEdit(typ, id, i+2, 1, by, "", now.Add(time.Duration(i)*time.Second))
		_, err := database.Db.Collection(typ.versionCollection).UpdateOne(ctx, bson.M{"record_id": id, "version": i + 2},
			bson.M{"$set": bson.M{"notes": s.versionDocAt(typ, id, 1)["notes"], "staged_cover_asset_id": by + "-cover",
				"staged_sample_asset_ids": []string{by + "-s0", by + "-s1"}}})
		require.NoError(t, err)
	}
	view, err := ViewCombinedReview(ctx, "volume", id, &[]models.Credit{})
	require.NoError(t, err)
	require.Len(t, view.Slots, 2)
	require.Equal(t, "cover_asset_id", view.Slots[0].Field)
	require.Len(t, view.Slots[0].Proposals, 2)
	require.Equal(t, "sample_asset_ids", view.Slots[1].Field)

	req := s.reviewRequest(1, 2, 3)
	req.Picks = []Pick{{Field: "cover_asset_id", Option: 0}, {Field: "sample_asset_ids", Option: 1}}
	_, err = ApplyCombinedReview(ctx, "volume", id, req)
	require.ErrorIs(t, err, ErrStagedImages)

	plan, err := PlanCombinedReview(ctx, "volume", id, req)
	require.NoError(t, err)
	require.Equal(t, "bob-cover", plan.CoverFrom)
	require.Equal(t, []string{"cora-s0", "cora-s1"}, plan.SamplesFrom)
	require.NoError(t, FenceCombinedReview(ctx, "volume", id))
	_, err = ResumeCombinedReview(ctx, "volume", id)
	require.NoError(t, err)
	require.NoError(t, FinishCombinedReview(ctx, "volume", id))

	published := s.versionDocAt(typ, id, plan.To)
	require.Equal(t, id, published["cover_asset_id"])
	require.Nil(t, published["staged_cover_asset_id"])
	require.EqualValues(t, bson.A{id + "-0", id + "-1"}, published["sample_asset_ids"])
	outcome, err := GetSubmissionOutcome(ctx, "volume", id, 3, VersionReader{UserID: "cora"})
	require.NoError(t, err)
	for _, record := range outcome.Records {
		require.NotContains(t, fmt.Sprint(record["result"]), "bob-", "another submitter's staged ID is never shown")
	}
}

func (s *FirstPublicationTestSuite) TestAHeldPlanIsLeasedToOneCallerAtATime() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		t, ctx := s.T(), s.T().Context()
		s.twoEdits(typ, id)
		plan, err := PlanCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(t, err)
		require.False(t, plan.Abandoned)

		release, err := LeaseCombinedReview(ctx, typ.name, id)
		require.NoError(t, err)
		_, err = LeaseCombinedReview(ctx, typ.name, id)
		require.ErrorIs(t, err, ErrReviewInProgress)
		release(ctx)
		release, err = LeaseCombinedReview(ctx, typ.name, id)
		require.NoError(t, err)
		release(ctx)
		require.NoError(t, CancelCombinedReview(ctx, typ.name, id))
	})
}

package data

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

func (s *FirstPublicationTestSuite) liveRecord(typ firstPublicationType) string {
	require.NoError(s.T(), EnsureCombinedReviewIndexes(s.T().Context()))
	id, err := typ.addLive(s.T().Context())
	require.NoError(s.T(), err)
	s.track(typ, *id)
	s.T().Cleanup(func() {
		_, _ = database.Db.Collection(combinedPlanCollection).DeleteMany(s.T().Context(), bson.M{"record_id": *id})
	})
	return *id
}

// addEdit stores a submitted edit of a published record: a copy of its base with new notes.
func (s *FirstPublicationTestSuite) addEdit(typ firstPublicationType, id string, version, base int, by, notes string, at time.Time) {
	var doc bson.M
	require.NoError(s.T(), database.Db.Collection(typ.versionCollection).FindOne(s.T().Context(), bson.M{"record_id": id, "version": base}).Decode(&doc))
	for _, k := range []string{"reviewed_by", "reviewed_at", "review_note", "resulting_version", "claim"} {
		delete(doc, k)
	}
	doc["_id"], doc["version"], doc["state"] = fmt.Sprintf("%s-e%d", id, version), int32(version), "submitted"
	doc["base_version"], doc["submitted_by"], doc["submitted_at"], doc["notes"] = int32(base), by, at, notes
	doc["submission_id"] = newSubmissionID()
	_, err := database.Db.Collection(typ.versionCollection).InsertOne(s.T().Context(), doc)
	require.NoError(s.T(), err)
}

// twoEdits makes B (version 2) and C (version 3) edit the live notes in conflict.
func (s *FirstPublicationTestSuite) twoEdits(typ firstPublicationType, id string) {
	now := time.Now()
	s.addEdit(typ, id, 2, 1, "bob", "b", now)
	s.addEdit(typ, id, 3, 1, "cora", "c", now.Add(time.Second))
}

func (s *FirstPublicationTestSuite) reviewRequest(current int, submitted ...int) CombinedRequest {
	return CombinedRequest{Reviewer: "rita", ExpectedCurrent: current, ExpectedSubmitted: submitted,
		Picks: []Pick{{Field: "notes", Option: 0}}, Modes: map[int]RejectMode{}, CurrentCredits: &[]models.Credit{}, ExpectedCredits: &[]models.Credit{}}
}

func (s *FirstPublicationTestSuite) planCount(id string) int64 {
	n, err := database.Db.Collection(combinedPlanCollection).CountDocuments(s.T().Context(), bson.M{"record_id": id})
	require.NoError(s.T(), err)
	return n
}

func (s *FirstPublicationTestSuite) TestACombinedReviewPublishesOneDerivedVersionWithNoSubmitter() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		res, err := ApplyCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 4, res.Version)
		assert.Equal(s.T(), int32(4), s.currentVersion(typ, id))

		derived := s.versionDocAt(typ, id, 4)
		assert.Equal(s.T(), "live", derived["state"])
		assert.Equal(s.T(), "b", derived["notes"])
		assert.Equal(s.T(), "", derived["submitted_by"], "a combined result has no submitter")
		assert.Equal(s.T(), "archived", s.versionDocAt(typ, id, 1)["state"])
		for _, v := range []int{2, 3} {
			doc := s.versionDocAt(typ, id, v)
			assert.Equal(s.T(), "partially_accepted", doc["state"])
			assert.EqualValues(s.T(), 4, doc["resulting_version"])
			assert.NotNil(s.T(), doc["outcome"])
			assert.Nil(s.T(), doc["claim"])
		}
		assert.Equal(s.T(), int64(0), s.planCount(id))
		assert.Equal(s.T(), int64(0), s.openCount(typ, "bob"), "the slot is freed")
	})
}

func (s *FirstPublicationTestSuite) TestALoneCleanEditGoesLiveItself() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		res, err := ApplyCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2))
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 2, res.Version)
		assert.Equal(s.T(), "live", s.versionDocAt(typ, id, 2)["state"])
		assert.Equal(s.T(), "bob", s.versionDocAt(typ, id, 2)["submitted_by"])
		assert.Equal(s.T(), "archived", s.versionDocAt(typ, id, 1)["state"])
		assert.Equal(s.T(), int64(2), s.docCount(typ, id), "no derived version")
	})
}

func (s *FirstPublicationTestSuite) TestKeepingTheCurrentValueClosesEveryoneAndPublishesNothing() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		req := s.reviewRequest(1, 2, 3)
		req.Picks = []Pick{{Field: "notes", Option: PickKeep}}
		req.Modes = map[int]RejectMode{2: ModeReturn, 3: ModeRemove}
		res, err := ApplyCombinedReview(s.T().Context(), typ.name, id, req)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 1, res.Version)
		assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
		assert.Equal(s.T(), "returned", s.versionDocAt(typ, id, 2)["state"])
		assert.Equal(s.T(), "rejected", s.versionDocAt(typ, id, 3)["state"])
		assert.Equal(s.T(), "live", s.versionDocAt(typ, id, 1)["state"])
		assert.Equal(s.T(), int64(3), s.docCount(typ, id))
	})
}

func (s *FirstPublicationTestSuite) TestAStaleReviewChangesNothing() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		ctx := s.T().Context()
		_, err := ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(2, 2, 3))
		assert.ErrorIs(s.T(), err, ErrStaleReview, "the current version moved")
		_, err = ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2))
		assert.ErrorIs(s.T(), err, ErrStaleReview, "a submission arrived")
		assert.Equal(s.T(), int64(0), s.planCount(id))
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])
		assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
	})
}

func (s *FirstPublicationTestSuite) TestARecordUnderReviewRefusesASecondReview() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		_, err := database.Db.Collection(combinedPlanCollection).InsertOne(s.T().Context(),
			bson.M{"_id": "other", "type": typ.name, "record_id": id})
		require.NoError(s.T(), err)
		_, err = ApplyCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2, 3))
		assert.ErrorIs(s.T(), err, ErrReviewInProgress)
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])
	})
}

var errCrash = errors.New("crash")

// crashAt makes the next review stop at a step, as a crash would, and restores the hook.
func (s *FirstPublicationTestSuite) crashAt(step string) {
	fired := false
	combinedStepHook = func(name string) error {
		if name == step && !fired {
			fired = true
			return errCrash
		}
		return nil
	}
	s.T().Cleanup(func() { combinedStepHook = func(string) error { return nil } })
}

func (s *FirstPublicationTestSuite) TestAReviewThatCrashedAtAnyStepIsFinishedByResume() {
	for _, step := range []string{"planned", "written", "moved", "published", "closed"} {
		s.Run(step, func() {
			s.eachTypeLive(func(typ firstPublicationType, id string) {
				s.twoEdits(typ, id)
				s.crashAt(step)
				_, err := ApplyCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2, 3))
				require.ErrorIs(s.T(), err, errCrash)

				res, err := ResumeCombinedReview(s.T().Context(), typ.name, id)
				require.NoError(s.T(), err)
				assert.Equal(s.T(), 4, res.Version)
				assert.Equal(s.T(), int32(4), s.currentVersion(typ, id))
				assert.Equal(s.T(), "live", s.versionDocAt(typ, id, 4)["state"])
				assert.Equal(s.T(), "archived", s.versionDocAt(typ, id, 1)["state"])
				assert.Equal(s.T(), "partially_accepted", s.versionDocAt(typ, id, 2)["state"])
				assert.Equal(s.T(), "partially_accepted", s.versionDocAt(typ, id, 3)["state"])
				assert.Equal(s.T(), int64(4), s.docCount(typ, id), "no second derived version")
				assert.Equal(s.T(), int64(0), s.planCount(id))
				_, err = ResumeCombinedReview(s.T().Context(), typ.name, id)
				assert.ErrorIs(s.T(), err, ErrNoCombinedPlan)
			})
		})
	}
}

func (s *FirstPublicationTestSuite) TestACancelBeforeTheCommitUndoesThePlanAndAfterItIsRefused() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.twoEdits(typ, id)
		s.crashAt("written")
		_, err := ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.ErrorIs(s.T(), err, errCrash)
		require.NoError(s.T(), CancelCombinedReview(ctx, typ.name, id))
		assert.Equal(s.T(), int64(3), s.docCount(typ, id), "the derived version is gone")
		assert.Equal(s.T(), int64(0), s.planCount(id))
		assert.Nil(s.T(), s.versionDocAt(typ, id, 2)["claim"])
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])

		s.crashAt("moved")
		_, err = ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.ErrorIs(s.T(), err, errCrash)
		assert.ErrorIs(s.T(), CancelCombinedReview(ctx, typ.name, id), ErrWrongState, "after the commit it can only be completed")
	})
}

func (s *FirstPublicationTestSuite) TestALostPointerRaceUndoesTheReview() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		ctx := s.T().Context()
		combinedStepHook = func(name string) error {
			if name == "written" {
				_, err := database.Db.Collection(typ.metaCollection).UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"current_version": 9}})
				return err
			}
			return nil
		}
		s.T().Cleanup(func() { combinedStepHook = func(string) error { return nil } })
		_, err := ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		assert.ErrorIs(s.T(), err, ErrConcurrentAccept)
		assert.Equal(s.T(), int64(3), s.docCount(typ, id), "the derived version was removed")
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])
		assert.Nil(s.T(), s.versionDocAt(typ, id, 2)["claim"])
		assert.Equal(s.T(), int64(0), s.planCount(id))
	})
}

func (s *FirstPublicationTestSuite) TestTwoReviewsAtOnceMakeOneVersion() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = ApplyCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2, 3))
			}()
		}
		wg.Wait()
		assert.True(s.T(), (errs[0] == nil) != (errs[1] == nil), "%v %v", errs[0], errs[1])
		assert.Equal(s.T(), int64(4), s.docCount(typ, id))
		assert.Equal(s.T(), int32(4), s.currentVersion(typ, id))
	})
}

func (s *FirstPublicationTestSuite) eachTypeLive(f func(typ firstPublicationType, id string)) {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() { f(typ, s.liveRecord(typ)) })
	}
}

func (s *FirstPublicationTestSuite) TestAVersionNumberAnotherVersionTookStopsTheReviewBeforeThePointerMoves() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.twoEdits(typ, id)
		s.crashAt("planned")
		_, err := ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.ErrorIs(s.T(), err, errCrash)
		// The derived version holds number 4; with no unique index another version lands on it.
		other := s.versionDocAt(typ, id, 1)
		other["_id"], other["version"], other["state"] = id+"-other", int32(4), "withdrawn"
		if _, err = database.Db.Collection(typ.versionCollection).InsertOne(ctx, other); mongo.IsDuplicateKeyError(err) {
			return // the unique (record_id, version) index already holds the number
		}
		require.NoError(s.T(), err)

		_, err = ResumeCombinedReview(ctx, typ.name, id)
		assert.ErrorIs(s.T(), err, ErrConcurrentAccept)
		assert.Equal(s.T(), int32(1), s.currentVersion(typ, id), "the pointer never moved")
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])
		assert.Equal(s.T(), int64(4), s.docCount(typ, id), "only the other version is at 4")
		assert.Equal(s.T(), int64(0), s.planCount(id))
	})
}

func (s *FirstPublicationTestSuite) TestACancelAndAResumeRacingLeaveOneConsistentRecord() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.twoEdits(typ, id)
		s.crashAt("written")
		_, err := ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.ErrorIs(s.T(), err, errCrash)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _ = CancelCombinedReview(ctx, typ.name, id) }()
		go func() { defer wg.Done(); _, _ = ResumeCombinedReview(ctx, typ.name, id) }()
		wg.Wait()

		current := int(s.currentVersion(typ, id))
		assert.Contains(s.T(), []int{1, 4}, current)
		assert.Equal(s.T(), "live", s.versionDocAt(typ, id, current)["state"], "the pointer names a live version")
		assert.Equal(s.T(), int64(0), s.planCount(id))
	})
}

func (s *FirstPublicationTestSuite) TestTheClaimTokenIsStoredWithThePlanBeforeAnyClaim() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.twoEdits(typ, id)
		s.crashAt("planned")
		_, err := ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.ErrorIs(s.T(), err, errCrash)
		var plan combinedPlanDoc
		require.NoError(s.T(), database.Db.Collection(combinedPlanCollection).FindOne(ctx, bson.M{"record_id": id}).Decode(&plan))
		assert.NotEmpty(s.T(), plan.ClaimToken)
		assert.Nil(s.T(), s.versionDocAt(typ, id, 2)["claim"], "the crash came before the claims")

		res, err := ResumeCombinedReview(ctx, typ.name, id)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 4, res.Version)
	})
}

func (s *FirstPublicationTestSuite) TestAChangeInTheCreditsMakesTheReviewStale() {
	typ := firstPublicationTypes()[len(firstPublicationTypes())-1]
	require.Equal(s.T(), "volume", typ.name)
	id := s.liveRecord(typ)
	s.twoEdits(typ, id)
	req := s.reviewRequest(1, 2, 3)
	req.CurrentCredits = &[]models.Credit{{PersonID: "p1", Role: "author"}}
	_, err := ApplyCombinedReview(s.T().Context(), typ.name, id, req)
	assert.ErrorIs(s.T(), err, ErrStaleReview)
	assert.Equal(s.T(), int64(0), s.planCount(id))
	assert.Equal(s.T(), int64(3), s.docCount(typ, id), "no derived version was left behind")
}

func (s *FirstPublicationTestSuite) TestAResumeBeforeTheCommitRefusesASubmissionThatLeftReview() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.twoEdits(typ, id)
		s.crashAt("planned")
		_, err := ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.ErrorIs(s.T(), err, errCrash)
		// Nothing is claimed yet, so cora can still withdraw.
		require.NoError(s.T(), WithdrawSubmission(ctx, typ.name, id, 3, "cora"))

		_, err = ResumeCombinedReview(ctx, typ.name, id)
		assert.ErrorIs(s.T(), err, ErrStaleReview)
		assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
		assert.Equal(s.T(), "withdrawn", s.versionDocAt(typ, id, 3)["state"], "her content isn't published")
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])
		assert.Nil(s.T(), s.versionDocAt(typ, id, 2)["claim"])
		assert.Equal(s.T(), int64(3), s.docCount(typ, id), "the derived version is gone")
		assert.Equal(s.T(), int64(0), s.planCount(id))
	})
}

func (s *FirstPublicationTestSuite) TestAPromotedReviewThatCrashedAfterGoingLiveIsResumed() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		s.crashAt("written")
		_, err := ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2))
		require.ErrorIs(s.T(), err, errCrash)
		require.Equal(s.T(), "live", s.versionDocAt(typ, id, 2)["state"], "set live before the commit")

		res, err := ResumeCombinedReview(ctx, typ.name, id)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 2, res.Version)
		assert.Equal(s.T(), int32(2), s.currentVersion(typ, id))
		assert.Equal(s.T(), "live", s.versionDocAt(typ, id, 2)["state"])
		assert.Equal(s.T(), "archived", s.versionDocAt(typ, id, 1)["state"])
		assert.Equal(s.T(), int64(0), s.planCount(id))
	})
}

func (s *FirstPublicationTestSuite) TestAnInterruptedReviewResumesUnderTheRecordClaim() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		_, err := ClaimRecordForResume(ctx, typ.name, id, "rev")
		require.ErrorIs(s.T(), err, ErrNoCombinedPlan)

		s.twoEdits(typ, id)
		original, err := ClaimRecord(ctx, typ.name, id, "rev")
		require.NoError(s.T(), err)
		s.crashAt("planned")
		_, err = ApplyCombinedReview(ContextWithClaim(ctx, original), typ.name, id, s.reviewRequest(1, 2, 3))
		require.ErrorIs(s.T(), err, errCrash)

		_, err = ClaimRecordForResume(ctx, typ.name, id, "other")
		require.ErrorIs(s.T(), err, ErrReviewInProgress, "the original lease still runs")
		require.NoError(s.T(), ReleaseRecordClaim(ctx, typ.name, id, original))
		token, err := ClaimRecordForResume(ctx, typ.name, id, "other")
		require.NoError(s.T(), err)
		assert.Equal(s.T(), original, token)
		_, err = ClaimRecordForResume(ctx, typ.name, id, "third")
		require.ErrorIs(s.T(), err, ErrReviewInProgress, "one resumer at a time")

		res, err := ResumeCombinedReview(ctx, typ.name, id)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 4, res.Version)
		require.NoError(s.T(), ReleaseRecordClaim(ctx, typ.name, id, token))
	})
}

func (s *FirstPublicationTestSuite) TestACombinedReviewHonorsTheRecordClaim() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		s.twoEdits(typ, id)
		token, err := ClaimRecord(ctx, typ.name, id, "rev")
		require.NoError(s.T(), err)
		before := s.docCount(typ, id)

		_, err = ApplyCombinedReview(ctx, typ.name, id, s.reviewRequest(1, 2, 3))
		require.ErrorIs(s.T(), err, ErrReviewInProgress)
		assert.Equal(s.T(), int64(0), s.planCount(id))
		assert.Equal(s.T(), before, s.docCount(typ, id), "the derived version is removed")

		res, err := ApplyCombinedReview(ContextWithClaim(ctx, token), typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 4, res.Version)
		require.NoError(s.T(), ReleaseRecordClaim(ctx, typ.name, id, token))
	})
}

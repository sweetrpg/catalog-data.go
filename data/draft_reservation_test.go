package data

import (
	"sync"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

// draftUser is a user whose reservations are removed when the test ends.
func (s *FirstPublicationTestSuite) draftUser(name string) string {
	require.NoError(s.T(), EnsureDraftReservationIndexes(s.T().Context()))
	s.T().Cleanup(func() {
		_, _ = database.Db.Collection(draftReservationCollection).DeleteMany(s.T().Context(), bson.M{"user_id": name})
		_, _ = database.Db.Collection(expiredDraftCollection).DeleteMany(s.T().Context(), bson.M{"user_id": name})
	})
	return name
}

func (s *FirstPublicationTestSuite) reserve(typ firstPublicationType, user, record, slot string, limit int) (*DraftReservation, error) {
	return ReserveDraft(s.T().Context(), DraftRequest{UserID: user, EntityType: typ.name, RecordID: record, SlotID: slot, TTL: time.Hour, Limit: limit})
}

func (s *FirstPublicationTestSuite) slots(typ firstPublicationType, user string) int64 {
	n, err := CountSlots(s.T().Context(), typ.name, user)
	require.NoError(s.T(), err)
	return n
}

func (s *FirstPublicationTestSuite) TestAReservationHoldsASlotUntilReleased() {
	s.eachType(func(typ firstPublicationType, _ string) {
		u := s.draftUser("draft-hold")
		d, err := s.reserve(typ, u, NewRecord, "", 0)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), int64(1), s.slots(typ, u))
		require.NoError(s.T(), ReleaseDraft(s.T().Context(), d.ID, u))
		assert.Equal(s.T(), int64(0), s.slots(typ, u))
		assert.NoError(s.T(), ReleaseDraft(s.T().Context(), d.ID, u), "releasing twice is fine")
	})
}

func (s *FirstPublicationTestSuite) TestAUserHasOneDraftPerType() {
	s.eachType(func(typ firstPublicationType, _ string) {
		u := s.draftUser("draft-one")
		first, err := s.reserve(typ, u, "rec-1", "", 0)
		require.NoError(s.T(), err)
		again, err := s.reserve(typ, u, "rec-1", "", 0)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), first.ID, again.ID, "the same record gets the same reservation")
		assert.Equal(s.T(), first.SlotID, again.SlotID)
		_, err = s.reserve(typ, u, "rec-2", "", 0)
		assert.ErrorIs(s.T(), err, ErrDraftExists)
		assert.Equal(s.T(), int64(1), s.slots(typ, u))
	})
}

func (s *FirstPublicationTestSuite) TestAnExpiredReservationIsReplacedAndNeverCounts() {
	s.eachType(func(typ firstPublicationType, _ string) {
		u := s.draftUser("draft-expired")
		d, err := s.reserve(typ, u, "rec-1", "", 0)
		require.NoError(s.T(), err)
		_, err = database.Db.Collection(draftReservationCollection).UpdateOne(s.T().Context(), bson.M{"_id": d.ID},
			bson.M{"$set": bson.M{"expires_at": time.Now().Add(-time.Minute)}})
		require.NoError(s.T(), err)
		assert.Equal(s.T(), int64(0), s.slots(typ, u), "expired without waiting for a cleanup job")
		_, err = RenewDraft(s.T().Context(), d.ID, u, time.Hour)
		assert.ErrorIs(s.T(), err, ErrDraftInvalid)

		fresh, err := s.reserve(typ, u, "rec-2", "", 0)
		require.NoError(s.T(), err, "another record is fine once the old one expired")
		assert.NotEqual(s.T(), d.ID, fresh.ID)
		assert.Equal(s.T(), int64(1), s.slots(typ, u))
	})
}

func (s *FirstPublicationTestSuite) TestRenewRestartsTheExpiryForTheOwnerOnly() {
	s.eachType(func(typ firstPublicationType, _ string) {
		u := s.draftUser("draft-renew")
		d, err := s.reserve(typ, u, NewRecord, "", 0)
		require.NoError(s.T(), err)
		renewed, err := RenewDraft(s.T().Context(), d.ID, u, 48*time.Hour)
		require.NoError(s.T(), err)
		assert.True(s.T(), renewed.ExpiresAt.After(d.ExpiresAt))
		_, err = RenewDraft(s.T().Context(), d.ID, "someone-else", time.Hour)
		assert.ErrorIs(s.T(), err, ErrDraftInvalid)
	})
}

func (s *FirstPublicationTestSuite) TestADraftOverTheLimitIsRefusedAndLeavesNothing() {
	s.eachType(func(typ firstPublicationType, id string) {
		// alice holds one slot through the pending submission.
		_, err := s.reserve(typ, "alice", NewRecord, "", 1)
		assert.ErrorIs(s.T(), err, ErrSlotLimit)
		assert.Equal(s.T(), int64(1), s.slots(typ, "alice"))
		n, err := database.Db.Collection(draftReservationCollection).CountDocuments(s.T().Context(), bson.M{"user_id": "alice", "type": typ.name})
		require.NoError(s.T(), err)
		assert.Equal(s.T(), int64(0), n)
	})
}

func (s *FirstPublicationTestSuite) TestADraftRevisingASubmissionCountsOnceAtTheLimit() {
	s.eachType(func(typ firstPublicationType, id string) {
		u := s.draftUser("alice")
		slot := s.versionDocAt(typ, id, 1)["submission_id"].(string)
		d, err := s.reserve(typ, u, id, slot, 1)
		require.NoError(s.T(), err, "carrying the submission's slot needs no free one")
		assert.Equal(s.T(), slot, d.SlotID)
		assert.Equal(s.T(), int64(1), s.slots(typ, u))
	})
}

func (s *FirstPublicationTestSuite) TestSubmittingFromADraftTakesItsSlotAndCountsOnce() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			u := s.draftUser("alice")
			d, err := s.reserve(typ, u, NewRecord, "", 0)
			require.NoError(s.T(), err)
			ctx, _, err := ContextForDraft(s.T().Context(), typ.name, u, d.ID)
			require.NoError(s.T(), err)
			id, err := typ.addPending(ctx, u)
			require.NoError(s.T(), err)
			s.track(typ, *id)
			assert.Equal(s.T(), d.SlotID, s.versionDocAt(typ, *id, 1)["submission_id"])
			assert.Equal(s.T(), int64(1), s.slots(typ, u), "a crash before the release counts once")
			require.NoError(s.T(), ReleaseDraft(s.T().Context(), d.ID, u))
			assert.Equal(s.T(), int64(1), s.slots(typ, u))
		})
	}
}

func (s *FirstPublicationTestSuite) TestPullBackNeedsALiveReservationForTheSubmissionsSlot() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		u := s.draftUser("alice")
		err := PullBackSubmissionWithDraft(ctx, typ.name, id, 1, u, "missing")
		assert.ErrorIs(s.T(), err, ErrDraftInvalid)

		other, err := s.reserve(typ, u, id, "", 0)
		require.NoError(s.T(), err)
		assert.ErrorIs(s.T(), PullBackSubmissionWithDraft(ctx, typ.name, id, 1, u, other.ID), ErrDraftInvalid, "wrong slot")
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 1)["state"])
		require.NoError(s.T(), ReleaseDraft(ctx, other.ID, u))

		slot := s.versionDocAt(typ, id, 1)["submission_id"].(string)
		d, err := s.reserve(typ, u, id, slot, 0)
		require.NoError(s.T(), err)
		assert.ErrorIs(s.T(), PullBackSubmissionWithDraft(ctx, typ.name, id, 1, "bob", d.ID), ErrVersionNotFound)
		require.NoError(s.T(), PullBackSubmissionWithDraft(ctx, typ.name, id, 1, u, d.ID))
		assert.Equal(s.T(), "returned", s.versionDocAt(typ, id, 1)["state"])
		assert.Equal(s.T(), int64(1), s.slots(typ, u))
	})
}

func (s *FirstPublicationTestSuite) TestAResubmitNumberTakenBetweenTheCheckAndTheInsertGetsANewNumber() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		once := false
		beforeResubmitInsert = func() {
			if once {
				return
			}
			once = true
			other := s.versionDocAt(typ, id, 1)
			other["_id"], other["version"], other["state"] = id+"-other", int32(2), "withdrawn"
			delete(other, "resubmitted_to")
			_, err := database.Db.Collection(typ.versionCollection).InsertOne(ctx, other)
			require.NoError(s.T(), err)
		}
		s.T().Cleanup(func() { beforeResubmitInsert = func() {} })

		v, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 3, v)
		assert.Equal(s.T(), id+"-other", s.versionDocAt(typ, id, 2)["_id"])
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 3)["state"])
		assert.EqualValues(s.T(), 3, s.versionDocAt(typ, id, 1)["resulting_version"])
		assert.Equal(s.T(), int64(3), s.docCount(typ, id), "no second version at number 2")
	})
}

func (s *FirstPublicationTestSuite) TestAMadeUpOrForeignOrClosedSlotIDIsRefused() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		u := s.draftUser("alice")
		slot := s.versionDocAt(typ, id, 1)["submission_id"].(string)
		_, err := s.reserve(typ, u, id, "made-up", 5)
		assert.ErrorIs(s.T(), err, ErrDraftInvalid)
		_, err = s.reserve(typ, s.draftUser("bob"), id, slot, 5)
		assert.ErrorIs(s.T(), err, ErrDraftInvalid, "another user's slot")
		require.NoError(s.T(), WithdrawSubmission(ctx, typ.name, id, 1, "alice"))
		_, err = s.reserve(typ, u, id, slot, 5)
		assert.ErrorIs(s.T(), err, ErrDraftInvalid, "a closed submission's slot")
	})
}

func (s *FirstPublicationTestSuite) TestContextForDraftRefusesWhatWouldShareAnOpenSubmissionsSlot() {
	s.eachType(func(typ firstPublicationType, id string) {
		u := s.draftUser("alice")
		slot := s.versionDocAt(typ, id, 1)["submission_id"].(string)
		revising, err := s.reserve(typ, u, id, slot, 1)
		require.NoError(s.T(), err)
		_, _, err = ContextForDraft(s.T().Context(), typ.name, u, revising.ID)
		assert.ErrorIs(s.T(), err, ErrDraftInvalid, "a revision draft doesn't start a new submission")
		_, _, err = ContextForDraft(s.T().Context(), "other", u, revising.ID)
		assert.ErrorIs(s.T(), err, ErrDraftInvalid)
		_, _, err = ContextForDraft(s.T().Context(), typ.name, "bob", revising.ID)
		assert.ErrorIs(s.T(), err, ErrDraftInvalid)
	})
}

func (s *FirstPublicationTestSuite) TestAReservationLeftBehindBySubmittingStopsHoldingASlot() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			u := s.draftUser("alice")
			d, err := s.reserve(typ, u, NewRecord, "", 0)
			require.NoError(s.T(), err)
			ctx, _, err := ContextForDraft(s.T().Context(), typ.name, u, d.ID)
			require.NoError(s.T(), err)
			id, err := typ.addPending(ctx, u)
			require.NoError(s.T(), err)
			s.track(typ, *id)
			// The release failed; the submission is later withdrawn.
			require.NoError(s.T(), WithdrawSubmission(s.T().Context(), typ.name, *id, 1, u))
			assert.Equal(s.T(), int64(0), s.slots(typ, u))
		})
	}
}

func (s *FirstPublicationTestSuite) TestTwoReservesForDifferentRecordsLeaveOneDraft() {
	s.eachType(func(typ firstPublicationType, _ string) {
		u := s.draftUser("draft-two")
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Add(1)
			go func() { defer wg.Done(); _, errs[i] = s.reserve(typ, u, []string{"rec-a", "rec-b"}[i], "", 0) }()
		}
		wg.Wait()
		assert.Equal(s.T(), int64(1), s.slots(typ, u))
		assert.True(s.T(), (errs[0] == nil) != (errs[1] == nil), "%v %v", errs[0], errs[1])
	})
}

func (s *FirstPublicationTestSuite) TestReserveAndSubmitRacingAtTheLimitNeverLeaveTheUserOver() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			u := s.draftUser("draft-race")
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); _, _ = s.reserve(typ, u, NewRecord, "", 1) }()
			go func() {
				defer wg.Done()
				_ = WithinSlotLimit(s.T().Context(), typ.name, u, 1, func() (string, int, error) {
					id, err := typ.addPending(s.T().Context(), u)
					if id != nil {
						s.track(typ, *id)
						return *id, 1, err
					}
					return "", 0, err
				})
			}()
			wg.Wait()
			assert.LessOrEqual(s.T(), s.slots(typ, u), int64(1))
		})
	}
}

func (s *FirstPublicationTestSuite) TestWithinSlotLimitWithdrawsASubmissionThatPutsTheUserOver() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			u := "draft-over"
			var ids []string
			submit := func() (string, int, error) {
				id, err := typ.addPending(s.T().Context(), u)
				if id != nil {
					ids = append(ids, *id)
					s.track(typ, *id)
					return *id, 1, err
				}
				return "", 0, err
			}
			require.NoError(s.T(), WithinSlotLimit(s.T().Context(), typ.name, u, 1, submit))
			assert.ErrorIs(s.T(), WithinSlotLimit(s.T().Context(), typ.name, u, 1, submit), ErrSlotLimit)
			assert.Equal(s.T(), int64(1), s.slots(typ, u))
			assert.Equal(s.T(), "withdrawn", s.versionDocAt(typ, ids[1], 1)["state"])
		})
	}
}

func (s *FirstPublicationTestSuite) TestParallelSubmitsFromOneDraftMakeOneSubmission() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			u := s.draftUser("draft-double")
			d, err := s.reserve(typ, u, NewRecord, "", 0)
			require.NoError(s.T(), err)
			var wg sync.WaitGroup
			var mu sync.Mutex
			won := 0
			for range 5 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ctx, _, err := ContextForDraft(s.T().Context(), typ.name, u, d.ID)
					if err != nil {
						assert.ErrorIs(s.T(), err, ErrDraftInvalid)
						return
					}
					id, err := typ.addPending(ctx, u)
					if err == nil && id != nil {
						s.track(typ, *id)
						mu.Lock()
						won++
						mu.Unlock()
					}
				}()
			}
			wg.Wait()
			assert.Equal(s.T(), 1, won)
			assert.Equal(s.T(), int64(1), s.slots(typ, u))
		})
	}
}

func (s *FirstPublicationTestSuite) TestAFailedSubmitCanBeRetriedAfterUnclaiming() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			u := s.draftUser("draft-unclaim")
			d, err := s.reserve(typ, u, NewRecord, "", 0)
			require.NoError(s.T(), err)
			_, token, err := ContextForDraft(ctx, typ.name, u, d.ID)
			require.NoError(s.T(), err)
			_, _, err = ContextForDraft(ctx, typ.name, u, d.ID)
			assert.ErrorIs(s.T(), err, ErrDraftInvalid, "claimed")

			require.NoError(s.T(), UnclaimDraft(ctx, d.ID, u, "a-losers-token"))
			_, _, err = ContextForDraft(ctx, typ.name, u, d.ID)
			assert.ErrorIs(s.T(), err, ErrDraftInvalid, "a wrong token leaves the winner's claim")

			require.NoError(s.T(), UnclaimDraft(ctx, d.ID, u, token))
			_, _, err = ContextForDraft(ctx, typ.name, u, d.ID)
			assert.NoError(s.T(), err)
			assert.Equal(s.T(), int64(1), s.slots(typ, u), "a claimed draft still counts")
		})
	}
}

func (s *FirstPublicationTestSuite) TestAClaimPastTheLeaseCanBeTakenAgain() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			u := s.draftUser("draft-lease")
			d, err := s.reserve(typ, u, NewRecord, "", 0)
			require.NoError(s.T(), err)
			_, first, err := ContextForDraft(ctx, typ.name, u, d.ID)
			require.NoError(s.T(), err)
			_, _, err = ContextForDraft(ctx, typ.name, u, d.ID)
			assert.ErrorIs(s.T(), err, ErrDraftInvalid, "a fresh claim is refused")

			_, err = database.Db.Collection(draftReservationCollection).UpdateOne(ctx, bson.M{"_id": d.ID},
				bson.M{"$set": bson.M{"claimed_at": time.Now().Add(-2 * draftClaimLease)}})
			require.NoError(s.T(), err)
			_, second, err := ContextForDraft(ctx, typ.name, u, d.ID)
			require.NoError(s.T(), err, "a stale claim is retaken")
			assert.NotEqual(s.T(), first, second)
		})
	}
}

func (s *FirstPublicationTestSuite) TestAnExpiredDraftStaysReadableAfterANewOne() {
	s.eachType(func(typ firstPublicationType, _ string) {
		u := s.draftUser("draft-expired-read")
		old, err := s.reserve(typ, u, "rec-1", "", 0)
		require.NoError(s.T(), err)
		_, err = database.Db.Collection(draftReservationCollection).UpdateOne(s.T().Context(),
			bson.M{"_id": old.ID}, bson.M{"$set": bson.M{"expires_at": time.Now().Add(-time.Hour)}})
		require.NoError(s.T(), err)
		fresh, err := s.reserve(typ, u, "rec-2", "", 0)
		require.NoError(s.T(), err)

		list, err := ListUserDrafts(s.T().Context(), typ.name, u)
		require.NoError(s.T(), err)
		require.Len(s.T(), list, 2)
		assert.Equal(s.T(), []string{fresh.ID, old.ID}, []string{list[0].ID, list[1].ID})
		others, err := ListUserDrafts(s.T().Context(), typ.name, "someone-else")
		require.NoError(s.T(), err)
		assert.Empty(s.T(), others)

		require.NoError(s.T(), ReleaseDraft(s.T().Context(), old.ID, u))
		list, err = ListUserDrafts(s.T().Context(), typ.name, u)
		require.NoError(s.T(), err)
		assert.Len(s.T(), list, 1)
	})
}

func (s *FirstPublicationTestSuite) TestOnlyARenewalRecordsASave() {
	s.eachType(func(typ firstPublicationType, _ string) {
		ctx := s.T().Context()
		u := s.draftUser("draft-saved")
		first, err := s.reserve(typ, u, "rec-1", "", 0)
		require.NoError(s.T(), err)
		assert.Nil(s.T(), first.LastSavedAt, "creation is not a save")

		again, err := s.reserve(typ, u, "rec-1", "", 0)
		require.NoError(s.T(), err)
		assert.Nil(s.T(), again.LastSavedAt, "reserving again is not a save")

		before := time.Now().Add(-time.Second)
		renewed, err := RenewDraft(ctx, first.ID, u, time.Hour)
		require.NoError(s.T(), err)
		require.NotNil(s.T(), renewed.LastSavedAt)
		assert.True(s.T(), renewed.LastSavedAt.After(before))

		reserved, err := s.reserve(typ, u, "rec-1", "", 0)
		require.NoError(s.T(), err)
		require.NotNil(s.T(), reserved.LastSavedAt, "reserving again keeps the save time")
		assert.True(s.T(), reserved.LastSavedAt.Equal(*renewed.LastSavedAt))

		listed, err := ListUserDrafts(ctx, typ.name, u)
		require.NoError(s.T(), err)
		require.Len(s.T(), listed, 1)
		require.NotNil(s.T(), listed[0].LastSavedAt)
		assert.True(s.T(), listed[0].LastSavedAt.Equal(*renewed.LastSavedAt))
	})
}

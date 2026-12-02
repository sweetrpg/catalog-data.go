package data

import (
	"sync"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

func (s *FirstPublicationTestSuite) versionDocAt(typ firstPublicationType, id string, version int) bson.M {
	var doc bson.M
	err := database.Db.Collection(typ.versionCollection).FindOne(s.T().Context(), bson.M{"record_id": id, "version": version}).Decode(&doc)
	require.NoError(s.T(), err)
	return doc
}

func (s *FirstPublicationTestSuite) eachType(f func(typ firstPublicationType, id string)) {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() { f(typ, s.pending(typ)) })
	}
}

func (s *FirstPublicationTestSuite) TestReviewerReturnKeepsTheSlotAndTheNote() {
	s.eachType(func(typ firstPublicationType, id string) {
		note := "needs a cover"
		require.NoError(s.T(), ReturnSubmission(s.T().Context(), typ.name, id, 1, "rita", &note))
		doc := s.versionDocAt(typ, id, 1)
		assert.Equal(s.T(), "returned", doc["state"])
		assert.Equal(s.T(), note, doc["review_note"])
		assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"))
		assert.Error(s.T(), typ.accept(s.T().Context(), id, nil, "rita"), "a returned version can't be accepted")
	})
}

func (s *FirstPublicationTestSuite) TestPullBackReturnsAndKeepsTheSlot() {
	s.eachType(func(typ firstPublicationType, id string) {
		require.NoError(s.T(), PullBackSubmission(s.T().Context(), typ.name, id, 1, "alice"))
		assert.Equal(s.T(), "returned", s.versionDocAt(typ, id, 1)["state"])
		assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"))
	})
}

func (s *FirstPublicationTestSuite) TestPullBackAndWithdrawHideSomeoneElsesVersion() {
	s.eachType(func(typ firstPublicationType, id string) {
		assert.ErrorIs(s.T(), PullBackSubmission(s.T().Context(), typ.name, id, 1, "bob"), ErrVersionNotFound)
		assert.ErrorIs(s.T(), WithdrawSubmission(s.T().Context(), typ.name, id, 1, "bob"), ErrVersionNotFound)
		assert.ErrorIs(s.T(), WithdrawSubmission(s.T().Context(), typ.name, id, 1, ""), ErrVersionNotFound)
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 1)["state"])
	})
}

func (s *FirstPublicationTestSuite) TestTransitionsRefuseAClaimedVersion() {
	s.eachType(func(typ firstPublicationType, id string) {
		s.claim(typ, id)
		ctx := s.T().Context()
		assert.ErrorIs(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"), ErrReviewInProgress)
		assert.ErrorIs(s.T(), WithdrawSubmission(ctx, typ.name, id, 1, "alice"), ErrReviewInProgress)
		assert.ErrorIs(s.T(), ReturnSubmission(ctx, typ.name, id, 1, "rita", nil), ErrReviewInProgress)
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 1)["state"])
	})
}

func (s *FirstPublicationTestSuite) TestWithdrawFreesTheSlotFromSubmittedOrReturned() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		require.NoError(s.T(), WithdrawSubmission(ctx, typ.name, id, 1, "alice"))
		assert.Equal(s.T(), "withdrawn", s.versionDocAt(typ, id, 1)["state"])
		assert.Equal(s.T(), int64(0), s.openCount(typ, "alice"))
		assert.ErrorIs(s.T(), WithdrawSubmission(ctx, typ.name, id, 1, "alice"), ErrWrongState)
	})
}

func (s *FirstPublicationTestSuite) TestResubmitMakesANewSubmittedVersionWithTheSameSubmissionID() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		note := "fix it"
		require.NoError(s.T(), ReturnSubmission(ctx, typ.name, id, 1, "rita", &note))
		sid := s.versionDocAt(typ, id, 1)["submission_id"]

		v, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 2, v)
		second := s.versionDocAt(typ, id, 2)
		assert.Equal(s.T(), "submitted", second["state"])
		assert.Equal(s.T(), sid, second["submission_id"])
		assert.Nil(s.T(), second["base_version"], "a never-published record stays base-less")
		assert.Nil(s.T(), second["review_note"], "the comment stays on the earlier version")
		first := s.versionDocAt(typ, id, 1)
		assert.Equal(s.T(), "withdrawn", first["state"])
		assert.Equal(s.T(), note, first["review_note"])
		assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"))
	})
}

func (s *FirstPublicationTestSuite) TestResubmitAfterACrashBetweenItsTwoWritesAddsNoThirdVersion() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		// Crash after the new version was written, before the returned one was withdrawn.
		doc := s.versionDocAt(typ, id, 1)
		doc["_id"], doc["version"], doc["state"], doc["resubmitted_from"] = id+"-v2", int32(2), "submitted", int32(1)
		_, err := database.Db.Collection(typ.versionCollection).InsertOne(ctx, doc)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"))

		v, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 2, v)
		assert.Equal(s.T(), "withdrawn", s.versionDocAt(typ, id, 1)["state"])
		n, err := database.Db.Collection(typ.versionCollection).CountDocuments(ctx, bson.M{"record_id": id})
		require.NoError(s.T(), err)
		assert.Equal(s.T(), int64(2), n)
		assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"))
	})
}

func (s *FirstPublicationTestSuite) TestResubmitRefusals() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		_, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		assert.ErrorIs(s.T(), err, ErrWrongState, "still submitted")
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		_, err = ResubmitSubmission(ctx, typ.name, id, 1, "bob", nil)
		assert.ErrorIs(s.T(), err, ErrVersionNotFound)
		_, err = ResubmitSubmission(ctx, typ.name, id, 1, "alice", bson.M{"submitted_by": "bob"})
		assert.Error(s.T(), err, "lifecycle fields can't be overridden")
	})
}

func (s *FirstPublicationTestSuite) TestAClosedNeverPublishedRecordKeepsItsMetaAndNotes() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), reviewActions[typ.name].reject(ctx, id, "rita"))
		_, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		assert.ErrorIs(s.T(), err, ErrWrongState, "only a returned version can be resubmitted")

		assert.Equal(s.T(), int32(0), s.currentVersion(typ, id), "the meta stays, pointer 0")
		found, err := typ.get(ctx, id)
		require.NoError(s.T(), err)
		assert.False(s.T(), found)
		seen, err := typ.readVersion(ctx, id, VersionReader{UserID: "alice"})
		require.NoError(s.T(), err)
		assert.True(s.T(), seen, "the submitter still reads it")
		assert.Equal(s.T(), int64(0), s.openCount(typ, "alice"))
	})
}

func (s *FirstPublicationTestSuite) TestOnlyTheOwnerAndReviewersReadAReturnedVersion() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), ReturnSubmission(ctx, typ.name, id, 1, "rita", nil))
		for name, tc := range map[string]struct {
			reader VersionReader
			sees   bool
		}{
			"owner": {VersionReader{UserID: "alice"}, true}, "reviewer": {VersionReader{UserID: "rita", Reviewer: true}, true},
			"other": {VersionReader{UserID: "bob"}, false}, "signedOut": {VersionReader{}, false},
		} {
			seen, err := typ.readVersion(ctx, id, tc.reader)
			require.NoError(s.T(), err, name)
			assert.Equal(s.T(), tc.sees, seen, name)
		}
	})
}

func (s *FirstPublicationTestSuite) docCount(typ firstPublicationType, id string) int64 {
	n, err := database.Db.Collection(typ.versionCollection).CountDocuments(s.T().Context(), bson.M{"record_id": id})
	require.NoError(s.T(), err)
	return n
}

func (s *FirstPublicationTestSuite) TestResubmitRetryAfterACrashBeforeTheInsertMakesTheVersion() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		// A first attempt that died before writing anything leaves nothing behind.
		assert.Equal(s.T(), int64(1), s.docCount(typ, id))
		v, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 2, v)
	})
}

func (s *FirstPublicationTestSuite) TestResubmitTwiceReturnsTheSameVersion() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		first, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		again, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err, "already withdrawn with a live new version is a success")
		assert.Equal(s.T(), first, again)
		assert.Equal(s.T(), int64(2), s.docCount(typ, id))
		assert.Equal(s.T(), 2, int(s.versionDocAt(typ, id, 1)["resulting_version"].(int32)))
	})
}

func (s *FirstPublicationTestSuite) TestConcurrentResubmitsMakeOneVersion() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		versions := make([]int, 4)
		var wg sync.WaitGroup
		for i := range versions {
			wg.Add(1)
			go func() {
				defer wg.Done()
				versions[i], _ = ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
			}()
		}
		wg.Wait()
		assert.Equal(s.T(), int64(2), s.docCount(typ, id))
		assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"))
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])
		for _, v := range versions {
			assert.Contains(s.T(), []int{0, 2}, v)
		}
	})
}

func (s *FirstPublicationTestSuite) TestAWithdrawBeforeTheResubmitFinishesRemovesTheNewVersion() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		// The new version is written, then the submitter withdraws the returned one.
		doc := s.versionDocAt(typ, id, 1)
		doc["_id"], doc["version"], doc["state"], doc["resubmitted_from"] = id+"-v2", int32(2), "submitted", int32(1)
		_, err := database.Db.Collection(typ.versionCollection).InsertOne(ctx, doc)
		require.NoError(s.T(), err)
		require.NoError(s.T(), WithdrawSubmission(ctx, typ.name, id, 1, "alice"))

		_, err = ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		assert.ErrorIs(s.T(), err, ErrWrongState)
		assert.Equal(s.T(), int64(1), s.docCount(typ, id), "the new version is gone")
		assert.Equal(s.T(), int64(0), s.openCount(typ, "alice"))
	})
}

func (s *FirstPublicationTestSuite) TestResubmitAndWithdrawRacingLeaveOneConsistentOutcome() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		var resubmitErr, withdrawErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _, resubmitErr = ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil) }()
		go func() { defer wg.Done(); withdrawErr = WithdrawSubmission(ctx, typ.name, id, 1, "alice") }()
		wg.Wait()
		assert.Equal(s.T(), "withdrawn", s.versionDocAt(typ, id, 1)["state"])
		if withdrawErr == nil {
			assert.ErrorIs(s.T(), resubmitErr, ErrWrongState)
			assert.Equal(s.T(), int64(0), s.openCount(typ, "alice"))
			assert.Equal(s.T(), int64(1), s.docCount(typ, id))
			return
		}
		require.NoError(s.T(), resubmitErr)
		assert.ErrorIs(s.T(), withdrawErr, ErrWrongState)
		assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"))
	})
}

func (s *FirstPublicationTestSuite) TestReturnAndAcceptRacingNeverBothSucceed() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		var returnErr, acceptErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); returnErr = ReturnSubmission(ctx, typ.name, id, 1, "rita", nil) }()
		go func() { defer wg.Done(); acceptErr = typ.accept(ctx, id, nil, "rita") }()
		wg.Wait()
		assert.True(s.T(), (returnErr == nil) != (acceptErr == nil), "return: %v, accept: %v", returnErr, acceptErr)
	})
}

func (s *FirstPublicationTestSuite) TestAWithdrawnOrPulledBackNeverPublishedRecordKeepsItsMeta() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		require.NoError(s.T(), WithdrawSubmission(ctx, typ.name, id, 1, "alice"))
		assert.Equal(s.T(), int32(0), s.currentVersion(typ, id), "the meta stays, pointer 0")
		found, err := typ.get(ctx, id)
		require.NoError(s.T(), err)
		assert.False(s.T(), found)
		seen, err := typ.readVersion(ctx, id, VersionReader{UserID: "alice"})
		require.NoError(s.T(), err)
		assert.True(s.T(), seen)
		assert.Equal(s.T(), int64(0), s.openCount(typ, "alice"))
	})
}

func (s *FirstPublicationTestSuite) TestWithdrawingASubmittedNeverPublishedRecordKeepsItsMeta() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), WithdrawSubmission(ctx, typ.name, id, 1, "alice"))
		assert.Equal(s.T(), int32(0), s.currentVersion(typ, id))
		seen, err := typ.readVersion(ctx, id, VersionReader{UserID: "alice"})
		require.NoError(s.T(), err)
		assert.True(s.T(), seen)
		assert.Equal(s.T(), int64(0), s.openCount(typ, "alice"))
	})
}

func (s *FirstPublicationTestSuite) TestResubmitOfAnEditKeepsItsBaseAndStagedAssets() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		fields := bson.M{"base_version": 3}
		if typ.name == "volume" {
			fields["staged_cover_asset_id"] = "asset-1"
		}
		s.setVersionFields(typ, id, fields)
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		_, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		second := s.versionDocAt(typ, id, 2)
		assert.EqualValues(s.T(), 3, second["base_version"])
		if typ.name == "volume" {
			assert.Equal(s.T(), "asset-1", second["staged_cover_asset_id"])
		}
	})
}

func (s *FirstPublicationTestSuite) TestResubmitChangesAreLimitedToTheEntitysContentFields() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		for _, field := range []string{"no_such_field", "state", "base_version", "claim", "base_credits"} {
			_, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", bson.M{field: "x"})
			assert.Error(s.T(), err, field)
		}
		assert.Equal(s.T(), int64(1), s.docCount(typ, id))
		_, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", bson.M{"notes": "revised"})
		require.NoError(s.T(), err)
		assert.Equal(s.T(), "revised", s.versionDocAt(typ, id, 2)["notes"])
	})
}

func (s *FirstPublicationTestSuite) TestAStaleRepeatNeverTouchesALaterResubmission() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		_, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 2, "alice"))
		v3, err := ResubmitSubmission(ctx, typ.name, id, 2, "alice", nil)
		require.NoError(s.T(), err)
		require.Equal(s.T(), 3, v3)

		again, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 2, again, "v1's own child")
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 3)["state"])
		assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"))
	})
}

func (s *FirstPublicationTestSuite) TestResubmitChangesMustDecodeIntoTheFieldType() {
	s.eachType(func(typ firstPublicationType, id string) {
		require.NoError(s.T(), PullBackSubmission(s.T().Context(), typ.name, id, 1, "alice"))
		_, err := ResubmitSubmission(s.T().Context(), typ.name, id, 1, "alice", bson.M{"notes": 5})
		assert.Error(s.T(), err)
		assert.Equal(s.T(), int64(1), s.docCount(typ, id))
	})
}

// reserveOn simulates a resubmit that reserved number n on version 1 and died before inserting.
func (s *FirstPublicationTestSuite) reserveOn(typ firstPublicationType, id string, n int) {
	s.setVersionFields(typ, id, bson.M{"resubmitted_to": n})
}

func (s *FirstPublicationTestSuite) TestAReservationWithNoChildIsReusedByTheRetry() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		s.reserveOn(typ, id, 2)
		v, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 2, v)
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])
		assert.EqualValues(s.T(), 2, s.versionDocAt(typ, id, 1)["resulting_version"])
	})
}

func (s *FirstPublicationTestSuite) TestAReservationWhoseNumberWasTakenGetsANewNumber() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		s.reserveOn(typ, id, 2)
		other := s.versionDocAt(typ, id, 1)
		other["_id"], other["version"], other["state"] = id+"-other", int32(2), "withdrawn"
		delete(other, "resubmitted_to")
		_, err := database.Db.Collection(typ.versionCollection).InsertOne(ctx, other)
		require.NoError(s.T(), err)

		v, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 3, v)
		assert.Equal(s.T(), id+"-other", s.versionDocAt(typ, id, 2)["_id"], "the other version is untouched")
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 3)["state"])
		assert.EqualValues(s.T(), 3, s.versionDocAt(typ, id, 1)["resulting_version"])
		assert.Equal(s.T(), int64(3), s.docCount(typ, id))
	})
}

func (s *FirstPublicationTestSuite) TestAWithdrawAfterAReservationLeavesNothingToResubmit() {
	s.eachType(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		require.NoError(s.T(), PullBackSubmission(ctx, typ.name, id, 1, "alice"))
		s.reserveOn(typ, id, 2)
		require.NoError(s.T(), WithdrawSubmission(ctx, typ.name, id, 1, "alice"))
		_, err := ResubmitSubmission(ctx, typ.name, id, 1, "alice", nil)
		assert.ErrorIs(s.T(), err, ErrWrongState)
		assert.Equal(s.T(), int64(1), s.docCount(typ, id))
		assert.Equal(s.T(), int64(0), s.openCount(typ, "alice"))
	})
}

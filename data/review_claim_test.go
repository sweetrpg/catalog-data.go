package data

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
)

// reviewActions are the retract and reject entry points per type, which the shared
// first-publication table doesn't carry.
var reviewActions = map[string]struct {
	retract func(c context.Context, id, submitter string) error
	reject  func(c context.Context, id, reviewer string) error
}{
	"publisher": {
		func(c context.Context, id, by string) error {
			_, err := RetractPublisherVersion(c, id, 1, by)
			return err
		},
		func(c context.Context, id, by string) error { return RejectPublisherVersion(c, id, 1, by, nil) },
	},
	"studio": {
		func(c context.Context, id, by string) error { _, err := RetractStudioVersion(c, id, 1, by); return err },
		func(c context.Context, id, by string) error { return RejectStudioVersion(c, id, 1, by, nil) },
	},
	"person": {
		func(c context.Context, id, by string) error { _, err := RetractPersonVersion(c, id, 1, by); return err },
		func(c context.Context, id, by string) error { return RejectPersonVersion(c, id, 1, by, nil) },
	},
	"license": {
		func(c context.Context, id, by string) error {
			_, err := RetractLicenseVersion(c, id, 1, by)
			return err
		},
		func(c context.Context, id, by string) error { return RejectLicenseVersion(c, id, 1, by, nil) },
	},
	"volume": {
		func(c context.Context, id, by string) error { _, err := RetractVolumeVersion(c, id, 1, by); return err },
		func(c context.Context, id, by string) error { return RejectVolumeVersion(c, id, 1, by, nil) },
	},
}

func (s *FirstPublicationTestSuite) state(typ firstPublicationType, id string) string {
	st, _ := s.versionDoc(typ, id)["state"].(string)
	return st
}

func (s *FirstPublicationTestSuite) claim(typ firstPublicationType, id string) string {
	token, err := claimVersions(s.T().Context(), typ.versionCollection, []VersionRef{{id, 1}}, "rev")
	require.NoError(s.T(), err)
	return token
}

func (s *FirstPublicationTestSuite) TestAClaimedVersionRefusesRetractRejectAndASecondReviewButStaysSubmitted() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			t, ctx := s.T(), s.T().Context()
			id := s.pending(typ)
			s.claim(typ, id)
			actions := reviewActions[typ.name]

			require.ErrorIs(t, actions.retract(ctx, id, "alice"), ErrReviewInProgress)
			require.ErrorIs(t, actions.reject(ctx, id, "rev2"), ErrReviewInProgress)
			require.ErrorIs(t, typ.accept(ctx, id, nil, "rev2"), ErrReviewInProgress)
			require.Equal(t, "submitted", s.state(typ, id))
			require.EqualValues(t, 0, s.currentVersion(typ, id))
		})
	}
}

func (s *FirstPublicationTestSuite) TestCancelThenAcceptResumesAStuckClaim() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			t, ctx := s.T(), s.T().Context()
			id := s.pending(typ)
			s.claim(typ, id)
			require.ErrorIs(t, typ.accept(ctx, id, nil, "rev"), ErrReviewInProgress)

			cleared, err := CancelReviewClaim(ctx, typ.name, id, 1, "rev")
			require.NoError(t, err)
			require.True(t, cleared)
			require.NoError(t, typ.accept(ctx, id, nil, "rev"))
			require.EqualValues(t, 1, s.currentVersion(typ, id))
			require.Equal(t, "live", s.state(typ, id))
			require.NotContains(t, s.versionDoc(typ, id), "claim", "a finished review leaves no claim")
		})
	}
}

func (s *FirstPublicationTestSuite) TestRacingAcceptAndRetractHaveExactlyOneWinnerAndAConsistentRecord() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			t, ctx := s.T(), s.T().Context()
			for round := 0; round < 10; round++ {
				id := s.pending(typ)
				var wg sync.WaitGroup
				var acceptErr, retractErr error
				wg.Add(2)
				go func() { defer wg.Done(); acceptErr = typ.accept(ctx, id, nil, "rev") }()
				go func() { defer wg.Done(); retractErr = reviewActions[typ.name].retract(ctx, id, "alice") }()
				wg.Wait()

				require.False(t, acceptErr == nil && retractErr == nil, "both succeeded")
				if acceptErr == nil {
					require.Equal(t, "live", s.state(typ, id))
					require.EqualValues(t, 1, s.currentVersion(typ, id))
				} else {
					require.Equal(t, "withdrawn", s.state(typ, id))
					require.EqualValues(t, 0, s.currentVersion(typ, id))
				}
			}
		})
	}
}

func (s *FirstPublicationTestSuite) TestRacingClaimsHaveOneWinner() {
	typ := firstPublicationTypes()[0]
	id := s.pending(typ)
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = claimVersions(s.T().Context(), typ.versionCollection, []VersionRef{{id, 1}}, "rev")
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else {
			require.ErrorIs(s.T(), err, ErrReviewInProgress)
		}
	}
	require.Equal(s.T(), 1, won)
}

func (s *FirstPublicationTestSuite) TestClaimingSeveralVersionsIsAllOrNothing() {
	typ := firstPublicationTypes()[0]
	a, b := s.pending(typ), s.pending(typ)
	s.claim(typ, b)

	_, err := claimVersions(s.T().Context(), typ.versionCollection, []VersionRef{{a, 1}, {b, 1}}, "rev2")
	require.ErrorIs(s.T(), err, ErrReviewInProgress)
	require.NotContains(s.T(), s.versionDoc(typ, a), "claim", "the first claim is released when the second fails")
}

func (s *FirstPublicationTestSuite) TestReleaseWithAStaleTokenLeavesTheNewerClaim() {
	typ := firstPublicationTypes()[0]
	id := s.pending(typ)
	s.claim(typ, id)

	releaseClaims(s.T().Context(), typ.versionCollection, []VersionRef{{id, 1}}, "stale-token")
	require.Contains(s.T(), s.versionDoc(typ, id), "claim")
}

func (s *FirstPublicationTestSuite) TestClaimingAVersionThatIsNotSubmittedIsRefused() {
	typ := firstPublicationTypes()[0]
	id := s.pending(typ)
	s.setVersionFields(typ, id, bson.M{"state": "withdrawn"})

	_, err := claimVersions(s.T().Context(), typ.versionCollection, []VersionRef{{id, 1}}, "rev")
	require.ErrorIs(s.T(), err, errNotClaimable)
}

func (s *FirstPublicationTestSuite) TestCancellingAnUnclaimedVersionReportsNothingCleared() {
	typ := firstPublicationTypes()[0]
	id := s.pending(typ)

	cleared, err := CancelReviewClaim(s.T().Context(), typ.name, id, 1, "rev")
	require.NoError(s.T(), err)
	require.False(s.T(), cleared)
	_, err = CancelReviewClaim(s.T().Context(), typ.name, "missing", 1, "rev")
	require.ErrorIs(s.T(), err, ErrVersionNotFound)
}

func (s *FirstPublicationTestSuite) TestACancelledContextLeavesNoClaimBehind() {
	typ := firstPublicationTypes()[0]
	a, b := s.pending(typ), s.pending(typ)
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()

	_, err := claimVersions(ctx, typ.versionCollection, []VersionRef{{a, 1}, {b, 1}}, "rev")
	require.Error(s.T(), err)
	require.NotContains(s.T(), s.versionDoc(typ, a), "claim")
	require.NotContains(s.T(), s.versionDoc(typ, b), "claim")
}

func (s *FirstPublicationTestSuite) TestClaimingAMissingVersionIsDistinctFromNotSubmitted() {
	typ := firstPublicationTypes()[0]
	_, err := claimVersions(s.T().Context(), typ.versionCollection, []VersionRef{{"missing", 1}}, "rev")
	require.ErrorIs(s.T(), err, errClaimMissing)
}

func (s *FirstPublicationTestSuite) TestRacingAcceptAndRejectHaveOneWinner() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			t, ctx := s.T(), s.T().Context()
			for round := 0; round < 10; round++ {
				id := s.pending(typ)
				var wg sync.WaitGroup
				var acceptErr, rejectErr error
				wg.Add(2)
				go func() { defer wg.Done(); acceptErr = typ.accept(ctx, id, nil, "rev") }()
				go func() { defer wg.Done(); rejectErr = reviewActions[typ.name].reject(ctx, id, "rev2") }()
				wg.Wait()

				require.False(t, acceptErr == nil && rejectErr == nil, "both succeeded")
				if acceptErr == nil {
					require.Equal(t, "live", s.state(typ, id))
					require.EqualValues(t, 1, s.currentVersion(typ, id))
				} else {
					require.Equal(t, "rejected", s.state(typ, id))
					require.EqualValues(t, 0, s.currentVersion(typ, id))
				}
			}
		})
	}
}

func (s *FirstPublicationTestSuite) TestRacingDoubleAcceptPublishesOnce() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			t, ctx := s.T(), s.T().Context()
			id := s.pending(typ)
			errs := make([]error, 2)
			var wg sync.WaitGroup
			for i := range errs {
				wg.Add(1)
				go func() { defer wg.Done(); errs[i] = typ.accept(ctx, id, nil, "rev") }()
			}
			wg.Wait()

			for _, err := range errs {
				if err != nil {
					require.ErrorIs(t, err, ErrReviewInProgress)
				}
			}
			require.True(t, errs[0] == nil || errs[1] == nil)
			require.Equal(t, "live", s.state(typ, id))
			require.EqualValues(t, 1, s.currentVersion(typ, id))
		})
	}
}

func (s *FirstPublicationTestSuite) TestRepeatAcceptsAfterACrashMoveThePointerOnce() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			t, ctx := s.T(), s.T().Context()
			id := s.pending(typ)
			// Crash after the version went live, before the pointer moved.
			s.setVersionFields(typ, id, bson.M{"state": "live", "reviewed_by": "rev"})
			var wg sync.WaitGroup
			for i := 0; i < 4; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); assert.NoError(t, typ.accept(ctx, id, nil, "rev2")) }()
			}
			wg.Wait()
			require.EqualValues(t, 1, s.currentVersion(typ, id))
		})
	}
}

func (s *FirstPublicationTestSuite) TestCrashMidAcceptKeepsItsClaimUntilCancelled() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			t, ctx := s.T(), s.T().Context()
			id := s.pending(typ)
			s.claim(typ, id)
			s.setVersionFields(typ, id, bson.M{"state": "live", "reviewed_by": "rev"})

			require.ErrorIs(t, typ.accept(ctx, id, nil, "rev2"), ErrReviewInProgress)
			require.EqualValues(t, 0, s.currentVersion(typ, id))

			_, err := CancelReviewClaim(ctx, typ.name, id, 1, "rev2")
			require.NoError(t, err)
			require.NoError(t, typ.accept(ctx, id, nil, "rev2"))
			require.EqualValues(t, 1, s.currentVersion(typ, id))
		})
	}
}

func (s *FirstPublicationTestSuite) TestANonOwnerRetractDoesNotRevealAClaim() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			id := s.pending(typ)
			s.claim(typ, id)

			err := reviewActions[typ.name].retract(s.T().Context(), id, "mallory")
			require.ErrorIs(s.T(), err, ErrVersionNotFound)
			require.NotErrorIs(s.T(), err, ErrReviewInProgress)
		})
	}
}

func (s *FirstPublicationTestSuite) TestClaimNeverAppearsInVersionJSON() {
	typ := firstPublicationTypes()[0]
	id := s.pending(typ)
	token := s.claim(typ, id)

	v, err := GetPublisherVersion(s.T().Context(), id, 1, VersionReader{UserID: "rev", Reviewer: true})
	require.NoError(s.T(), err)
	body, err := json.Marshal(v)
	require.NoError(s.T(), err)
	require.NotContains(s.T(), string(body), token)
	require.NotContains(s.T(), string(body), "claim")
}

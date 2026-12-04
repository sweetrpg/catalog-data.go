package data

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	"github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

type PendingQueriesTestSuite struct {
	suite.Suite
}

func (s *PendingQueriesTestSuite) SetupTest() {
	_ = os.Setenv(constants.DB_URI, os.Getenv("TEST_DB_URI"))
	logging.Init()
	database.SetupDatabase()
	require.NoError(s.T(), EnsurePublisherVersioningIndexes(s.T().Context()))
	require.NoError(s.T(), EnsureVolumeVersioningIndexes(s.T().Context()))
}

func (s *PendingQueriesTestSuite) cleanup(meta, versions, id string) {
	s.T().Cleanup(func() {
		_, _ = database.Db.Collection(meta).DeleteOne(context.Background(), bson.M{"_id": id})
		_, _ = database.Db.Collection(versions).DeleteMany(context.Background(), bson.M{"record_id": id})
	})
}

func (s *PendingQueriesTestSuite) pendingPublisher(name, by string) string {
	id, err := AddPendingPublisher(s.T().Context(), &vo.PublisherVO{Name: name}, by)
	require.NoError(s.T(), err)
	s.cleanup(publisherMetaCollection, publisherVersionCollection, *id)
	return *id
}

func (s *PendingQueriesTestSuite) pendingVolume(by string, publisherID string) string {
	id, err := AddPendingVolume(s.T().Context(), &vo.VolumeVO{Title: "Vol " + by}, by, nil, nil)
	require.NoError(s.T(), err)
	s.cleanup(volumeMetaCollection, volumeVersionCollection, *id)
	_, err = database.Db.Collection(volumeVersionCollection).UpdateOne(s.T().Context(),
		bson.M{"record_id": *id}, bson.M{"$set": bson.M{"publisher_ids": []string{publisherID}}})
	require.NoError(s.T(), err)
	return *id
}

func recordIDs[V any](items []*V, id func(*V) string) []string {
	out := make([]string, len(items))
	for i, v := range items {
		out[i] = id(v)
	}
	return out
}

func (s *PendingQueriesTestSuite) TestSubmitterListsOnlyTheirOwnPendingRecords() {
	t, ctx := s.T(), s.T().Context()
	mine := s.pendingPublisher("Mine", "alice")
	theirs := s.pendingPublisher("Theirs", "bob")

	items, total, err := ListPendingPublishers(ctx, VersionReader{UserID: "alice"}, 0, 0)
	require.NoError(t, err)
	ids := recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID })
	require.Contains(t, ids, mine)
	require.NotContains(t, ids, theirs)
	require.Equal(t, int64(len(items)), total)
}

func (s *PendingQueriesTestSuite) TestReviewerListsEverySubmittersRecords() {
	t, ctx := s.T(), s.T().Context()
	a := s.pendingPublisher("A", "alice")
	b := s.pendingPublisher("B", "bob")

	items, _, err := ListPendingPublishers(ctx, VersionReader{UserID: "rev", Reviewer: true}, 0, 0)
	require.NoError(t, err)
	ids := recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID })
	require.Contains(t, ids, a)
	require.Contains(t, ids, b)
}

func (s *PendingQueriesTestSuite) TestSignedOutReaderFailsClosed() {
	s.pendingPublisher("Hidden", "alice")
	_, _, err := ListPendingPublishers(s.T().Context(), VersionReader{}, 0, 0)
	require.ErrorIs(s.T(), err, ErrSubmitterRequired)
	_, _, err = ListPendingVolumes(s.T().Context(), VersionReader{}, 0, 0)
	require.ErrorIs(s.T(), err, ErrSubmitterRequired)
}

func (s *PendingQueriesTestSuite) TestPagesWindowAndCountAgree() {
	t, ctx := s.T(), s.T().Context()
	user := fmt.Sprintf("pager-%d", os.Getpid())
	for i := 0; i < 3; i++ {
		s.pendingPublisher(fmt.Sprintf("P%d", i), user)
	}
	items, total, err := ListPendingPublishers(ctx, VersionReader{UserID: user}, 1, 1)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, int64(3), total)
}

func (s *PendingQueriesTestSuite) TestPublishedAndSecondVersionsAreNotPendingNewRecords() {
	t, ctx := s.T(), s.T().Context()
	user := fmt.Sprintf("mixed-%d", os.Getpid())
	id := s.pendingPublisher("Accepted", user)
	_, _, err := AcceptPublisherVersion(ctx, id, 1, nil, "rev", nil)
	require.NoError(t, err)

	items, total, err := ListPendingPublishers(ctx, VersionReader{UserID: user}, 0, 0)
	require.NoError(t, err)
	require.Empty(t, items)
	require.Zero(t, total)
}

func (s *PendingQueriesTestSuite) TestPendingVolumesCanBeLookedUpByReference() {
	t, ctx := s.T(), s.T().Context()
	pub := s.pendingPublisher("Ref Press", "alice")
	mine := s.pendingVolume("alice", pub)
	other := s.pendingVolume("bob", pub)

	items, _, err := ListPendingVolumesReferencing(ctx, VersionReader{UserID: "alice"}, ReferencePublisher, pub, 0, 0)
	require.NoError(t, err)
	require.Equal(t, []string{mine}, recordIDs(items, func(v *vo.VolumeVersionVO) string { return v.RecordID }))

	items, _, err = ListPendingVolumesReferencing(ctx, VersionReader{UserID: "rev", Reviewer: true}, ReferencePublisher, pub, 0, 0)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{mine, other}, recordIDs(items, func(v *vo.VolumeVersionVO) string { return v.RecordID }))

	_, _, err = ListPendingVolumesReferencing(ctx, VersionReader{UserID: "alice"}, "system", pub, 0, 0)
	require.ErrorIs(t, err, ErrUnknownReferenceKind)
}

func (s *PendingQueriesTestSuite) TestNameMatchIgnoresCaseAndHidesOthersPendingRecords() {
	t, ctx := s.T(), s.T().Context()
	name := fmt.Sprintf("Dragon Press %d", os.Getpid())
	live, err := AddPublisher(ctx, &vo.PublisherVO{Name: name, CreatedBy: "carol"})
	require.NoError(t, err)
	s.cleanup(publisherMetaCollection, publisherVersionCollection, *live)
	mine := s.pendingPublisher(name, "alice")
	theirs := s.pendingPublisher(name, "bob")

	ids := func(r VersionReader) []string {
		items, _, err := FindPublisherNameMatches(ctx, r, "DRAGON press "+fmt.Sprint(os.Getpid()))
		require.NoError(t, err)
		return recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID })
	}
	require.ElementsMatch(t, []string{*live, mine}, ids(VersionReader{UserID: "alice"}))
	require.ElementsMatch(t, []string{*live, mine, theirs}, ids(VersionReader{UserID: "rev", Reviewer: true}))
	require.Equal(t, []string{*live}, ids(VersionReader{}))
}

func (s *PendingQueriesTestSuite) TestNameMatchDoesNotLeakPendingRecordsAcrossSubmitterIDsThatDifferByCase() {
	t, ctx := s.T(), s.T().Context()
	name := fmt.Sprintf("Case Press %d", os.Getpid())
	upper := s.pendingPublisher(name, "Alice")
	lower := s.pendingPublisher(name, "alice")

	items, _, err := FindPublisherNameMatches(ctx, VersionReader{UserID: "alice"}, name)
	require.NoError(t, err)
	require.Equal(t, []string{lower}, recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID }))
	items, _, err = FindPublisherNameMatches(ctx, VersionReader{UserID: "Alice"}, name)
	require.NoError(t, err)
	require.Equal(t, []string{upper}, recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID }))
}

func (s *PendingQueriesTestSuite) TestNameMatchKeepsPublishedRecordsWhenPendingOnesFillTheCap() {
	t, ctx := s.T(), s.T().Context()
	name := fmt.Sprintf("Crowded Press %d", os.Getpid())
	live, err := AddPublisher(ctx, &vo.PublisherVO{Name: name, CreatedBy: "carol"})
	require.NoError(t, err)
	s.cleanup(publisherMetaCollection, publisherVersionCollection, *live)
	for i := 0; i < maxNameMatches+2; i++ {
		s.pendingPublisher(name, "alice")
	}

	items, truncated, err := FindPublisherNameMatches(ctx, VersionReader{UserID: "alice"}, name)
	require.NoError(t, err)
	require.Len(t, items, maxNameMatches)
	require.True(t, truncated)
	require.Contains(t, recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID }), *live)
}

func (s *PendingQueriesTestSuite) TestNameMatchExcludesSoftDeletedPublishedRecords() {
	t, ctx := s.T(), s.T().Context()
	name := fmt.Sprintf("Gone Press %d", os.Getpid())
	live, err := AddPublisher(ctx, &vo.PublisherVO{Name: name, CreatedBy: "carol"})
	require.NoError(t, err)
	s.cleanup(publisherMetaCollection, publisherVersionCollection, *live)
	require.NoError(t, SoftDeletePublisher(ctx, *live, "admin"))

	items, _, err := FindPublisherNameMatches(ctx, VersionReader{UserID: "alice"}, name)
	require.NoError(t, err)
	require.Empty(t, items)
}

func (s *PendingQueriesTestSuite) TestStudioPersonAndLicenseListsAndNameMatches() {
	t, ctx := s.T(), s.T().Context()
	name := fmt.Sprintf("Shared Name %d", os.Getpid())
	studio, err := AddPendingStudio(ctx, &vo.StudioVO{Name: name}, "alice")
	require.NoError(t, err)
	s.cleanup(studioMetaCollection, studioVersionCollection, *studio)
	person, err := AddPendingPerson(ctx, &vo.PersonVO{Name: name}, "alice")
	require.NoError(t, err)
	s.cleanup(personMetaCollection, personVersionCollection, *person)
	license, err := AddPendingLicense(ctx, &vo.LicenseVO{Title: name}, "alice")
	require.NoError(t, err)
	s.cleanup(licenseMetaCollection, licenseVersionCollection, *license)
	mine, other := VersionReader{UserID: "alice"}, VersionReader{UserID: "bob"}

	studios, _, err := ListPendingStudios(ctx, mine, 0, 0)
	require.NoError(t, err)
	require.Contains(t, recordIDs(studios, func(v *vo.StudioVersionVO) string { return v.RecordID }), *studio)
	persons, _, err := ListPendingPersons(ctx, mine, 0, 0)
	require.NoError(t, err)
	require.Contains(t, recordIDs(persons, func(v *vo.PersonVersionVO) string { return v.RecordID }), *person)
	licenses, _, err := ListPendingLicenses(ctx, mine, 0, 0)
	require.NoError(t, err)
	require.Contains(t, recordIDs(licenses, func(v *vo.LicenseVersionVO) string { return v.RecordID }), *license)

	sm, _, err := FindStudioNameMatches(ctx, mine, name)
	require.NoError(t, err)
	require.Len(t, sm, 1)
	pm, _, err := FindPersonNameMatches(ctx, mine, name)
	require.NoError(t, err)
	require.Len(t, pm, 1)
	lm, _, err := FindLicenseNameMatches(ctx, mine, name)
	require.NoError(t, err)
	require.Len(t, lm, 1)
	sm, _, _ = FindStudioNameMatches(ctx, other, name)
	pm, _, _ = FindPersonNameMatches(ctx, other, name)
	lm, _, _ = FindLicenseNameMatches(ctx, other, name)
	require.Empty(t, sm)
	require.Empty(t, pm)
	require.Empty(t, lm)
}

func (s *PendingQueriesTestSuite) TestReferenceLookupForStudioLicenseAndPersonCredits() {
	t, ctx := s.T(), s.T().Context()
	id, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Refs"}, "alice", nil, nil)
	require.NoError(t, err)
	s.cleanup(volumeMetaCollection, volumeVersionCollection, *id)
	_, err = database.Db.Collection(volumeVersionCollection).UpdateOne(ctx, bson.M{"record_id": *id}, bson.M{"$set": bson.M{
		"studio_ids": []string{"st1"}, "license_ids": []string{"li1"},
		"pending_credits": []bson.M{{"person_id": "pe1", "role": "author"}},
	}})
	require.NoError(t, err)

	for kind, ref := range map[string]string{ReferenceStudio: "st1", ReferenceLicense: "li1", ReferencePerson: "pe1"} {
		items, _, err := ListPendingVolumesReferencing(ctx, VersionReader{UserID: "alice"}, kind, ref, 0, 0)
		require.NoError(t, err, kind)
		require.Equal(t, []string{*id}, recordIDs(items, func(v *vo.VolumeVersionVO) string { return v.RecordID }), kind)
		items, _, err = ListPendingVolumesReferencing(ctx, VersionReader{UserID: "bob"}, kind, ref, 0, 0)
		require.NoError(t, err, kind)
		require.Empty(t, items, kind)
	}
}

func (s *PendingQueriesTestSuite) TestPagesRunOldestSubmissionFirstAndNegativeStartIsZero() {
	t, ctx := s.T(), s.T().Context()
	user := fmt.Sprintf("order-%d", os.Getpid())
	first := s.pendingPublisher("First", user)
	second := s.pendingPublisher("Second", user)

	items, _, err := ListPendingPublishers(ctx, VersionReader{UserID: user}, -5, 10)
	require.NoError(t, err)
	require.Equal(t, []string{first, second}, recordIDs(items, func(v *vo.PublisherVersionVO) string { return v.RecordID }))
}

func (s *PendingQueriesTestSuite) TestPendingVolumeListRedactsLifecycleForNonReviewersAndKeepsOwnStagedAssets() {
	t, ctx := s.T(), s.T().Context()
	cover := "staged-cover"
	id, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Staged"}, "alice", &cover, nil)
	require.NoError(t, err)
	s.cleanup(volumeMetaCollection, volumeVersionCollection, *id)
	_, err = database.Db.Collection(volumeVersionCollection).UpdateOne(ctx, bson.M{"record_id": *id},
		bson.M{"$set": bson.M{"reviewed_by": "rev", "review_note": "fix the title"}})
	require.NoError(t, err)

	items, _, err := ListPendingVolumes(ctx, VersionReader{UserID: "alice"}, 0, 0)
	require.NoError(t, err)
	var own *vo.VolumeVersionVO
	for _, v := range items {
		if v.RecordID == *id {
			own = v
		}
	}
	require.NotNil(t, own)
	require.Nil(t, own.ReviewedBy)
	require.NotNil(t, own.StagedCoverAssetId)

	items, _, err = ListPendingVolumes(ctx, VersionReader{UserID: "bob"}, 0, 0)
	require.NoError(t, err)
	for _, v := range items {
		require.NotEqual(t, *id, v.RecordID)
	}
}

func TestPageWindowClampsLimitAndStart(t *testing.T) {
	start, limit := pageWindow(-1, 0)
	require.Equal(t, int64(0), start)
	require.Equal(t, defaultPendingPageSize, limit)
	_, limit = pageWindow(0, 100000)
	require.Equal(t, maxPendingPageSize, limit)
}

func TestPendingQueriesTestSuite(t *testing.T) {
	suite.Run(t, new(PendingQueriesTestSuite))
}

func (s *PendingQueriesTestSuite) TestDecidedSubmissionsAreOwnOnlyAndKeepTheNote() {
	t, ctx := s.T(), s.T().Context()
	user := fmt.Sprintf("decided-%d", os.Getpid())
	rejected := s.pendingPublisher("Rejected", user)
	s.pendingPublisher("Still pending", user)
	note := "no"
	require.NoError(t, RejectPublisherVersion(ctx, rejected, 1, "rev", &note))

	items, total, err := ListOwnDecidedPublishers(ctx, user, 0, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, rejected, items[0].RecordID)
	require.Equal(t, &note, items[0].ReviewNote)
	require.Nil(t, items[0].ReviewedBy)

	others, _, err := ListOwnDecidedPublishers(ctx, user+"-other", 0, 0)
	require.NoError(t, err)
	require.Empty(t, others)
	_, _, err = ListOwnDecidedPublishers(ctx, "", 0, 0)
	require.ErrorIs(t, err, ErrSubmitterRequired)
}

func (s *PendingQueriesTestSuite) TestDecidedIncludesAcceptedButNotDirectWrites() {
	t, ctx := s.T(), s.T().Context()
	user := fmt.Sprintf("accepted-%d", os.Getpid())
	accepted := s.pendingPublisher("Accepted", user)
	_, _, err := AcceptPublisherVersion(ctx, accepted, 1, nil, "rev", nil)
	require.NoError(t, err)
	_, err = AddPublisher(ctx, &vo.PublisherVO{Name: "Direct", CreatedBy: user, UpdatedBy: user})
	require.NoError(t, err)

	items, total, err := ListOwnDecidedPublishers(ctx, user, 0, 0)

	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, accepted, items[0].RecordID)
}

func (s *PendingQueriesTestSuite) TestAPartialAcceptIsListedOnce() {
	t, ctx := s.T(), s.T().Context()
	user := fmt.Sprintf("partial-%d", os.Getpid())
	id, err := AddPublisher(ctx, &vo.PublisherVO{Name: "Base", CreatedBy: "rev", UpdatedBy: "rev"})
	require.NoError(t, err)
	_, err = UpdatePublisher(ctx, *id, &vo.PublisherVO{Name: "New", Notes: "n", UpdatedBy: user}, models.VersionStateSubmitted)
	require.NoError(t, err)
	_, _, err = AcceptPublisherVersion(ctx, *id, 2, []string{"name"}, "rev", nil)
	require.NoError(t, err)

	items, total, err := ListOwnDecidedPublishers(ctx, user, 0, 0)

	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, 2, items[0].Version)
}

// A combined review points a partial's resulting_version at a promoted or already current
// version, which is a real submission and stays listed.
func (s *PendingQueriesTestSuite) TestAPointedAtSubmissionStaysListed() {
	t, ctx := s.T(), s.T().Context()
	user := fmt.Sprintf("pointed-%d", os.Getpid())
	id := s.pendingPublisher("Promoted", user)
	_, _, err := AcceptPublisherVersion(ctx, id, 1, nil, "rev", nil)
	require.NoError(t, err)
	_, err = database.Db.Collection(publisherVersionCollection).InsertOne(ctx, bson.M{
		"_id": id + "-other", "record_id": id, "version": 2, "submitted_by": "someone-else",
		"state": string(models.VersionStatePartiallyAccepted), "resulting_version": 1, "reviewed_at": time.Now(),
	})
	require.NoError(t, err)

	items, total, err := ListOwnDecidedPublishers(ctx, user, 0, 0)

	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, 1, items[0].Version)
}

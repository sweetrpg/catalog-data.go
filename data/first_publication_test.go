package data

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	modelcorevo "github.com/sweetrpg/model-core.go/vo"
	"github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

// firstPublicationType wires one record type's pending create and accept into the shared tests.
type firstPublicationType struct {
	name              string
	metaCollection    string
	versionCollection string
	addPending        func(ctx context.Context, submitter string) (*string, error)
	addLive           func(ctx context.Context) (*string, error)
	accept            func(ctx context.Context, id string, selected []string, reviewer string) error
	get               func(ctx context.Context, id string) (bool, error)
	readVersion       func(ctx context.Context, id string, reader VersionReader) (bool, error)
}

func firstPublicationTypes() []firstPublicationType {
	return []firstPublicationType{
		{
			name: "publisher", metaCollection: publisherMetaCollection, versionCollection: publisherVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingPublisher(c, &vo.PublisherVO{Name: "Pending Press"}, by)
			},
			addLive: func(c context.Context) (*string, error) {
				return AddPublisher(c, &vo.PublisherVO{Name: "Live Press", CreatedBy: "alice"})
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptPublisherVersion(c, id, 1, sel, by, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetPublisher(c, id); return v != nil, err },
			readVersion: func(c context.Context, id string, r VersionReader) (bool, error) {
				v, err := GetPublisherVersion(c, id, 1, r)
				return v != nil, err
			},
		},
		{
			name: "studio", metaCollection: studioMetaCollection, versionCollection: studioVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingStudio(c, &vo.StudioVO{Name: "Pending Studio"}, by)
			},
			addLive: func(c context.Context) (*string, error) {
				return AddStudio(c, &vo.StudioVO{Name: "Live Studio", CreatedBy: "alice"})
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptStudioVersion(c, id, 1, sel, by, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetStudio(c, id); return v != nil, err },
			readVersion: func(c context.Context, id string, r VersionReader) (bool, error) {
				v, err := GetStudioVersion(c, id, 1, r)
				return v != nil, err
			},
		},
		{
			name: "person", metaCollection: personMetaCollection, versionCollection: personVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingPerson(c, &vo.PersonVO{Name: "Pending Person"}, by)
			},
			addLive: func(c context.Context) (*string, error) {
				return AddPerson(c, &vo.PersonVO{Name: "Live Person", CreatedBy: "alice"})
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptPersonVersion(c, id, 1, sel, by, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetPerson(c, id); return v != nil, err },
			readVersion: func(c context.Context, id string, r VersionReader) (bool, error) {
				v, err := GetPersonVersion(c, id, 1, r)
				return v != nil, err
			},
		},
		{
			name: "license", metaCollection: licenseMetaCollection, versionCollection: licenseVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingLicense(c, &vo.LicenseVO{Title: "Pending License"}, by)
			},
			addLive: func(c context.Context) (*string, error) {
				return AddLicense(c, &vo.LicenseVO{Title: "Live License", CreatedBy: "alice"})
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptLicenseVersion(c, id, 1, sel, by, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetLicense(c, id); return v != nil, err },
			readVersion: func(c context.Context, id string, r VersionReader) (bool, error) {
				v, err := GetLicenseVersion(c, id, 1, r)
				return v != nil, err
			},
		},
		{
			name: "volume", metaCollection: volumeMetaCollection, versionCollection: volumeVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingVolume(c, &vo.VolumeVO{Title: "Pending Volume"}, by, nil, nil)
			},
			addLive: func(c context.Context) (*string, error) {
				return AddVolume(c, &vo.VolumeVO{Title: "Live Volume", CreatedBy: "alice"})
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptVolumeVersion(c, id, 1, sel, by, nil, nil, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetVolume(c, id); return v != nil, err },
			readVersion: func(c context.Context, id string, r VersionReader) (bool, error) {
				v, err := GetVolumeVersion(c, id, 1, r)
				return v != nil, err
			},
		},
	}
}

type FirstPublicationTestSuite struct {
	suite.Suite
}

func (s *FirstPublicationTestSuite) SetupTest() {
	_ = os.Setenv(constants.DB_URI, os.Getenv("TEST_DB_URI"))
	logging.Init()
	database.SetupDatabase()
}

// track removes a record when the test ends.
func (s *FirstPublicationTestSuite) track(typ firstPublicationType, id string) {
	s.T().Cleanup(func() {
		_, _ = database.Db.Collection(typ.metaCollection).DeleteOne(context.Background(), bson.M{"_id": id})
		_, _ = database.Db.Collection(typ.versionCollection).DeleteMany(context.Background(), bson.M{"record_id": id})
	})
}

func (s *FirstPublicationTestSuite) pending(typ firstPublicationType) string {
	id, err := typ.addPending(s.T().Context(), "alice")
	require.NoError(s.T(), err)
	require.NotNil(s.T(), id)
	s.track(typ, *id)
	return *id
}

func (s *FirstPublicationTestSuite) currentVersion(typ firstPublicationType, id string) int32 {
	var meta struct {
		CurrentVersion int32 `bson:"current_version"`
	}
	err := database.Db.Collection(typ.metaCollection).FindOne(s.T().Context(), bson.M{"_id": id}).Decode(&meta)
	require.NoError(s.T(), err)
	return meta.CurrentVersion
}

// versionDoc returns version 1 as stored.
func (s *FirstPublicationTestSuite) versionDoc(typ firstPublicationType, id string) bson.M {
	var doc bson.M
	err := database.Db.Collection(typ.versionCollection).FindOne(s.T().Context(), bson.M{"record_id": id, "version": 1}).Decode(&doc)
	require.NoError(s.T(), err)
	return doc
}

func (s *FirstPublicationTestSuite) setVersionFields(typ firstPublicationType, id string, fields bson.M) {
	_, err := database.Db.Collection(typ.versionCollection).UpdateOne(s.T().Context(),
		bson.M{"record_id": id, "version": 1}, bson.M{"$set": fields})
	require.NoError(s.T(), err)
}

func (s *FirstPublicationTestSuite) TestPendingCreateStoresSubmittedVersionOneWithPointerZero() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			id := s.pending(typ)
			assert.Equal(s.T(), int32(0), s.currentVersion(typ, id))
			assert.Equal(s.T(), "submitted", s.versionDoc(typ, id)["state"])
			assert.Equal(s.T(), "alice", s.versionDoc(typ, id)["submitted_by"])
			found, err := typ.get(s.T().Context(), id)
			assert.NoError(s.T(), err)
			assert.False(s.T(), found, "never-published record reads as not found")
		})
	}
}

func (s *FirstPublicationTestSuite) TestPendingCreateWithoutSubmitterFailsClosed() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			id, err := typ.addPending(s.T().Context(), "")
			assert.ErrorIs(s.T(), err, ErrSubmitterRequired)
			assert.Nil(s.T(), id)
		})
	}
}

func (s *FirstPublicationTestSuite) TestOnlyTheSubmitterAndReviewersSeeThePendingVersion() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			id := s.pending(typ)
			for name, tc := range map[string]struct {
				reader VersionReader
				sees   bool
			}{
				"owner":     {VersionReader{UserID: "alice"}, true},
				"reviewer":  {VersionReader{UserID: "rita", Reviewer: true}, true},
				"other":     {VersionReader{UserID: "bob"}, false},
				"signedOut": {VersionReader{}, false},
			} {
				seen, err := typ.readVersion(ctx, id, tc.reader)
				assert.NoError(s.T(), err, name)
				assert.Equal(s.T(), tc.sees, seen, name)
			}
		})
	}
}

func (s *FirstPublicationTestSuite) TestAcceptPublishesTheWholeVersion() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			id := s.pending(typ)
			require.NoError(s.T(), typ.accept(ctx, id, nil, "reviewer"))
			assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
			doc := s.versionDoc(typ, id)
			assert.Equal(s.T(), "live", doc["state"])
			assert.Equal(s.T(), "reviewer", doc["reviewed_by"])
			assert.NotNil(s.T(), doc["reviewed_at"])
			found, err := typ.get(ctx, id)
			assert.NoError(s.T(), err)
			assert.True(s.T(), found)
		})
	}
}

func (s *FirstPublicationTestSuite) TestFieldByFieldAcceptIsRefused() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			id := s.pending(typ)
			err := typ.accept(s.T().Context(), id, []string{}, "reviewer")
			assert.ErrorIs(s.T(), err, ErrWholeVersionOnly)
			assert.Equal(s.T(), int32(0), s.currentVersion(typ, id))
			assert.Equal(s.T(), "submitted", s.versionDoc(typ, id)["state"])
		})
	}
}

func (s *FirstPublicationTestSuite) TestAcceptIsRefusedForAFirstVersionThatIsNotSubmitted() {
	for _, typ := range firstPublicationTypes() {
		for _, state := range []string{"rejected", "withdrawn", "returned"} {
			s.Run(typ.name+"/"+state, func() {
				id := s.pending(typ)
				s.setVersionFields(typ, id, bson.M{"state": state})
				assert.Error(s.T(), typ.accept(s.T().Context(), id, nil, "reviewer"))
				assert.Equal(s.T(), int32(0), s.currentVersion(typ, id))
				assert.Equal(s.T(), state, s.versionDoc(typ, id)["state"])
			})
		}
	}
}

// A record an editor created is live with no reviewer: accept has nothing to publish.
func (s *FirstPublicationTestSuite) TestAcceptIsRefusedForAnAlreadyPublishedBaseLessRecord() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			id, err := typ.addLive(s.T().Context())
			require.NoError(s.T(), err)
			s.track(typ, *id)
			assert.Error(s.T(), typ.accept(s.T().Context(), *id, nil, "reviewer"))
			assert.Equal(s.T(), int32(1), s.currentVersion(typ, *id))
			assert.Nil(s.T(), s.versionDoc(typ, *id)["reviewed_by"])
		})
	}
}

func (s *FirstPublicationTestSuite) TestRepeatedAcceptChangesNothing() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			id := s.pending(typ)
			require.NoError(s.T(), typ.accept(ctx, id, nil, "reviewer"))
			first := s.versionDoc(typ, id)

			require.NoError(s.T(), typ.accept(ctx, id, nil, "someone-else"))
			second := s.versionDoc(typ, id)
			assert.Equal(s.T(), "reviewer", second["reviewed_by"])
			assert.Equal(s.T(), first["reviewed_at"], second["reviewed_at"])
			assert.Equal(s.T(), first["review_note"], second["review_note"])
			assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
		})
	}
}

// A crash after the version went live but before the pointer moved leaves pointer 0, with the
// version's review fields already written; a second accept finishes the move.
func (s *FirstPublicationTestSuite) TestAcceptResumesAfterCrashBeforePointerMove() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			id := s.pending(typ)
			s.setVersionFields(typ, id, bson.M{
				"state": "live", "reviewed_by": "reviewer", "reviewed_at": time.Now(), "review_note": nil,
			})

			require.NoError(s.T(), typ.accept(ctx, id, nil, "reviewer"))
			assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
			found, err := typ.get(ctx, id)
			assert.NoError(s.T(), err)
			assert.True(s.T(), found)
		})
	}
}

// AddPendingVolume: live asset IDs are accept-set, so the submitter's are ignored; staged IDs
// ride on the version.
func (s *FirstPublicationTestSuite) TestPendingVolumeIgnoresSubmittedLiveAssetsAndKeepsStagedOnes() {
	ctx := s.T().Context()
	typ := firstPublicationTypes()[4]
	staged := "cover-staged/alice-1"
	id, err := AddPendingVolume(ctx, &vo.VolumeVO{
		Title: "V", CoverAssetId: "live-cover", SampleAssetIds: []string{"live-sample"},
	}, "alice", &staged, []string{"sample-staged/alice-1"})
	require.NoError(s.T(), err)
	s.track(typ, *id)

	doc := s.versionDoc(typ, *id)
	assert.Empty(s.T(), doc["cover_asset_id"])
	assert.Empty(s.T(), doc["sample_asset_ids"])
	assert.Equal(s.T(), staged, doc["staged_cover_asset_id"])
	assert.Nil(s.T(), doc["reviewed_by"])
}

func (s *FirstPublicationTestSuite) TestPendingVolumeRejectsRepeatedTags() {
	_, err := AddPendingVolume(s.T().Context(), &vo.VolumeVO{
		Title: "V", Tags: []modelcorevo.TagVO{{Name: "Fantasy"}, {Name: " fantasy "}},
	}, "alice", nil, nil)
	assert.ErrorIs(s.T(), err, ErrDuplicateItem)
}

// Accepting a pending volume promotes its staged files: live IDs replace the staged ones, which
// are cleared, and a system deleted since the submission is dropped.
func (s *FirstPublicationTestSuite) TestAcceptingAPendingVolumeSetsLiveAssetsClearsStagedAndDropsDeletedSystems() {
	ctx := s.T().Context()
	typ := firstPublicationTypes()[4]
	dead := newSystem()
	staged := "cover-staged/alice-1"
	id, err := AddPendingVolume(ctx, &vo.VolumeVO{
		Title: "V", Systems: []*vo.SystemVO{{ID: dead.ID}, {ID: "kept-system"}},
	}, "alice", &staged, []string{"sample-staged/alice-1"})
	require.NoError(s.T(), err)
	s.track(typ, *id)
	require.NoError(s.T(), RecordDeletedSystem(ctx, dead, "admin"))
	s.T().Cleanup(func() {
		_, _ = database.Db.Collection(deletedSystemCollection).DeleteOne(context.Background(), bson.M{"_id": dead.ID})
	})

	liveCover := "live-cover-id"
	_, _, err = AcceptVolumeVersion(ctx, *id, 1, nil, "reviewer", nil, &liveCover, []string{"live-sample-id"})
	require.NoError(s.T(), err)

	doc := s.versionDoc(typ, *id)
	assert.Equal(s.T(), "live-cover-id", doc["cover_asset_id"])
	assert.Nil(s.T(), doc["staged_cover_asset_id"])
	assert.Nil(s.T(), doc["staged_sample_asset_ids"])
	assert.NotContains(s.T(), doc["system_ids"], dead.ID)
	assert.Contains(s.T(), doc["system_ids"], "kept-system")
	assert.Equal(s.T(), int32(1), s.currentVersion(typ, *id))
}

func TestFirstPublicationTestSuite(t *testing.T) {
	suite.Run(t, new(FirstPublicationTestSuite))
}

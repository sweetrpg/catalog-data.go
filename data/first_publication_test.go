package data

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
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
	accept            func(ctx context.Context, id string, selected []string, reviewer string) error
	get               func(ctx context.Context, id string) (bool, error)
}

func firstPublicationTypes() []firstPublicationType {
	return []firstPublicationType{
		{
			name: "publisher", metaCollection: publisherMetaCollection, versionCollection: publisherVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingPublisher(c, &vo.PublisherVO{Name: "Pending Press"}, by)
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptPublisherVersion(c, id, 1, sel, by, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetPublisher(c, id); return v != nil, err },
		},
		{
			name: "studio", metaCollection: studioMetaCollection, versionCollection: studioVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingStudio(c, &vo.StudioVO{Name: "Pending Studio"}, by)
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptStudioVersion(c, id, 1, sel, by, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetStudio(c, id); return v != nil, err },
		},
		{
			name: "person", metaCollection: personMetaCollection, versionCollection: personVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingPerson(c, &vo.PersonVO{Name: "Pending Person"}, by)
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptPersonVersion(c, id, 1, sel, by, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetPerson(c, id); return v != nil, err },
		},
		{
			name: "license", metaCollection: licenseMetaCollection, versionCollection: licenseVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingLicense(c, &vo.LicenseVO{Title: "Pending License"}, by)
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptLicenseVersion(c, id, 1, sel, by, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetLicense(c, id); return v != nil, err },
		},
		{
			name: "volume", metaCollection: volumeMetaCollection, versionCollection: volumeVersionCollection,
			addPending: func(c context.Context, by string) (*string, error) {
				return AddPendingVolume(c, &vo.VolumeVO{Title: "Pending Volume"}, by)
			},
			accept: func(c context.Context, id string, sel []string, by string) error {
				_, _, err := AcceptVolumeVersion(c, id, 1, sel, by, nil, nil, nil)
				return err
			},
			get: func(c context.Context, id string) (bool, error) { v, err := GetVolume(c, id); return v != nil, err },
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

// pending creates a pending record and removes it when the test ends.
func (s *FirstPublicationTestSuite) pending(typ firstPublicationType) string {
	ctx := s.T().Context()
	id, err := typ.addPending(ctx, "alice")
	require.NoError(s.T(), err)
	require.NotNil(s.T(), id)
	s.T().Cleanup(func() {
		_, _ = database.Db.Collection(typ.metaCollection).DeleteOne(context.Background(), bson.M{"_id": *id})
		_, _ = database.Db.Collection(typ.versionCollection).DeleteMany(context.Background(), bson.M{"record_id": *id})
	})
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

func (s *FirstPublicationTestSuite) versionState(typ firstPublicationType, id string) string {
	var v struct {
		State      string  `bson:"state"`
		ReviewedBy *string `bson:"reviewed_by"`
	}
	err := database.Db.Collection(typ.versionCollection).FindOne(s.T().Context(), bson.M{"record_id": id, "version": 1}).Decode(&v)
	require.NoError(s.T(), err)
	return v.State
}

func (s *FirstPublicationTestSuite) TestPendingCreateStoresSubmittedVersionOneWithPointerZero() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			id := s.pending(typ)
			assert.Equal(s.T(), int32(0), s.currentVersion(typ, id))
			assert.Equal(s.T(), "submitted", s.versionState(typ, id))
			found, err := typ.get(s.T().Context(), id)
			assert.NoError(s.T(), err)
			assert.False(s.T(), found, "never-published record reads as not found")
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
			assert.Equal(s.T(), "live", s.versionState(typ, id))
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
			assert.Equal(s.T(), "submitted", s.versionState(typ, id))
		})
	}
}

func (s *FirstPublicationTestSuite) TestRepeatedAcceptSucceedsAndChangesNothing() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			id := s.pending(typ)
			require.NoError(s.T(), typ.accept(ctx, id, nil, "reviewer"))
			require.NoError(s.T(), typ.accept(ctx, id, nil, "reviewer"))
			assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
			assert.Equal(s.T(), "live", s.versionState(typ, id))
		})
	}
}

// A crash after the version went live but before the pointer moved leaves pointer 0; a second
// accept finishes the move.
func (s *FirstPublicationTestSuite) TestAcceptResumesAfterCrashBeforePointerMove() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			id := s.pending(typ)
			_, err := database.Db.Collection(typ.versionCollection).UpdateOne(ctx,
				bson.M{"record_id": id, "version": 1},
				bson.M{"$set": bson.M{"state": "live", "reviewed_by": "reviewer"}})
			require.NoError(s.T(), err)

			require.NoError(s.T(), typ.accept(ctx, id, nil, "reviewer"))
			assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
			found, err := typ.get(ctx, id)
			assert.NoError(s.T(), err)
			assert.True(s.T(), found)
		})
	}
}

func TestFirstPublicationTestSuite(t *testing.T) {
	suite.Run(t, new(FirstPublicationTestSuite))
}

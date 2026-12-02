package data

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	apiutil "github.com/sweetrpg/api-core.go/util"
	"github.com/sweetrpg/common.go/logging"
	"github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

// A record a submitter created has current_version 0 until a reviewer publishes it. Every read
// treats it as not found, for all five types.
type neverPublishedType struct {
	name              string
	metaCollection    string
	versionCollection string
	get               func(ctx context.Context, id string) (found bool, err error)
	setCurrent        func(ctx context.Context, id string) (found bool, err error)
	query             func(ctx context.Context) (ids []string, err error)
	count             func(ctx context.Context) (int64, error)
	stats             func(ctx context.Context) (int, error)
}

func neverPublishedTypes() []neverPublishedType {
	params := apiutil.QueryParams{}
	return []neverPublishedType{
		{
			name: "publisher", metaCollection: publisherMetaCollection, versionCollection: publisherVersionCollection,
			get: func(c context.Context, id string) (bool, error) { v, err := GetPublisher(c, id); return v != nil, err },
			setCurrent: func(c context.Context, id string) (bool, error) {
				v, err := SetCurrentPublisherVersion(c, id, 1, "admin")
				return v != nil, err
			},
			query: func(c context.Context) ([]string, error) {
				vs, err := QueryPublishers(c, params)
				ids := []string{}
				for _, v := range vs {
					ids = append(ids, v.ID)
				}
				return ids, err
			},
			count: func(c context.Context) (int64, error) { return CountPublishers(c, params) },
			stats: func(c context.Context) (int, error) { s, err := GetPublisherStats(c); return s.Count, err },
		},
		{
			name: "studio", metaCollection: studioMetaCollection, versionCollection: studioVersionCollection,
			get: func(c context.Context, id string) (bool, error) { v, err := GetStudio(c, id); return v != nil, err },
			setCurrent: func(c context.Context, id string) (bool, error) {
				v, err := SetCurrentStudioVersion(c, id, 1, "admin")
				return v != nil, err
			},
			query: func(c context.Context) ([]string, error) {
				vs, err := QueryStudios(c, params)
				ids := []string{}
				for _, v := range vs {
					ids = append(ids, v.ID)
				}
				return ids, err
			},
			count: func(c context.Context) (int64, error) { return CountStudios(c, params) },
			stats: func(c context.Context) (int, error) { s, err := GetStudioStats(c); return s.Count, err },
		},
		{
			name: "person", metaCollection: personMetaCollection, versionCollection: personVersionCollection,
			get: func(c context.Context, id string) (bool, error) { v, err := GetPerson(c, id); return v != nil, err },
			setCurrent: func(c context.Context, id string) (bool, error) {
				v, err := SetCurrentPersonVersion(c, id, 1, "admin")
				return v != nil, err
			},
			query: func(c context.Context) ([]string, error) {
				vs, err := QueryPersons(c, params)
				ids := []string{}
				for _, v := range vs {
					ids = append(ids, v.ID)
				}
				return ids, err
			},
			count: func(c context.Context) (int64, error) { return CountPersons(c, params) },
			stats: func(c context.Context) (int, error) { s, err := GetPersonStats(c); return s.Count, err },
		},
		{
			name: "license", metaCollection: licenseMetaCollection, versionCollection: licenseVersionCollection,
			get: func(c context.Context, id string) (bool, error) { v, err := GetLicense(c, id); return v != nil, err },
			setCurrent: func(c context.Context, id string) (bool, error) {
				v, err := SetCurrentLicenseVersion(c, id, 1, "admin")
				return v != nil, err
			},
			query: func(c context.Context) ([]string, error) {
				vs, err := QueryLicenses(c, params)
				ids := []string{}
				for _, v := range vs {
					ids = append(ids, v.ID)
				}
				return ids, err
			},
			count: func(c context.Context) (int64, error) { return CountLicenses(c, params) },
			stats: func(c context.Context) (int, error) { s, err := GetLicenseStats(c); return s.Count, err },
		},
		{
			name: "volume", metaCollection: volumeMetaCollection, versionCollection: volumeVersionCollection,
			get: func(c context.Context, id string) (bool, error) { v, err := GetVolume(c, id); return v != nil, err },
			setCurrent: func(c context.Context, id string) (bool, error) {
				v, err := SetCurrentVolumeVersion(c, id, 1, "admin")
				return v != nil, err
			},
			query: func(c context.Context) ([]string, error) {
				vs, err := QueryVolumes(c, params)
				ids := []string{}
				for _, v := range vs {
					ids = append(ids, v.ID)
				}
				return ids, err
			},
			count: func(c context.Context) (int64, error) { return CountVolumes(c, params) },
			stats: func(c context.Context) (int, error) { s, err := GetVolumeTypeStats(c); return s.Count, err },
		},
	}
}

type NeverPublishedTestSuite struct {
	suite.Suite
}

func (s *NeverPublishedTestSuite) SetupTest() {
	_ = os.Setenv(constants.DB_URI, os.Getenv("TEST_DB_URI"))
	logging.Init()
	database.SetupDatabase()
}

// seed stores a record with current_version 0 and one version in the given state.
func (s *NeverPublishedTestSuite) seed(typ neverPublishedType, id, state string) {
	ctx := s.T().Context()
	now := time.Now()
	_, err := database.Db.Collection(typ.metaCollection).InsertOne(ctx, bson.M{
		"_id": id, "current_version": 0, "created_at": now, "created_by": "alice", "updated_at": now, "updated_by": "alice",
	})
	require.NoError(s.T(), err)
	_, err = database.Db.Collection(typ.versionCollection).InsertOne(ctx, bson.M{
		"_id": id + "-v1", "record_id": id, "version": 1, "state": state, "submitted_by": "alice", "submitted_at": now,
		"title": "never published", "name": "never published",
	})
	require.NoError(s.T(), err)
	s.T().Cleanup(func() {
		_, _ = database.Db.Collection(typ.metaCollection).DeleteOne(context.Background(), bson.M{"_id": id})
		_, _ = database.Db.Collection(typ.versionCollection).DeleteMany(context.Background(), bson.M{"record_id": id})
	})
}

func (s *NeverPublishedTestSuite) TestSubmittedOnlyRecordIsNotFoundOrListedOrCounted() {
	for _, typ := range neverPublishedTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			before, err := typ.count(ctx)
			require.NoError(s.T(), err)
			statsBefore, err := typ.stats(ctx)
			require.NoError(s.T(), err)

			id := "never-" + typ.name + "-submitted"
			s.seed(typ, id, "submitted")

			found, err := typ.get(ctx, id)
			assert.NoError(s.T(), err)
			assert.False(s.T(), found, "get")
			ids, err := typ.query(ctx)
			assert.NoError(s.T(), err)
			assert.NotContains(s.T(), ids, id, "query")
			after, err := typ.count(ctx)
			assert.NoError(s.T(), err)
			assert.Equal(s.T(), before, after, "count")
			statsAfter, err := typ.stats(ctx)
			assert.NoError(s.T(), err)
			assert.Equal(s.T(), statsBefore, statsAfter, "stats")
		})
	}
}

// A live version under a pointer of 0 would otherwise be served: the pointer decides.
func (s *NeverPublishedTestSuite) TestPointerZeroOverridesAnyVersionState() {
	for _, typ := range neverPublishedTypes() {
		s.Run(typ.name, func() {
			ctx := s.T().Context()
			id := "never-" + typ.name + "-live"
			s.seed(typ, id, "live")

			found, err := typ.get(ctx, id)
			assert.NoError(s.T(), err)
			assert.False(s.T(), found, "get")
			found, err = typ.setCurrent(ctx, id)
			assert.NoError(s.T(), err)
			assert.False(s.T(), found, "set current")
		})
	}
}

func TestNeverPublishedTestSuite(t *testing.T) {
	suite.Run(t, new(NeverPublishedTestSuite))
}

package data

import (
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

func (s *FirstPublicationTestSuite) openCount(typ firstPublicationType, user string) int64 {
	n, err := CountOpenSubmissions(s.T().Context(), typ.name, user)
	require.NoError(s.T(), err)
	return n
}

func (s *FirstPublicationTestSuite) TestEveryPendingCreateGetsItsOwnSubmissionID() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			a, b := s.pending(typ), s.pending(typ)
			idA, _ := s.versionDoc(typ, a)["submission_id"].(string)
			idB, _ := s.versionDoc(typ, b)["submission_id"].(string)
			assert.NotEmpty(s.T(), idA)
			assert.NotEqual(s.T(), idA, idB)
		})
	}
}

func (s *FirstPublicationTestSuite) TestOpenSubmissionsCountSubmittedAndReturnedOnly() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			id := s.pending(typ)
			assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"))
			for state, want := range map[string]int64{"returned": 1, "rejected": 0, "withdrawn": 0, "live": 0, "partially_accepted": 0, "submitted": 1} {
				s.setVersionFields(typ, id, bson.M{"state": state})
				assert.Equal(s.T(), want, s.openCount(typ, "alice"), state)
			}
		})
	}
}

func (s *FirstPublicationTestSuite) TestOpenSubmissionsAreCountedPerUser() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			s.pending(typ)
			assert.Equal(s.T(), int64(0), s.openCount(typ, "bob"))
		})
	}
}

func (s *FirstPublicationTestSuite) TestAResubmissionPairCountsOnce() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			id := s.pending(typ)
			s.setVersionFields(typ, id, bson.M{"state": "returned"})
			doc := s.versionDoc(typ, id)
			doc["_id"], doc["version"], doc["state"] = id+"-v2", int32(2), "submitted"
			_, err := database.Db.Collection(typ.versionCollection).InsertOne(s.T().Context(), doc)
			require.NoError(s.T(), err)

			assert.Equal(s.T(), int64(1), s.openCount(typ, "alice"), "returned v1 and submitted v2 share one submission ID")
		})
	}
}

func (s *FirstPublicationTestSuite) TestAVersionWithoutASubmissionIDCountsUnderItsOwnID() {
	for _, typ := range firstPublicationTypes() {
		s.Run(typ.name, func() {
			a, b := s.pending(typ), s.pending(typ)
			for _, id := range []string{a, b} {
				_, err := database.Db.Collection(typ.versionCollection).UpdateOne(s.T().Context(),
					bson.D{{Key: "record_id", Value: id}}, bson.D{{Key: "$unset", Value: bson.D{{Key: "submission_id", Value: ""}}}})
				require.NoError(s.T(), err)
			}
			assert.Equal(s.T(), int64(2), s.openCount(typ, "alice"))
		})
	}
}

func (s *FirstPublicationTestSuite) TestUnknownTypeIsRefused() {
	_, err := CountOpenSubmissions(s.T().Context(), "system", "alice")
	assert.Error(s.T(), err)
}

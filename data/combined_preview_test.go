package data

import (
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

func (s *FirstPublicationTestSuite) TestPreviewReportsTheResultAndOutcomesAndWritesNothing() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		p, err := PreviewCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 1, p.Current)
		assert.True(s.T(), p.ChangesCurrent)
		assert.Zero(s.T(), p.Promoted, "two edits need a derived version")
		var notes any
		for _, r := range p.Result {
			if r.Field == "notes" {
				notes = r.Content
			}
		}
		assert.Equal(s.T(), "b", notes)
		require.Len(s.T(), p.Submissions, 2)
		assert.Equal(s.T(), int64(0), s.planCount(id), "no plan stored")
		assert.Equal(s.T(), int32(1), s.currentVersion(typ, id), "pointer unmoved")
		n, err := database.Db.Collection(typ.versionCollection).CountDocuments(s.T().Context(), bson.M{"record_id": id})
		require.NoError(s.T(), err)
		assert.EqualValues(s.T(), 3, n, "no derived version held")
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"], "submissions unclaimed")
	})
}

func (s *FirstPublicationTestSuite) TestPreviewOfALoneCleanEditNamesThePromotedVersion() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		p, err := PreviewCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2))
		require.NoError(s.T(), err)
		assert.Equal(s.T(), 2, p.Promoted)
	})
}

func (s *FirstPublicationTestSuite) TestPreviewRefusesAStaleRequestAndAMissingChoice() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.twoEdits(typ, id)
		_, err := PreviewCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2))
		assert.ErrorIs(s.T(), err, ErrStaleReview)
		req := s.reviewRequest(1, 2, 3)
		req.Picks = nil
		_, err = PreviewCombinedReview(s.T().Context(), typ.name, id, req)
		assert.ErrorIs(s.T(), err, ErrChoiceRequired)
	})
}

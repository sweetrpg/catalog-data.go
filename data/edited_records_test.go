package data

import (
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func editedRecord(s *FirstPublicationTestSuite, typ firstPublicationType, id string) (EditedRecord, int64, bool) {
	items, total, err := ListEditedRecords(s.T().Context(), typ.name, 0, 200)
	require.NoError(s.T(), err)
	for _, it := range items {
		if it.RecordID == id {
			return it, total, true
		}
	}
	return EditedRecord{}, total, false
}

func (s *FirstPublicationTestSuite) TestEditedRecordsListsAPublishedRecordOnceWithItsSubmittedEdits() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		_, _, found := editedRecord(s, typ, id)
		assert.False(s.T(), found, "no edits yet")

		first := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
		s.addEdit(typ, id, 2, 1, "bob", "b", first)
		s.addEdit(typ, id, 3, 1, "cora", "c", first.Add(time.Minute))
		it, total, found := editedRecord(s, typ, id)
		require.True(s.T(), found)
		assert.GreaterOrEqual(s.T(), total, int64(1))
		assert.Equal(s.T(), 2, it.Submissions)
		assert.Equal(s.T(), 1, it.Current)
		assert.NotEmpty(s.T(), it.Name)
		assert.WithinDuration(s.T(), first, it.OldestSubmittedAt, time.Second)
		assert.False(s.T(), it.Unfinished)

		_, err := PlanCombinedReview(s.T().Context(), typ.name, id, s.reviewRequest(1, 2, 3))
		require.NoError(s.T(), err)
		it, _, found = editedRecord(s, typ, id)
		require.True(s.T(), found)
		assert.True(s.T(), it.Unfinished)
		require.NoError(s.T(), CancelCombinedReview(s.T().Context(), typ.name, id))
	})
}

func (s *FirstPublicationTestSuite) TestEditedRecordsPaginatesAndRefusesAnUnknownType() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		all, total, err := ListEditedRecords(s.T().Context(), typ.name, 0, 200)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), total, int64(len(all)))
		page, pageTotal, err := ListEditedRecords(s.T().Context(), typ.name, 0, 1)
		require.NoError(s.T(), err)
		assert.Len(s.T(), page, 1)
		assert.Equal(s.T(), total, pageTotal, "the total ignores the page")
		_, _, err = ListEditedRecords(s.T().Context(), "bogus", 0, 1)
		assert.Error(s.T(), err)
	})
}

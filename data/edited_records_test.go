package data

import (
	"fmt"
	"time"

	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"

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
		assert.ErrorIs(s.T(), err, ErrUnknownEntityType)
	})
}

func (s *FirstPublicationTestSuite) TestEditedRecordsPastTheEndReturnsAnEmptyPageWithTheTotal() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		_, total, err := ListEditedRecords(s.T().Context(), typ.name, 0, 200)
		require.NoError(s.T(), err)
		items, pastTotal, err := ListEditedRecords(s.T().Context(), typ.name, total+5, 10)
		require.NoError(s.T(), err)
		assert.Empty(s.T(), items)
		assert.Equal(s.T(), total, pastTotal)
		items, _, err = ListEditedRecords(s.T().Context(), typ.name, 0, 100000)
		require.NoError(s.T(), err)
		assert.LessOrEqual(s.T(), len(items), maxPendingPageSize, "the limit is clamped")
	})
}

func (s *FirstPublicationTestSuite) TestEditedRecordsOrdersByOldestWaitingThenRecordID() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		other := s.liveRecord(typ)
		at := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
		s.addEdit(typ, id, 2, 1, "bob", "b", at)
		s.addEdit(typ, other, 2, 1, "bob", "b", at)
		items, _, err := ListEditedRecords(s.T().Context(), typ.name, 0, 200)
		require.NoError(s.T(), err)
		pos := map[string]int{}
		for i, it := range items {
			pos[it.RecordID] = i
		}
		first, second := id, other
		if second < first {
			first, second = second, first
		}
		assert.Less(s.T(), pos[first], pos[second], "equal times order by record ID")

		s.addEdit(typ, first, 3, 1, "cora", "c", at.Add(-time.Hour))
		items, _, err = ListEditedRecords(s.T().Context(), typ.name, 0, 200)
		require.NoError(s.T(), err)
		for i, it := range items {
			pos[it.RecordID] = i
		}
		assert.Less(s.T(), pos[first], pos[second])
	})
}

func (s *FirstPublicationTestSuite) TestEditedRecordsLeavesOutSoftDeletedRecords() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		_, err := database.Db.Collection(typ.metaCollection).UpdateOne(s.T().Context(), bson.M{"_id": id}, bson.M{"$set": bson.M{"deleted_at": time.Now()}})
		require.NoError(s.T(), err)
		_, _, found := editedRecord(s, typ, id)
		assert.False(s.T(), found)
	})
}

func (s *FirstPublicationTestSuite) TestEditedRecordsListsAnEditBasedOnAnArchivedVersionAgainstTheCurrentOne() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		live := s.versionDocAt(typ, id, 1)
		live["_id"], live["version"] = fmt.Sprintf("%s-v2", id), int32(2)
		coll := database.Db.Collection(typ.versionCollection)
		_, err := coll.InsertOne(ctx, live)
		require.NoError(s.T(), err)
		_, err = coll.UpdateOne(ctx, bson.M{"record_id": id, "version": 1}, bson.M{"$set": bson.M{"state": "archived"}})
		require.NoError(s.T(), err)
		_, err = database.Db.Collection(typ.metaCollection).UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"current_version": 2}})
		require.NoError(s.T(), err)
		s.addEdit(typ, id, 3, 1, "bob", "b", time.Now())

		it, _, found := editedRecord(s, typ, id)
		require.True(s.T(), found)
		assert.Equal(s.T(), 2, it.Current)
		assert.Equal(s.T(), 1, it.Submissions)
	})
}

func editedCount(c *EditedCounts, typeName string) int64 {
	return map[string]int64{"volume": c.Volume, "publisher": c.Publisher, "studio": c.Studio, "person": c.Person, "license": c.License}[typeName]
}

func (s *FirstPublicationTestSuite) TestEditedCountsMatchTheListTotalsAndIgnoreNewAndDeletedRecords() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		before, err := CountEditedRecords(ctx)
		require.NoError(s.T(), err)

		s.addEdit(typ, id, 2, 1, "bob", "b", time.Now())
		s.addEdit(typ, id, 3, 1, "cora", "c", time.Now())
		after, err := CountEditedRecords(ctx)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), editedCount(before, typ.name)+1, editedCount(after, typ.name), "one record, however many edits")

		_, total, err := ListEditedRecords(ctx, typ.name, 0, 1)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), total, editedCount(after, typ.name), "the count is the list's total")

		s.pending(typ)
		withNew, err := CountEditedRecords(ctx)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), editedCount(after, typ.name), editedCount(withNew, typ.name), "a new record is not an edit")

		_, err = database.Db.Collection(typ.metaCollection).UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"deleted_at": time.Now()}})
		require.NoError(s.T(), err)
		deleted, err := CountEditedRecords(ctx)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), editedCount(before, typ.name), editedCount(deleted, typ.name), "a deleted record is not counted")
	})
}

package data

import (
	"context"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

func acceptAt(c context.Context, typ, id string, version int, sel []string) error {
	var err error
	switch typ {
	case "publisher":
		_, _, err = AcceptPublisherVersion(c, id, version, sel, "rita", nil)
	case "studio":
		_, _, err = AcceptStudioVersion(c, id, version, sel, "rita", nil)
	case "person":
		_, _, err = AcceptPersonVersion(c, id, version, sel, "rita", nil)
	case "license":
		_, _, err = AcceptLicenseVersion(c, id, version, sel, "rita", nil)
	default:
		_, _, err = AcceptVolumeVersion(c, id, version, sel, "rita", nil, nil, nil)
	}
	return err
}

// requireUntouched checks that a refused accept left version 2 pending and published nothing.
func (s *FirstPublicationTestSuite) requireUntouched(typ firstPublicationType, id string) {
	doc := s.versionDocAt(typ, id, 2)
	assert.Equal(s.T(), "submitted", doc["state"])
	assert.Nil(s.T(), doc["claim"])
	assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
	assert.Equal(s.T(), int64(2), s.docCount(typ, id))
}

func (s *FirstPublicationTestSuite) TestAnAcceptThatWouldApplyNothingIsRefused() {
	s.eachTypeLive(func(typ firstPublicationType, id string) {
		ctx := s.T().Context()
		notes, _ := s.versionDocAt(typ, id, 1)["notes"].(string)
		s.addEdit(typ, id, 2, 1, "bob", notes, time.Now())
		assert.ErrorIs(s.T(), acceptAt(ctx, typ.name, id, 2, nil), ErrNoChangesAccepted, "no change at all")
		s.requireUntouched(typ, id)

		_, err := database.Db.Collection(typ.versionCollection).UpdateOne(ctx,
			bson.M{"record_id": id, "version": 2}, bson.M{"$set": bson.M{"notes": "changed"}})
		require.NoError(s.T(), err)
		assert.ErrorIs(s.T(), acceptAt(ctx, typ.name, id, 2, []string{}), ErrNoChangesAccepted, "nothing selected")
		s.requireUntouched(typ, id)

		_, err = database.Db.Collection(typ.versionCollection).UpdateOne(ctx,
			bson.M{"record_id": id, "version": 1}, bson.M{"$set": bson.M{"notes": "changed live"}})
		require.NoError(s.T(), err)
		// The base is the current version here, so move the edit onto an older one to conflict.
		old := s.versionDocAt(typ, id, 1)
		old["_id"], old["version"], old["state"], old["notes"] = id+"-v0", int32(0), "archived", notes
		_, err = database.Db.Collection(typ.versionCollection).InsertOne(ctx, old)
		require.NoError(s.T(), err)
		_, err = database.Db.Collection(typ.versionCollection).UpdateOne(ctx,
			bson.M{"record_id": id, "version": 2}, bson.M{"$set": bson.M{"base_version": 0}})
		require.NoError(s.T(), err)
		assert.ErrorIs(s.T(), acceptAt(ctx, typ.name, id, 2, []string{"notes"}), ErrNoChangesAccepted, "every selected field conflicts")
		assert.Equal(s.T(), "submitted", s.versionDocAt(typ, id, 2)["state"])
		assert.Equal(s.T(), int32(1), s.currentVersion(typ, id))
	})
}

func (s *FirstPublicationTestSuite) TestStagedImagesApplyOnlyWhenSelectedAndNotConflicted() {
	ctx := s.T().Context()
	typ := firstPublicationTypes()[4]
	id := s.liveRecord(typ)
	s.addEdit(typ, id, 2, 1, "bob", "new notes", time.Now())
	_, err := database.Db.Collection(typ.versionCollection).UpdateOne(ctx, bson.M{"record_id": id, "version": 2},
		bson.M{"$set": bson.M{"staged_cover_asset_id": "cover-staged/bob-1"}})
	require.NoError(s.T(), err)

	for _, tc := range []struct {
		selected []string
		want     bool
	}{{nil, true}, {[]string{"cover_asset_id"}, true}, {[]string{"notes"}, false}} {
		cover, samples, err := StagedImagesToApply(ctx, id, 2, tc.selected)
		require.NoError(s.T(), err)
		assert.Equal(s.T(), tc.want, cover, tc.selected)
		assert.False(s.T(), samples)
	}

	live := id
	_, _, err = AcceptVolumeVersion(ctx, id, 2, []string{"notes"}, "rita", nil, &live, nil)
	require.NoError(s.T(), err)
	assert.Equal(s.T(), s.versionDocAt(typ, id, 1)["cover_asset_id"], s.versionDocAt(typ, id, 3)["cover_asset_id"],
		"an unselected cover is left alone")
}

func (s *FirstPublicationTestSuite) TestAConflictedStagedImageIsReported() {
	ctx := s.T().Context()
	typ := firstPublicationTypes()[4]
	id := s.liveRecord(typ)
	s.addEdit(typ, id, 2, 1, "bob", "new notes", time.Now())
	// Version 0 is the edit's base, with a cover the current version no longer has.
	base := s.versionDocAt(typ, id, 1)
	base["_id"], base["version"], base["state"], base["cover_asset_id"] = id+"-v0", int32(0), "archived", "old-cover"
	_, err := database.Db.Collection(typ.versionCollection).InsertOne(ctx, base)
	require.NoError(s.T(), err)
	_, err = database.Db.Collection(typ.versionCollection).UpdateOne(ctx, bson.M{"record_id": id, "version": 2},
		bson.M{"$set": bson.M{"base_version": 0, "cover_asset_id": "old-cover", "staged_cover_asset_id": "cover-staged/bob-1"}})
	require.NoError(s.T(), err)

	cover, _, err := StagedImagesToApply(ctx, id, 2, nil)
	require.NoError(s.T(), err)
	assert.False(s.T(), cover)

	_, conflicts, err := AcceptVolumeVersion(ctx, id, 2, []string{"cover_asset_id"}, "rita", nil, nil, nil)
	assert.ErrorIs(s.T(), err, ErrNoChangesAccepted)
	assert.Equal(s.T(), []string{"cover_asset_id"}, conflicts)

	_, conflicts, err = AcceptVolumeVersion(ctx, id, 2, []string{"cover_asset_id", "notes"}, "rita", nil, nil, nil)
	require.NoError(s.T(), err)
	assert.Equal(s.T(), []string{"cover_asset_id"}, conflicts)
}

func (s *FirstPublicationTestSuite) TestAnImageOnlyAcceptApplies() {
	ctx := s.T().Context()
	typ := firstPublicationTypes()[4]
	id := s.liveRecord(typ)
	notes, _ := s.versionDocAt(typ, id, 1)["notes"].(string)
	s.addEdit(typ, id, 2, 1, "bob", notes, time.Now())
	_, err := database.Db.Collection(typ.versionCollection).UpdateOne(ctx, bson.M{"record_id": id, "version": 2},
		bson.M{"$set": bson.M{"staged_cover_asset_id": "cover-staged/bob-1"}})
	require.NoError(s.T(), err)

	live := id
	_, conflicts, err := AcceptVolumeVersion(ctx, id, 2, nil, "rita", nil, &live, nil)
	require.NoError(s.T(), err)
	assert.Empty(s.T(), conflicts)
	assert.Equal(s.T(), int32(2), s.currentVersion(typ, id))
}

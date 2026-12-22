package data

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

func TestSubmitterNameForOnlyNamesTheCaller(t *testing.T) {
	ctx := WithSubmitter(context.Background(), "u-1", "Ada")

	assert.Equal(t, "Ada", submitterNameFor(ctx, "u-1"))
	assert.Equal(t, "", submitterNameFor(ctx, "u-2"), "a version stamped for someone else gets no name")
	assert.Equal(t, "", submitterNameFor(ctx, ""))
	assert.Equal(t, "", submitterNameFor(context.Background(), "u-1"), "no submitter in the context")
}

func cleanupPublisher(t *testing.T, id string) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = database.Db.Collection(publisherMetaCollection).DeleteOne(context.Background(), bson.M{"_id": id})
		_, _ = database.Db.Collection(publisherVersionCollection).DeleteMany(context.Background(), bson.M{"record_id": id})
	})
}

func TestSubmittedByNameIsSnapshottedAndRedactedByReader(t *testing.T) {
	setupCountsDB(t)
	owner, other := "auth0|name-owner", "auth0|name-other"
	ctx := WithSubmitter(t.Context(), owner, "Ada Lovelace")
	id, err := AddPendingPublisher(ctx, &vo.PublisherVO{Name: "Named Press"}, owner)
	assert.NoError(t, err)
	cleanupPublisher(t, *id)

	read := func(reader VersionReader) string {
		versions, err := ListPublisherVersions(t.Context(), *id, reader)
		assert.NoError(t, err)
		if assert.Len(t, versions, 1) {
			return versions[0].SubmittedByName
		}
		return "?"
	}

	assert.Equal(t, "Ada Lovelace", read(VersionReader{UserID: "auth0|reviewer", Reviewer: true}), "reviewers see it")
	assert.Equal(t, "Ada Lovelace", read(VersionReader{UserID: owner}), "the submitter sees their own")
	assert.Equal(t, "", read(VersionReader{UserID: other}), "another non-reviewer never sees it")
}

func TestSubmittedByNameIsAbsentWithoutASubmitterInTheContext(t *testing.T) {
	setupCountsDB(t)
	id, err := AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Unnamed Press"}, "auth0|name-none")
	assert.NoError(t, err)
	cleanupPublisher(t, *id)

	versions, err := ListPublisherVersions(t.Context(), *id, VersionReader{UserID: "auth0|reviewer", Reviewer: true})

	assert.NoError(t, err)
	if assert.Len(t, versions, 1) {
		assert.Equal(t, "", versions[0].SubmittedByName)
	}
}

func TestSubmittedByNameOnAPendingVolumeIsStampedAndRedacted(t *testing.T) {
	setupCountsDB(t)
	owner := "auth0|name-volume-owner"
	ctx := WithSubmitter(t.Context(), owner, "Grace Hopper")
	id, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "Named Volume"}, owner, nil, nil)
	assert.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.Db.Collection(volumeMetaCollection).DeleteOne(context.Background(), bson.M{"_id": *id})
		_, _ = database.Db.Collection(volumeVersionCollection).DeleteMany(context.Background(), bson.M{"record_id": *id})
	})

	read := func(reader VersionReader) string {
		versions, err := ListVolumeVersions(t.Context(), *id, reader)
		assert.NoError(t, err)
		if assert.Len(t, versions, 1) {
			return versions[0].SubmittedByName
		}
		return "?"
	}

	assert.Equal(t, "Grace Hopper", read(VersionReader{UserID: "auth0|reviewer", Reviewer: true}))
	assert.Equal(t, "Grace Hopper", read(VersionReader{UserID: owner}))
	assert.Equal(t, "", read(VersionReader{UserID: "auth0|name-volume-other"}))
}

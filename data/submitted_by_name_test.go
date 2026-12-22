package data

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/sweetrpg/catalog-objects.go/models"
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

	read := func(reader VersionReader) []*vo.PublisherVersionVO {
		versions, err := ListPublisherVersions(t.Context(), *id, reader)
		assert.NoError(t, err)
		return versions
	}

	if versions := read(VersionReader{UserID: "auth0|reviewer", Reviewer: true}); assert.Len(t, versions, 1) {
		assert.Equal(t, "Ada Lovelace", versions[0].SubmittedByName, "reviewers see it")
	}
	if versions := read(VersionReader{UserID: owner}); assert.Len(t, versions, 1) {
		assert.Equal(t, "Ada Lovelace", versions[0].SubmittedByName, "the submitter sees their own")
	}
	assert.Empty(t, read(VersionReader{UserID: other}), "another non-reviewer is not shown an unpublished version at all")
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

	read := func(reader VersionReader) []*vo.VolumeVersionVO {
		versions, err := ListVolumeVersions(t.Context(), *id, reader)
		assert.NoError(t, err)
		return versions
	}

	if versions := read(VersionReader{UserID: "auth0|reviewer", Reviewer: true}); assert.Len(t, versions, 1) {
		assert.Equal(t, "Grace Hopper", versions[0].SubmittedByName)
	}
	if versions := read(VersionReader{UserID: owner}); assert.Len(t, versions, 1) {
		assert.Equal(t, "Grace Hopper", versions[0].SubmittedByName)
	}
	assert.Empty(t, read(VersionReader{UserID: "auth0|name-volume-other"}))
}

func TestRedactionDropsTheNameForAnyoneButReviewersAndTheOwner(t *testing.T) {
	lifecycle := func() *vo.VersionLifecycleVO {
		return &vo.VersionLifecycleVO{SubmittedBy: "u-1", SubmittedByName: "Ada", ReviewNote: ptr("note")}
	}
	volume := func() *vo.VolumeVersionVO {
		return &vo.VolumeVersionVO{SubmittedBy: "u-1", SubmittedByName: "Ada"}
	}
	readers := []struct {
		name     string
		reader   VersionReader
		wantName string
	}{
		{"reviewer", VersionReader{UserID: "u-9", Reviewer: true}, "Ada"},
		{"owner", VersionReader{UserID: "u-1"}, "Ada"},
		{"another submitter", VersionReader{UserID: "u-2"}, ""},
		{"signed out", VersionReader{}, ""},
	}
	for _, tc := range readers {
		t.Run(tc.name, func(t *testing.T) {
			l, v := lifecycle(), volume()
			tc.reader.redactLifecycle(l)
			tc.reader.redactVolume(v)
			assert.Equal(t, tc.wantName, l.SubmittedByName, "lifecycle")
			assert.Equal(t, tc.wantName, v.SubmittedByName, "volume")
		})
	}
}

func ptr[T any](v T) *T { return &v }

func TestAsDerivedVersionDoesNotCarryThePreviousSubmittersName(t *testing.T) {
	v := &models.VolumeVersion{SubmittedBy: "u-1", SubmittedByName: "Ada"}

	asDerivedVersion(v, 3, 2, "u-system-actor")

	assert.Equal(t, "u-system-actor", v.SubmittedBy)
	assert.Equal(t, "", v.SubmittedByName)
}

func TestDerivedCombinedDocumentDropsTheSubmitterAndTheirName(t *testing.T) {
	raw := bson.M{"submitted_by": "u-1", "submitted_by_name": "Ada", "submission_id": "s-1"}

	resetToDerived(raw, &combinedPlanDoc{ID: "p-1", From: 1, To: 2}, time.Now())

	assert.Equal(t, "", raw["submitted_by"])
	_, present := raw["submitted_by_name"]
	assert.False(t, present)
}

func TestAResubmitCannotSetTheSubmittersName(t *testing.T) {
	for _, entity := range []string{"volume", "publisher", "studio", "person", "license"} {
		assert.False(t, resubmittableFields(entity)["submitted_by_name"], entity)
		assert.Error(t, checkResubmitChanges(entity, bson.M{"submitted_by_name": "Mallory"}), entity)
	}
}

func TestAcceptedEditKeepsTheOriginalSubmittersName(t *testing.T) {
	setupCountsDB(t)
	id, err := AddPublisher(t.Context(), &vo.PublisherVO{Name: "Accept Copy Press"})
	assert.NoError(t, err)
	cleanupPublisher(t, *id)
	ctx := WithSubmitter(t.Context(), "u-edit", "Ada Lovelace")
	submitted, err := UpdatePublisher(ctx, *id, &vo.PublisherVO{Name: "Accept Copy Press II", UpdatedBy: "u-edit"}, models.VersionStateSubmitted)
	if !assert.NoError(t, err) || !assert.NotNil(t, submitted) {
		return
	}

	_, _, err = AcceptPublisherVersion(t.Context(), *id, submitted.Version, nil, "u-reviewer", nil)
	assert.NoError(t, err)

	versions, err := ListPublisherVersions(t.Context(), *id, VersionReader{UserID: "u-reviewer", Reviewer: true})
	assert.NoError(t, err)
	for _, v := range versions {
		if v.BaseVersion != nil && v.State == vo.VersionStateLive {
			assert.Equal(t, "Ada Lovelace", v.SubmittedByName, "the derived live version keeps the submitter's name")
			return
		}
	}
	t.Fatal("no derived live version after the accept")
}

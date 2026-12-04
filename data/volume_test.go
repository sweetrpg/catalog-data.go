package data

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
	apiutil "github.com/sweetrpg/api-core.go/util"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	modelcore "github.com/sweetrpg/model-core.go/vo"
	"github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

type VolumeDataTestSuite struct {
	suite.Suite
	seedVolumeID string
}

func (suite *VolumeDataTestSuite) SetupTest() {
	_ = os.Setenv(constants.DB_URI, os.Getenv("TEST_DB_URI"))
	logging.Init()
	database.SetupDatabase()
	assert.NoError(suite.T(), EnsureVolumeVersioningIndexes(suite.T().Context()))

	id, err := AddVolume(suite.T().Context(), &vo.VolumeVO{
		Title:       "Test Volume",
		Description: "This is a test volume.",
	})
	assert.NoError(suite.T(), err)
	assert.NotEmpty(suite.T(), id)
	suite.seedVolumeID = *id
}

func (suite *VolumeDataTestSuite) TestAddVolume() {
	id, err := AddVolume(suite.T().Context(), &vo.VolumeVO{
		Title:       "Another Test Volume",
		Description: "This is another test volume.",
	})
	assert.NoError(suite.T(), err)
	assert.NotEmpty(suite.T(), id)
	assert.NotEqual(suite.T(), suite.seedVolumeID, *id)
}

func (suite *VolumeDataTestSuite) TestGetVolume() {
	volume, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.NotEmpty(suite.T(), volume)
	assert.Equal(suite.T(), "Test Volume", volume.Title)
}

func (suite *VolumeDataTestSuite) TestGetVolumeNotFound() {
	volume, err := GetVolume(suite.T().Context(), "000000000000000000000000")
	assert.NoError(suite.T(), err)
	assert.Nil(suite.T(), volume)
}

func (suite *VolumeDataTestSuite) TestQueryVolumes() {
	params := apiutil.QueryParams{
		Start: 0,
		Limit: 10,
	}
	volumes, err := QueryVolumes(suite.T().Context(), params)
	assert.Nil(suite.T(), err)
	assert.NotEmpty(suite.T(), volumes)
}

func (suite *VolumeDataTestSuite) TestQueryVolumesSorted() {
	params := apiutil.QueryParams{
		Start: 0,
		Limit: 10,
		Sort: []apiutil.Sort{
			{Field: "title", Order: 1},
		},
	}
	volumes, err := QueryVolumes(suite.T().Context(), params)
	assert.Nil(suite.T(), err)
	assert.NotEmpty(suite.T(), volumes)
}

func (suite *VolumeDataTestSuite) TestQueryVolumesFiltered() {
	params := apiutil.QueryParams{
		Start:  0,
		Limit:  10,
		Filter: make([]apiutil.Filter, 0),
	}
	volumes, err := QueryVolumes(suite.T().Context(), params)
	assert.Nil(suite.T(), err)
	assert.NotEmpty(suite.T(), volumes)
}

func (suite *VolumeDataTestSuite) TestGetVolumeTags() {
	// The suite DB accumulates across runs, so counts aren't stable - only orderability and
	// membership are asserted. Use distinctive names so no other test collides.
	_, err := AddVolume(suite.T().Context(), &vo.VolumeVO{
		Title: "Tagged Volume One",
		Tags:  []modelcore.TagVO{{Name: "AlphaTag"}, {Name: "RareTag"}},
	})
	assert.NoError(suite.T(), err)
	_, err = AddVolume(suite.T().Context(), &vo.VolumeVO{
		Title: "Tagged Volume Two",
		Tags:  []modelcore.TagVO{{Name: "AlphaTag"}},
	})
	assert.NoError(suite.T(), err)

	tags, err := GetVolumeTags(suite.T().Context(), 20)
	assert.NoError(suite.T(), err)
	// AlphaTag is on at least two volumes, RareTag on one - AlphaTag must rank above RareTag.
	assert.Contains(suite.T(), tags, "AlphaTag")
	assert.Contains(suite.T(), tags, "RareTag")
	assert.True(suite.T(), slices.Index(tags, "AlphaTag") < slices.Index(tags, "RareTag"))
}

func (suite *VolumeDataTestSuite) TestGetVolumeTagsLimitCapsCloud() {
	for i := 0; i < 5; i++ {
		_, err := AddVolume(suite.T().Context(), &vo.VolumeVO{
			Title: "Many Tags Volume",
			Tags:  []modelcore.TagVO{{Name: "Unique"}},
		})
		assert.NoError(suite.T(), err)
	}

	tags, err := GetVolumeTags(suite.T().Context(), 2)
	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), tags, 2)
}

func (suite *VolumeDataTestSuite) TestGetCatalogStats() {
	stats, err := GetCatalogStats(suite.T().Context())
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), stats)
	// SetupTest seeds one volume per test run (not cleared between test methods), so an exact
	// count isn't stable here - only that the seeded volume is reflected at all.
	assert.GreaterOrEqual(suite.T(), stats.VolumeCount, 1)
	assert.NotNil(suite.T(), stats.LastUpdated)
}

func (suite *VolumeDataTestSuite) TestGetVolumeTypeStats() {
	stats, err := GetVolumeTypeStats(suite.T().Context())
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), stats)
	// SetupTest seeds one volume per test run (not cleared between test methods), so an exact
	// count isn't stable here - only that the seeded volume is reflected at all, via the
	// CountDocuments-backed count rather than the old len(unlimited Query(...)).
	assert.GreaterOrEqual(suite.T(), stats.Count, 1)
	assert.NotNil(suite.T(), stats.LastUpdated)
	assert.NotEmpty(suite.T(), stats.MostRecentID)
}

func (suite *VolumeDataTestSuite) TestQueryVolumesProjected() {
	params := apiutil.QueryParams{
		Start:      0,
		Limit:      10,
		Projection: make([]apiutil.Projection, 0),
	}
	volumes, err := QueryVolumes(suite.T().Context(), params)
	assert.Nil(suite.T(), err)
	assert.NotEmpty(suite.T(), volumes)
}

// TestQueryVolumesDefaultsToTitleSortSoEditingDoesNotEvictARecord reproduces a live-observed
// bug: with no explicit sort, QueryVolumes used Mongo's natural (insertion) order, so editing a
// volume - which inserts a new live version document rather than mutating one in place - moved
// that volume to the back of natural order and could push it past a caller's page limit
// entirely. A browse list must not reorder itself just because one record was edited.
func (suite *VolumeDataTestSuite) TestQueryVolumesDefaultsToTitleSortSoEditingDoesNotEvictARecord() {
	// "AAA Volume" sorts first alphabetically but is added and edited last, so it's the most
	// recently inserted live version - the position natural order would put at the back.
	for i := 0; i < 5; i++ {
		_, err := AddVolume(suite.T().Context(), &vo.VolumeVO{Title: "Filler Volume"})
		assert.NoError(suite.T(), err)
	}
	firstID, err := AddVolume(suite.T().Context(), &vo.VolumeVO{Title: "AAA Volume"})
	assert.NoError(suite.T(), err)
	_, err = UpdateVolume(suite.T().Context(), *firstID, &vo.VolumeVO{Title: "AAA Volume", Description: "edited"}, models.VersionStateLive)
	assert.NoError(suite.T(), err)

	volumes, err := QueryVolumes(suite.T().Context(), apiutil.QueryParams{Start: 0, Limit: 3})
	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), volumes, 3)
	assert.Equal(suite.T(), "AAA Volume", volumes[0].Title)
}

func (suite *VolumeDataTestSuite) TestQueryVolumesPaged() {
	params := apiutil.QueryParams{
		Limit: 10,
		Start: 0,
	}
	volumes, err := QueryVolumes(suite.T().Context(), params)
	assert.Nil(suite.T(), err)
	assert.NotEmpty(suite.T(), volumes)
}

func (suite *VolumeDataTestSuite) TestUpdateVolumeLiveMovesCurrentVersion() {
	version, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title:       "Updated Test Volume",
		Description: "This volume was updated.",
	}, models.VersionStateLive)
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), version)
	assert.Equal(suite.T(), models.VersionStateLive, models.VersionState(version.State))
	assert.Equal(suite.T(), 2, version.Version)

	fetched, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), fetched)
	assert.Equal(suite.T(), "Updated Test Volume", fetched.Title)

	versions, err := ListVolumeVersions(suite.T().Context(), suite.seedVolumeID, VersionReader{Reviewer: true})
	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), versions, 2)
	assert.Equal(suite.T(), models.VersionStateArchived, models.VersionState(versions[1].State))
}

func (suite *VolumeDataTestSuite) TestUpdateVolumeSubmittedLeavesCurrentVersionUnchanged() {
	version, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title: "Proposed Title",
	}, models.VersionStateSubmitted)
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), version)
	assert.Equal(suite.T(), models.VersionStateSubmitted, models.VersionState(version.State))

	fetched, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "Test Volume", fetched.Title)
}

func (suite *VolumeDataTestSuite) TestUpdateVolumeSetsCoverAndSampleAssetIds() {
	version, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title:          "Volume With Assets",
		CoverAssetId:   "cover-abc",
		SampleAssetIds: []string{"sample-1", "sample-2"},
	}, models.VersionStateLive)
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), version)
	assert.Equal(suite.T(), "cover-abc", version.CoverAssetId)
	assert.Equal(suite.T(), []string{"sample-1", "sample-2"}, version.SampleAssetIds)

	fetched, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "cover-abc", fetched.CoverAssetId)
	assert.Equal(suite.T(), []string{"sample-1", "sample-2"}, fetched.SampleAssetIds)
}

func (suite *VolumeDataTestSuite) TestUpdateVolumePreservesCreatedAudit() {
	before, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)

	_, err = UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title: "Another Update",
	}, models.VersionStateLive)
	assert.NoError(suite.T(), err)

	after, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), before.CreatedAt, after.CreatedAt)
	assert.True(suite.T(), after.UpdatedAt.After(before.UpdatedAt) || after.UpdatedAt.Equal(before.UpdatedAt))
}

func (suite *VolumeDataTestSuite) TestUpdateVolumeSetsFormat() {
	version, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title:  "Volume With Format",
		Format: "hardcover",
	}, models.VersionStateLive)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "hardcover", version.Format)

	fetched, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "hardcover", fetched.Format)
}

func (suite *VolumeDataTestSuite) TestUpdateVolumeNotFound() {
	version, err := UpdateVolume(suite.T().Context(), "000000000000000000000000", &vo.VolumeVO{
		Title: "Does Not Exist",
	}, models.VersionStateLive)
	assert.NoError(suite.T(), err)
	assert.Nil(suite.T(), version)
}

// TestUpdateVolumeWithPublisherRelationship guards against a regression: VolumeVO.Publishers
// used to be a value slice ([]PublisherVO), which panicked when a caller further up the stack
// (catalog-api) marshaled it via the jsonapi library - a nil-check on a non-pointer struct.
// UpdateVolume/GetVolume don't marshal jsonapi themselves, but this confirms the pointer-slice
// round-trips correctly at this layer, which is the part that regressed.
func (suite *VolumeDataTestSuite) TestUpdateVolumeWithPublisherRelationship() {
	publisherID, err := AddPublisher(suite.T().Context(), &vo.PublisherVO{Name: "Test Publisher"})
	assert.NoError(suite.T(), err)
	assert.NotEmpty(suite.T(), publisherID)

	_, err = UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title:      "Volume With Publisher",
		Publishers: []*vo.PublisherVO{{ID: *publisherID}},
	}, models.VersionStateLive)
	assert.NoError(suite.T(), err)

	fetched, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), fetched)
	assert.Len(suite.T(), fetched.Publishers, 1)
	assert.Equal(suite.T(), *publisherID, fetched.Publishers[0].ID)
	assert.Equal(suite.T(), "Test Publisher", fetched.Publishers[0].Name)
}

func (suite *VolumeDataTestSuite) TestListVolumeVersions() {
	_, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{Title: "V2"}, models.VersionStateLive)
	assert.NoError(suite.T(), err)

	versions, err := ListVolumeVersions(suite.T().Context(), suite.seedVolumeID, VersionReader{Reviewer: true})
	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), versions, 2)
	assert.Equal(suite.T(), 2, versions[0].Version)
	assert.Equal(suite.T(), 1, versions[1].Version)
}

func (suite *VolumeDataTestSuite) TestGetVolumeVersion() {
	version, err := GetVolumeVersion(suite.T().Context(), suite.seedVolumeID, 1, VersionReader{Reviewer: true})
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), version)
	assert.Equal(suite.T(), "Test Volume", version.Title)
}

func (suite *VolumeDataTestSuite) TestGetVolumeVersionNotFound() {
	version, err := GetVolumeVersion(suite.T().Context(), suite.seedVolumeID, 99, VersionReader{Reviewer: true})
	assert.NoError(suite.T(), err)
	assert.Nil(suite.T(), version)
}

func (suite *VolumeDataTestSuite) TestAcceptVolumeVersionFullCleanPromotesSubmission() {
	submitted, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title:       "Submitted Title",
		Description: "This is a test volume.",
	}, models.VersionStateSubmitted)
	assert.NoError(suite.T(), err)

	accepted, conflicts, err := AcceptVolumeVersion(suite.T().Context(), suite.seedVolumeID, submitted.Version, nil, "editor-1", nil, nil, nil)
	assert.NoError(suite.T(), err)
	assert.Empty(suite.T(), conflicts)
	assert.Equal(suite.T(), submitted.Version, accepted.Version)
	assert.Equal(suite.T(), models.VersionStateLive, models.VersionState(accepted.State))

	fetched, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "Submitted Title", fetched.Title)
}

func (suite *VolumeDataTestSuite) TestAcceptVolumeVersionSelectedFieldsDerivesNewVersion() {
	submitted, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title:       "Submitted Title",
		Description: "Submitted description.",
	}, models.VersionStateSubmitted)
	assert.NoError(suite.T(), err)

	accepted, conflicts, err := AcceptVolumeVersion(suite.T().Context(), suite.seedVolumeID, submitted.Version, []string{"title"}, "editor-1", nil, nil, nil)
	assert.NoError(suite.T(), err)
	assert.Empty(suite.T(), conflicts)
	assert.NotEqual(suite.T(), submitted.Version, accepted.Version)
	assert.Equal(suite.T(), "Submitted Title", accepted.Title)
	assert.Equal(suite.T(), "This is a test volume.", accepted.Description)

	original, err := GetVolumeVersion(suite.T().Context(), suite.seedVolumeID, submitted.Version, VersionReader{Reviewer: true})
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), models.VersionStatePartiallyAccepted, models.VersionState(original.State))
	assert.NotNil(suite.T(), original.ResultingVersion)
	assert.Equal(suite.T(), accepted.Version, *original.ResultingVersion)
}

func (suite *VolumeDataTestSuite) TestAcceptVolumeVersionConflictExcludesDriftedField() {
	submitted, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title:       "Submitted Title",
		Description: "Submitted description.",
	}, models.VersionStateSubmitted)
	assert.NoError(suite.T(), err)

	// A different edit lands on the live record after submission, drifting Description.
	_, err = UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title:       "Test Volume",
		Description: "Someone else changed this first.",
	}, models.VersionStateLive)
	assert.NoError(suite.T(), err)

	accepted, conflicts, err := AcceptVolumeVersion(suite.T().Context(), suite.seedVolumeID, submitted.Version, nil, "editor-1", nil, nil, nil)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), []string{"description"}, conflicts)
	assert.Equal(suite.T(), "Submitted Title", accepted.Title)
	assert.Equal(suite.T(), "Someone else changed this first.", accepted.Description)
}

func (suite *VolumeDataTestSuite) TestRejectVolumeVersion() {
	submitted, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title: "Rejected Title",
	}, models.VersionStateSubmitted)
	assert.NoError(suite.T(), err)

	note := "not a good fit"
	err = RejectVolumeVersion(suite.T().Context(), suite.seedVolumeID, submitted.Version, "editor-1", &note)
	assert.NoError(suite.T(), err)

	rejected, err := GetVolumeVersion(suite.T().Context(), suite.seedVolumeID, submitted.Version, VersionReader{Reviewer: true})
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), models.VersionStateRejected, models.VersionState(rejected.State))
	assert.Equal(suite.T(), &note, rejected.ReviewNote)

	fetched, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "Test Volume", fetched.Title)
}

func (suite *VolumeDataTestSuite) TestSetCurrentVolumeVersionRollback() {
	_, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title: "V2 Title",
	}, models.VersionStateLive)
	assert.NoError(suite.T(), err)

	restored, err := SetCurrentVolumeVersion(suite.T().Context(), suite.seedVolumeID, 1, "test-reviewer")
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), models.VersionStateLive, models.VersionState(restored.State))

	fetched, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), "Test Volume", fetched.Title)

	v2, err := GetVolumeVersion(suite.T().Context(), suite.seedVolumeID, 2, VersionReader{Reviewer: true})
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), models.VersionStateArchived, models.VersionState(v2.State))
}

func (suite *VolumeDataTestSuite) TestSoftDeleteVolumeLifecycle() {
	err := SoftDeleteVolume(suite.T().Context(), suite.seedVolumeID, "admin-1")
	assert.NoError(suite.T(), err)

	results, err := QueryVolumes(suite.T().Context(), apiutil.QueryParams{Limit: 100})
	assert.NoError(suite.T(), err)
	for _, v := range results {
		assert.NotEqual(suite.T(), suite.seedVolumeID, v.ID, "deleted volume should be excluded from QueryVolumes")
	}

	fetched, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), fetched, "GetVolume must still return a soft-deleted record")
	assert.NotNil(suite.T(), fetched.DeletedAt)
	assert.Equal(suite.T(), "admin-1", *fetched.DeletedBy)

	err = RestoreVolume(suite.T().Context(), suite.seedVolumeID, "test-restorer")
	assert.NoError(suite.T(), err)

	restored, err := GetVolume(suite.T().Context(), suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	assert.Nil(suite.T(), restored.DeletedAt)

	results, err = QueryVolumes(suite.T().Context(), apiutil.QueryParams{Limit: 100})
	assert.NoError(suite.T(), err)
	found := false
	for _, v := range results {
		if v.ID == suite.seedVolumeID {
			found = true
		}
	}
	assert.True(suite.T(), found, "restored volume should reappear in QueryVolumes")
}

func TestDbTestSuite(t *testing.T) {
	suite.Run(t, new(VolumeDataTestSuite))
}

// linkEdit describes a stored submission of the seed volume against base version 1.
type linkEdit struct {
	publishers, studios, licenses []string
	credits                       []models.Credit
	title                         string
}

// submitLinkEdit stores the next version of the seed volume as a submitted edit based on version 1
// and returns its version number.
func (suite *VolumeDataTestSuite) submitLinkEdit(e linkEdit) int {
	ctx := suite.T().Context()
	base, err := getVolumeVersion(ctx, suite.seedVolumeID, 1)
	assert.NoError(suite.T(), err)
	next, err := nextVolumeVersionNumber(ctx, suite.seedVolumeID)
	assert.NoError(suite.T(), err)
	sub := *base
	one := 1
	sub.ID, sub.Version, sub.State, sub.BaseVersion = primitive.NewObjectID().Hex(), next, models.VersionStateSubmitted, &one
	sub.SubmittedBy = "submitter-1"
	sub.PublisherIds = append(append([]string{}, base.PublisherIds...), e.publishers...)
	sub.StudioIds = append(append([]string{}, base.StudioIds...), e.studios...)
	sub.LicenseIds = append(append([]string{}, base.LicenseIds...), e.licenses...)
	sub.PendingCredits = e.credits
	if e.title != "" {
		sub.Title = e.title
	}
	_, err = database.Insert[models.VolumeVersion](volumeVersionCollection, sub)
	assert.NoError(suite.T(), err)
	return next
}

func (suite *VolumeDataTestSuite) stored(version int) *models.VolumeVersion {
	v, err := getVolumeVersion(suite.T().Context(), suite.seedVolumeID, version)
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), v)
	return v
}

func noCredits() LinkReview { empty := []models.Credit{}; return LinkReview{CurrentCredits: &empty} }

func (suite *VolumeDataTestSuite) acceptLinks(version int, selected []string, r LinkReview) (*vo.VolumeVersionVO, error) {
	accepted, _, err := AcceptVolumeVersionWithLinks(suite.T().Context(), suite.seedVolumeID, version, selected, "editor-1", nil, nil, nil, r)
	return accepted, err
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksNoVetoPublishesSubmissionAndArchivesBase() {
	v := suite.submitLinkEdit(linkEdit{publishers: []string{"p-new"}})

	accepted, err := suite.acceptLinks(v, nil, noCredits())
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), v, accepted.Version)
	assert.Contains(suite.T(), suite.stored(v).PublisherIds, "p-new")
	assert.Equal(suite.T(), models.VersionStateLive, suite.stored(v).State)
	assert.Equal(suite.T(), models.VersionStateArchived, suite.stored(1).State)
	meta, _ := getVolumeMeta(suite.T().Context(), suite.seedVolumeID)
	assert.Equal(suite.T(), v, meta.CurrentVersion)
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksVetoDerivesVersionWithoutLink() {
	v := suite.submitLinkEdit(linkEdit{title: "Retitled", publishers: []string{"p-new"}, credits: []models.Credit{{PersonID: "person-1", Role: "author"}}})

	_, err := suite.acceptLinks(v, nil, LinkReview{CurrentCredits: noCredits().CurrentCredits,
		Vetoes: LinkVetoes{AddedPublisherIDs: []string{"p-new"}, AddedPersonIDs: []string{"person-1"}}})
	assert.NoError(suite.T(), err)

	derived := suite.stored(v + 1)
	assert.NotContains(suite.T(), derived.PublisherIds, "p-new")
	assert.Empty(suite.T(), derived.PendingCredits)
	assert.Equal(suite.T(), models.VersionStatePartiallyAccepted, suite.stored(v).State)
	assert.Equal(suite.T(), v+1, *suite.stored(v).ResultingVersion)
	assert.Equal(suite.T(), models.VersionStateArchived, suite.stored(1).State)
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksBaseDiffersFromCurrentKeepsLiveChange() {
	ctx := suite.T().Context()
	v := suite.submitLinkEdit(linkEdit{publishers: []string{"p-new"}})
	live, err := UpdateVolume(ctx, suite.seedVolumeID, &vo.VolumeVO{Title: "Live Title", Description: "This is a test volume."}, models.VersionStateLive)
	assert.NoError(suite.T(), err)

	_, err = suite.acceptLinks(v, nil, noCredits())
	assert.NoError(suite.T(), err)

	derived := suite.stored(v + 2)
	assert.Equal(suite.T(), "Live Title", derived.Title)
	assert.Contains(suite.T(), derived.PublisherIds, "p-new")
	assert.Equal(suite.T(), models.VersionStateArchived, suite.stored(live.Version).State)
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksVetoedRemovalKeepsItem() {
	ctx := suite.T().Context()
	assert.NoError(suite.T(), setVolumeVersionState(ctx, suite.seedVolumeID, 1, bson.D{{Key: "publisher_ids", Value: []string{"p-old"}}}))
	v := suite.submitLinkEdit(linkEdit{title: "Retitled"})
	assert.NoError(suite.T(), setVolumeVersionState(ctx, suite.seedVolumeID, v, bson.D{{Key: "publisher_ids", Value: []string{}}}))

	_, err := suite.acceptLinks(v, nil, LinkReview{CurrentCredits: noCredits().CurrentCredits, Vetoes: LinkVetoes{RemovedPublisherIDs: []string{"p-old"}}})
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), []string{"p-old"}, suite.stored(v+1).PublisherIds)
	assert.Equal(suite.T(), "Retitled", suite.stored(v+1).Title)
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksVetoesStudioAndLicense() {
	v := suite.submitLinkEdit(linkEdit{title: "Retitled", studios: []string{"s-new"}, licenses: []string{"l-new"}})

	_, err := suite.acceptLinks(v, nil, LinkReview{CurrentCredits: noCredits().CurrentCredits,
		Vetoes: LinkVetoes{AddedStudioIDs: []string{"s-new"}, AddedLicenseIDs: []string{"l-new"}}})
	assert.NoError(suite.T(), err)
	assert.NotContains(suite.T(), suite.stored(v+1).StudioIds, "s-new")
	assert.NotContains(suite.T(), suite.stored(v+1).LicenseIds, "l-new")
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksVetoOfUnchangedLinkIsStale() {
	v := suite.submitLinkEdit(linkEdit{publishers: []string{"p-new"}})

	_, err := suite.acceptLinks(v, nil, LinkReview{CurrentCredits: noCredits().CurrentCredits, Vetoes: LinkVetoes{AddedPublisherIDs: []string{"not-added"}}})
	assert.ErrorIs(suite.T(), err, ErrStaleReview)
	assert.Equal(suite.T(), models.VersionStateSubmitted, suite.stored(v).State)
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksRequiresCurrentCredits() {
	v := suite.submitLinkEdit(linkEdit{publishers: []string{"p-new"}})
	_, err := suite.acceptLinks(v, nil, LinkReview{Vetoes: LinkVetoes{AddedPublisherIDs: []string{"p-new"}}})
	assert.ErrorIs(suite.T(), err, ErrCurrentCreditsRequired)
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksCurrentCreditsCarryIntoDerivedVersion() {
	v := suite.submitLinkEdit(linkEdit{title: "Retitled", publishers: []string{"p-new"}})
	current := []models.Credit{{PersonID: "live-person", Role: "editor"}}

	_, err := suite.acceptLinks(v, nil, LinkReview{CurrentCredits: &current, Vetoes: LinkVetoes{AddedPublisherIDs: []string{"p-new"}}})
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), current, suite.stored(v+1).PendingCredits)
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksSelectionWithoutLinkFieldsLeavesLinksAndCredits() {
	v := suite.submitLinkEdit(linkEdit{publishers: []string{"p-new"}, title: "Retitled", credits: []models.Credit{{PersonID: "person-1", Role: "author"}}})
	current := []models.Credit{{PersonID: "live-person", Role: "editor"}}

	_, err := suite.acceptLinks(v, []string{"title"}, LinkReview{CurrentCredits: &current})
	assert.NoError(suite.T(), err)
	derived := suite.stored(v + 1)
	assert.Equal(suite.T(), "Retitled", derived.Title)
	assert.NotContains(suite.T(), derived.PublisherIds, "p-new")
	assert.Equal(suite.T(), current, derived.PendingCredits)
}

func (suite *VolumeDataTestSuite) TestAcceptWithLinksVetoesOnFirstPublication() {
	ctx := suite.T().Context()
	id, err := AddPendingVolume(ctx, &vo.VolumeVO{Title: "New"}, "submitter-1", nil, nil)
	assert.NoError(suite.T(), err)
	assert.NoError(suite.T(), setVolumeVersionState(ctx, *id, 1, bson.D{
		{Key: "publisher_ids", Value: []string{"p-keep", "p-veto"}},
		{Key: "pending_credits", Value: []models.Credit{{PersonID: "person-1", Role: "author"}}},
	}))

	_, _, err = AcceptVolumeVersionWithLinks(ctx, *id, 1, nil, "editor-1", nil, nil, nil,
		LinkReview{Vetoes: LinkVetoes{AddedPublisherIDs: []string{"p-veto"}, AddedPersonIDs: []string{"person-1"}}})
	assert.NoError(suite.T(), err)

	live, err := getVolumeVersion(ctx, *id, 1)
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), models.VersionStateLive, live.State)
	assert.Equal(suite.T(), []string{"p-keep"}, live.PublisherIds)
	assert.Empty(suite.T(), live.PendingCredits)
}

func (suite *VolumeDataTestSuite) TestConcurrentAcceptsOfTwoSubmissionsPublishOne() {
	a := suite.submitLinkEdit(linkEdit{publishers: []string{"p-a"}})
	b := suite.submitLinkEdit(linkEdit{publishers: []string{"p-b"}})

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, v := range []int{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = suite.acceptLinks(v, nil, noCredits())
		}()
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			assert.ErrorIs(suite.T(), err, ErrConcurrentAccept)
		}
	}
	meta, _ := getVolumeMeta(suite.T().Context(), suite.seedVolumeID)
	assert.Equal(suite.T(), models.VersionStateLive, suite.stored(meta.CurrentVersion).State)
	live := 0
	all, err := ListVolumeVersions(suite.T().Context(), suite.seedVolumeID, VersionReader{Reviewer: true})
	assert.NoError(suite.T(), err)
	for _, v := range all {
		if string(v.State) == string(models.VersionStateLive) {
			live++
		}
	}
	assert.Equal(suite.T(), 1, live, "exactly one live version")

	derived := 0
	for _, n := range []int{a, b} {
		if suite.stored(n).State == models.VersionStatePartiallyAccepted {
			derived++
		}
	}
	assert.Len(suite.T(), all, 1+2+derived, "no orphan derived version")
}

func (suite *VolumeDataTestSuite) TestPointerFailureOtherThanARaceLeavesDerivedVersion() {
	v := suite.submitLinkEdit(linkEdit{title: "Retitled", publishers: []string{"p-new"}})
	orig := pointerMover
	pointerMover = func(context.Context, string, int, int, string) error { return errors.New("timeout") }
	_, err := suite.acceptLinks(v, nil, LinkReview{CurrentCredits: noCredits().CurrentCredits, Vetoes: LinkVetoes{AddedPublisherIDs: []string{"p-new"}}})
	pointerMover = orig
	assert.Error(suite.T(), err)
	assert.NotErrorIs(suite.T(), err, ErrConcurrentAccept)
	assert.Equal(suite.T(), v+1, *suite.stored(v).ResultingVersion)
	assert.NotNil(suite.T(), suite.stored(v+1))

	// The pointer never moved; accepting again resumes and finishes.
	_, err = suite.acceptLinks(v, nil, noCredits())
	assert.NoError(suite.T(), err)
	meta, _ := getVolumeMeta(suite.T().Context(), suite.seedVolumeID)
	assert.Equal(suite.T(), v+1, meta.CurrentVersion)
	assert.Equal(suite.T(), models.VersionStateLive, suite.stored(v+1).State)
	assert.Equal(suite.T(), models.VersionStateArchived, suite.stored(1).State)
	assert.Len(suite.T(), suite.versionCount(), 3, "no second derived version")
}

func (suite *VolumeDataTestSuite) TestLostRaceRevertsSubmissionAndRemovesDerived() {
	v := suite.submitLinkEdit(linkEdit{title: "Retitled", publishers: []string{"p-new"}})
	orig := pointerMover
	pointerMover = func(context.Context, string, int, int, string) error { return ErrConcurrentAccept }
	_, err := suite.acceptLinks(v, nil, LinkReview{CurrentCredits: noCredits().CurrentCredits, Vetoes: LinkVetoes{AddedPublisherIDs: []string{"p-new"}}})
	pointerMover = orig
	assert.ErrorIs(suite.T(), err, ErrConcurrentAccept)
	assert.Equal(suite.T(), models.VersionStateSubmitted, suite.stored(v).State)
	assert.Nil(suite.T(), suite.stored(v).ResultingVersion)
	assert.Len(suite.T(), suite.versionCount(), 2)
}

func (suite *VolumeDataTestSuite) resumePromote(pointerMoved bool) {
	ctx := suite.T().Context()
	v := suite.submitLinkEdit(linkEdit{publishers: []string{"p-new"}})
	// Crash after the submission went live, with or without the pointer move.
	assert.NoError(suite.T(), setVolumeVersionState(ctx, suite.seedVolumeID, v, bson.D{
		{Key: "state", Value: string(models.VersionStateLive)}, {Key: "reviewed_by", Value: "editor-1"}}))
	if pointerMoved {
		assert.NoError(suite.T(), moveVolumePointer(ctx, suite.seedVolumeID, 1, v, "editor-1"))
	}

	_, err := suite.acceptLinks(v, nil, noCredits())
	assert.NoError(suite.T(), err)
	meta, _ := getVolumeMeta(ctx, suite.seedVolumeID)
	assert.Equal(suite.T(), v, meta.CurrentVersion)
	assert.Equal(suite.T(), models.VersionStateArchived, suite.stored(1).State)
	assert.Equal(suite.T(), models.VersionStateLive, suite.stored(v).State)
}

func (suite *VolumeDataTestSuite) TestPromoteResumesAfterCrashBeforePointerMove() {
	suite.resumePromote(false)
}

func (suite *VolumeDataTestSuite) TestPromoteResumesAfterCrashAfterPointerMove() {
	suite.resumePromote(true)
}

func (suite *VolumeDataTestSuite) TestDerivedResumesAfterCrashAfterPointerMove() {
	ctx := suite.T().Context()
	v := suite.submitLinkEdit(linkEdit{title: "Retitled", publishers: []string{"p-new"}})
	orig := pointerMover
	// Crash right after the pointer moved: the move is applied, then the process dies.
	pointerMover = func(c context.Context, id string, from, to int, by string) error {
		if err := moveVolumePointer(c, id, from, to, by); err != nil {
			return err
		}
		return errors.New("connection lost")
	}
	_, err := suite.acceptLinks(v, nil, LinkReview{CurrentCredits: noCredits().CurrentCredits, Vetoes: LinkVetoes{AddedPublisherIDs: []string{"p-new"}}})
	pointerMover = orig
	assert.Error(suite.T(), err)
	assert.NotEqual(suite.T(), models.VersionStateLive, suite.stored(v+1).State)

	_, err = suite.acceptLinks(v, nil, noCredits())
	assert.NoError(suite.T(), err)
	meta, _ := getVolumeMeta(ctx, suite.seedVolumeID)
	assert.Equal(suite.T(), v+1, meta.CurrentVersion)
	assert.Equal(suite.T(), models.VersionStateLive, suite.stored(v+1).State)
	assert.Equal(suite.T(), models.VersionStateArchived, suite.stored(1).State)
	assert.Len(suite.T(), suite.versionCount(), 3)
}

func (suite *VolumeDataTestSuite) versionCount() []*vo.VolumeVersionVO {
	all, err := ListVolumeVersions(suite.T().Context(), suite.seedVolumeID, VersionReader{Reviewer: true})
	assert.NoError(suite.T(), err)
	return all
}

func (suite *VolumeDataTestSuite) vetoPublisher(v int) (*vo.VolumeVersionVO, error) {
	return suite.acceptLinks(v, nil, LinkReview{CurrentCredits: noCredits().CurrentCredits, Vetoes: LinkVetoes{AddedPublisherIDs: []string{"p-new"}}})
}

func (suite *VolumeDataTestSuite) TestDerivedResumesAfterCrashBeforeBaseArchive() {
	v := suite.submitLinkEdit(linkEdit{title: "Retitled", publishers: []string{"p-new"}})
	_, err := suite.vetoPublisher(v)
	assert.NoError(suite.T(), err)
	assert.NoError(suite.T(), setVolumeVersionState(suite.T().Context(), suite.seedVolumeID, 1, bson.D{{Key: "state", Value: string(models.VersionStateLive)}}))

	result, err := suite.acceptLinks(v, nil, noCredits())
	assert.NoError(suite.T(), err)
	assert.Equal(suite.T(), v+1, result.Version)
	assert.Equal(suite.T(), models.VersionStateArchived, suite.stored(1).State)
	assert.Len(suite.T(), suite.versionCount(), 3)
}

func (suite *VolumeDataTestSuite) TestResumeAfterAnotherAcceptTookThePointerCleansUp() {
	ctx := suite.T().Context()
	v := suite.submitLinkEdit(linkEdit{title: "Retitled", publishers: []string{"p-new"}})
	orig := pointerMover
	pointerMover = func(context.Context, string, int, int, string) error { return errors.New("timeout") }
	_, err := suite.vetoPublisher(v)
	pointerMover = orig
	assert.Error(suite.T(), err)
	// Another accept moved the pointer to a version that is neither the base nor the derived one.
	other := suite.submitLinkEdit(linkEdit{studios: []string{"s-other"}})
	assert.NoError(suite.T(), moveVolumePointer(ctx, suite.seedVolumeID, 1, other, "editor-2"))

	_, err = suite.acceptLinks(v, nil, noCredits())
	assert.ErrorIs(suite.T(), err, ErrConcurrentAccept)
	assert.Equal(suite.T(), models.VersionStateSubmitted, suite.stored(v).State)
	assert.Len(suite.T(), suite.versionCount(), 3, "derived version removed")
}

func (suite *VolumeDataTestSuite) TestRetryAfterCrashBetweenFlipAndDerivedInsertDerivesOnce() {
	ctx := suite.T().Context()
	v := suite.submitLinkEdit(linkEdit{title: "Retitled", publishers: []string{"p-new"}})
	assert.NoError(suite.T(), setVolumeVersionState(ctx, suite.seedVolumeID, v, bson.D{
		{Key: "state", Value: string(models.VersionStatePartiallyAccepted)},
		{Key: "reviewed_by", Value: "editor-1"}, {Key: "resulting_version", Value: v + 1}}))

	_, err := suite.vetoPublisher(v)
	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), suite.versionCount(), 3, "no orphan, no second derived version")
	assert.Equal(suite.T(), v+1, *suite.stored(v).ResultingVersion)
}

func (suite *VolumeDataTestSuite) TestLateRevertDoesNotUnpublishAnAcceptedVersion() {
	v := suite.submitLinkEdit(linkEdit{publishers: []string{"p-new"}})
	_, err := suite.acceptLinks(v, nil, noCredits())
	assert.NoError(suite.T(), err)

	revertVolumeAccept(suite.T().Context(), suite.seedVolumeID, v, models.VersionStateLive)
	assert.Equal(suite.T(), models.VersionStateLive, suite.stored(v).State)
}

func (suite *VolumeDataTestSuite) TestVetoingEveryChangeIsRefused() {
	v := suite.submitLinkEdit(linkEdit{publishers: []string{"p-new"}})
	_, err := suite.vetoPublisher(v)
	assert.ErrorIs(suite.T(), err, ErrNoChangesAccepted)
	assert.Equal(suite.T(), models.VersionStateSubmitted, suite.stored(v).State)
	assert.Len(suite.T(), suite.versionCount(), 2)
}

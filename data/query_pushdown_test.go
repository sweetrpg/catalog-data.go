package data

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
	apiutil "github.com/sweetrpg/api-core.go/util"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	modelcore "github.com/sweetrpg/model-core.go/vo"
	dbconstants "github.com/sweetrpg/mongodb.go/constants"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/event"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// QueryPushdownTestSuite covers stage 2 of catalog-list-handlers-query-pushdown: the multi-field
// `q` search on QueryVolumes, the shared name-`contains` filter on the four engine entities, and
// the search-field indexes that back them.
type QueryPushdownTestSuite struct {
	suite.Suite
}

func (suite *QueryPushdownTestSuite) SetupTest() {
	_ = os.Setenv(dbconstants.DB_URI, os.Getenv("TEST_DB_URI"))
	logging.Init()
	database.SetupDatabase()
	ctx := suite.T().Context()
	for _, ensure := range []func(context.Context) error{
		EnsureVolumeVersioningIndexes, EnsurePublisherVersioningIndexes,
		EnsureStudioVersioningIndexes, EnsurePersonVersioningIndexes,
		EnsureLicenseVersioningIndexes,
	} {
		assert.NoError(suite.T(), ensure(ctx))
	}
}

func regexFilter(field, value string) []apiutil.Filter {
	op := "$regex"
	return []apiutil.Filter{{Field: field, Operation: &op, Value: []string{value}}}
}

func (suite *QueryPushdownTestSuite) indexExists(collection, name string) bool {
	cur, err := database.Db.Collection(collection).Indexes().List(suite.T().Context())
	assert.NoError(suite.T(), err)
	var specs []bson.M
	assert.NoError(suite.T(), cur.All(suite.T().Context(), &specs))
	for _, s := range specs {
		if s["name"] == name {
			return true
		}
	}
	return false
}

// 2.2: a `q` matching only a volume's description (not its title) is returned.
func (suite *QueryPushdownTestSuite) TestQueryVolumesMultiFieldSearchMatchesDescriptionOnly() {
	ctx := suite.T().Context()
	hit, err := AddVolume(ctx, &vo.VolumeVO{Title: "Wholly Ordinary Title", Description: "mentions qpzz2marker in the blurb"})
	assert.NoError(suite.T(), err)
	_, err = AddVolume(ctx, &vo.VolumeVO{Title: "qpzz2marker Not In Description", Description: "clean"})
	assert.NoError(suite.T(), err)

	results, err := QueryVolumes(ctx, apiutil.QueryParams{
		Limit:  200,
		Filter: []apiutil.Filter{{Field: "q", Value: []string{"qpzz2marker"}}},
	})
	assert.NoError(suite.T(), err)

	var ids []string
	for _, r := range results {
		ids = append(ids, r.ID)
	}
	assert.Contains(suite.T(), ids, *hit, "volume whose description contains the term must match")
	// The title-only match is also returned (q ORs across title too) - the point of 2.2 is that
	// a description-only hit is not missed, which the Contains above proves.
}

// A `q` term with regex metacharacters is matched literally (QuoteMeta in appendSearchOr), not
// interpreted as a pattern - so a crafted value can't drive $regex backtracking, and the term
// finds the record that actually contains that punctuation.
func (suite *QueryPushdownTestSuite) TestQueryVolumesSearchTermIsLiteralNotRegex() {
	ctx := suite.T().Context()
	hit, err := AddVolume(ctx, &vo.VolumeVO{Title: "Manual qp(a+)zz7lit Edition", Description: "x"})
	assert.NoError(suite.T(), err)
	_, err = AddVolume(ctx, &vo.VolumeVO{Title: "Manual qpaaaazz7lit Edition", Description: "x"})
	assert.NoError(suite.T(), err)

	results, err := QueryVolumes(ctx, apiutil.QueryParams{
		Limit:  200,
		Filter: []apiutil.Filter{{Field: "q", Value: []string{"qp(a+)zz7lit"}}},
	})
	assert.NoError(suite.T(), err)

	var ids []string
	for _, r := range results {
		ids = append(ids, r.ID)
	}
	assert.Equal(suite.T(), []string{*hit}, ids,
		"only the literal '(a+)' title matches - not the 'aaaa' one, and no regex error")
}

// 2.3: name-`contains` filter returns only matching records - one per engine entity type.
func (suite *QueryPushdownTestSuite) TestQueryPublishersNameContains() {
	ctx := suite.T().Context()
	hit, err := AddPublisher(ctx, &vo.PublisherVO{Name: "Qpzz3 Marker Press"})
	assert.NoError(suite.T(), err)
	_, err = AddPublisher(ctx, &vo.PublisherVO{Name: "Different House"})
	assert.NoError(suite.T(), err)

	results, err := QueryPublishers(ctx, apiutil.QueryParams{Limit: 200, Filter: regexFilter("name", "qpzz3")})
	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), results, 1)
	if len(results) == 1 {
		assert.Equal(suite.T(), *hit, results[0].ID)
	}
}

func (suite *QueryPushdownTestSuite) TestQueryStudiosNameContains() {
	ctx := suite.T().Context()
	hit, err := AddStudio(ctx, &vo.StudioVO{Name: "Qpzz4 Marker Studio"})
	assert.NoError(suite.T(), err)
	_, err = AddStudio(ctx, &vo.StudioVO{Name: "Unrelated Studio"})
	assert.NoError(suite.T(), err)

	results, err := QueryStudios(ctx, apiutil.QueryParams{Limit: 200, Filter: regexFilter("name", "qpzz4")})
	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), results, 1)
	if len(results) == 1 {
		assert.Equal(suite.T(), *hit, results[0].ID)
	}
}

func (suite *QueryPushdownTestSuite) TestQueryPersonsNameContains() {
	ctx := suite.T().Context()
	hit, err := AddPerson(ctx, &vo.PersonVO{Name: "Qpzz5 Marker Person"})
	assert.NoError(suite.T(), err)
	_, err = AddPerson(ctx, &vo.PersonVO{Name: "Someone Else"})
	assert.NoError(suite.T(), err)

	results, err := QueryPersons(ctx, apiutil.QueryParams{Limit: 200, Filter: regexFilter("name", "qpzz5")})
	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), results, 1)
	if len(results) == 1 {
		assert.Equal(suite.T(), *hit, results[0].ID)
	}
}

func (suite *QueryPushdownTestSuite) TestQueryLicensesTitleContains() {
	ctx := suite.T().Context()
	hit, err := AddLicense(ctx, &vo.LicenseVO{Title: "Qpzz6 Marker License"})
	assert.NoError(suite.T(), err)
	_, err = AddLicense(ctx, &vo.LicenseVO{Title: "Ordinary License"})
	assert.NoError(suite.T(), err)

	results, err := QueryLicenses(ctx, apiutil.QueryParams{Limit: 200, Filter: regexFilter("title", "qpzz6")})
	assert.NoError(suite.T(), err)
	assert.Len(suite.T(), results, 1)
	if len(results) == 1 {
		assert.Equal(suite.T(), *hit, results[0].ID)
	}
}

// Writers set only a tag's name, so `q` has to match tags.name, in both the query and the count.
func (suite *QueryPushdownTestSuite) TestQueryVolumesSearchMatchesTagName() {
	ctx := suite.T().Context()
	hit, err := AddVolume(ctx, &vo.VolumeVO{Title: "Tagged Volume", Tags: []modelcore.TagVO{{Name: "Qpzz7-Tag"}}})
	suite.Require().NoError(err)

	params := apiutil.QueryParams{Limit: 200, Filter: []apiutil.Filter{{Field: "q", Value: []string{"qpzz7-tag"}}}}
	results, err := QueryVolumes(ctx, params)
	suite.Require().NoError(err)
	count, err := CountVolumes(ctx, params)
	suite.Require().NoError(err)

	suite.Require().Len(results, 1)
	suite.Equal(*hit, results[0].ID)
	suite.EqualValues(1, count)
}

// 2.4: each search field has a backing index.
func (suite *QueryPushdownTestSuite) TestSearchIndexesExist() {
	for _, field := range []string{"title_1", "description_1", "tags.name_1"} {
		assert.True(suite.T(), suite.indexExists(volumeVersionCollection, field), "volumes: %s", field)
	}
	assert.True(suite.T(), suite.indexExists(publisherVersionCollection, "name_1"))
	assert.True(suite.T(), suite.indexExists(studioVersionCollection, "name_1"))
	assert.True(suite.T(), suite.indexExists(personVersionCollection, "name_1"))
	assert.True(suite.T(), suite.indexExists(licenseVersionCollection, "title_1"))
}

// 3b.1: Count<Entity> equals the length of an unpaginated Query<Entity> for the same filter,
// both unfiltered and filtered.
func (suite *QueryPushdownTestSuite) TestCountMatchesUnpaginatedQueryLength() {
	ctx := suite.T().Context()
	const big = 100000

	assertCount := func(name string, count int64, err error, queryLen int) {
		assert.NoError(suite.T(), err, name)
		assert.EqualValues(suite.T(), queryLen, count, "%s: count must equal unpaginated Query length", name)
	}

	// Volumes: two carry the marker in the description, one does not.
	_, err := AddVolume(ctx, &vo.VolumeVO{Title: "V A", Description: "has cntmk1 marker"})
	assert.NoError(suite.T(), err)
	_, err = AddVolume(ctx, &vo.VolumeVO{Title: "cntmk1 in title too", Description: "x"})
	assert.NoError(suite.T(), err)
	_, err = AddVolume(ctx, &vo.VolumeVO{Title: "V C", Description: "unrelated"})
	assert.NoError(suite.T(), err)

	allVols, err := QueryVolumes(ctx, apiutil.QueryParams{Limit: big})
	assert.NoError(suite.T(), err)
	cVol, err := CountVolumes(ctx, apiutil.QueryParams{Limit: big})
	assertCount("volumes unfiltered", cVol, err, len(allVols))

	qVol := apiutil.QueryParams{Limit: big, Filter: []apiutil.Filter{{Field: "q", Value: []string{"cntmk1"}}}}
	fVols, err := QueryVolumes(ctx, qVol)
	assert.NoError(suite.T(), err)
	cVolF, err := CountVolumes(ctx, qVol)
	assertCount("volumes q=cntmk1", cVolF, err, len(fVols))

	// Engine entities.
	seedPub := func(n string) { _, e := AddPublisher(ctx, &vo.PublisherVO{Name: n}); assert.NoError(suite.T(), e) }
	seedPub("Cntmk2 One")
	seedPub("Cntmk2 Two")
	seedPub("Elsewhere")
	allPub, err := QueryPublishers(ctx, apiutil.QueryParams{Limit: big})
	assert.NoError(suite.T(), err)
	cPub, err := CountPublishers(ctx, apiutil.QueryParams{Limit: big})
	assertCount("publishers unfiltered", cPub, err, len(allPub))
	fPub, err := QueryPublishers(ctx, apiutil.QueryParams{Limit: big, Filter: regexFilter("name", "cntmk2")})
	assert.NoError(suite.T(), err)
	cPubF, err := CountPublishers(ctx, apiutil.QueryParams{Limit: big, Filter: regexFilter("name", "cntmk2")})
	assertCount("publishers name~cntmk2", cPubF, err, len(fPub))

	seedStu := func(n string) { _, e := AddStudio(ctx, &vo.StudioVO{Name: n}); assert.NoError(suite.T(), e) }
	seedStu("Cntmk3 One")
	seedStu("Other Studio")
	allStu, err := QueryStudios(ctx, apiutil.QueryParams{Limit: big})
	assert.NoError(suite.T(), err)
	cStu, err := CountStudios(ctx, apiutil.QueryParams{Limit: big})
	assertCount("studios unfiltered", cStu, err, len(allStu))
	fStu, err := QueryStudios(ctx, apiutil.QueryParams{Limit: big, Filter: regexFilter("name", "cntmk3")})
	assert.NoError(suite.T(), err)
	cStuF, err := CountStudios(ctx, apiutil.QueryParams{Limit: big, Filter: regexFilter("name", "cntmk3")})
	assertCount("studios name~cntmk3", cStuF, err, len(fStu))

	seedPer := func(n string) { _, e := AddPerson(ctx, &vo.PersonVO{Name: n}); assert.NoError(suite.T(), e) }
	seedPer("Cntmk4 One")
	seedPer("Nobody")
	allPer, err := QueryPersons(ctx, apiutil.QueryParams{Limit: big})
	assert.NoError(suite.T(), err)
	cPer, err := CountPersons(ctx, apiutil.QueryParams{Limit: big})
	assertCount("persons unfiltered", cPer, err, len(allPer))
	fPer, err := QueryPersons(ctx, apiutil.QueryParams{Limit: big, Filter: regexFilter("name", "cntmk4")})
	assert.NoError(suite.T(), err)
	cPerF, err := CountPersons(ctx, apiutil.QueryParams{Limit: big, Filter: regexFilter("name", "cntmk4")})
	assertCount("persons name~cntmk4", cPerF, err, len(fPer))

	seedLic := func(t string) { _, e := AddLicense(ctx, &vo.LicenseVO{Title: t}); assert.NoError(suite.T(), e) }
	seedLic("Cntmk5 One")
	seedLic("Plain License")
	allLic, err := QueryLicenses(ctx, apiutil.QueryParams{Limit: big})
	assert.NoError(suite.T(), err)
	cLic, err := CountLicenses(ctx, apiutil.QueryParams{Limit: big})
	assertCount("licenses unfiltered", cLic, err, len(allLic))
	fLic, err := QueryLicenses(ctx, apiutil.QueryParams{Limit: big, Filter: regexFilter("title", "cntmk5")})
	assert.NoError(suite.T(), err)
	cLicF, err := CountLicenses(ctx, apiutil.QueryParams{Limit: big, Filter: regexFilter("title", "cntmk5")})
	assertCount("licenses title~cntmk5", cLicF, err, len(fLic))
}

// 3b addendum: `sort=-field` sorts descending. go.jtlabs.io/query keeps the "-" and
// api-core.go hardcodes order 1, so normalizeSort has to turn {"-name": 1} into {"name": -1}.
func (suite *QueryPushdownTestSuite) TestDescendingSortByPrefixedField() {
	ctx := suite.T().Context()
	mk := fmt.Sprintf("srt%d", time.Now().UnixNano())

	for _, n := range []string{mk + " Charlie", mk + " Alpha", mk + " Bravo"} {
		_, err := AddPublisher(ctx, &vo.PublisherVO{Name: n})
		assert.NoError(suite.T(), err)
	}
	descParams := apiutil.QueryParams{
		Limit:  100,
		Sort:   []apiutil.Sort{{Field: "-name", Order: 1}}, // exactly what GetQueryParams yields for sort=-name
		Filter: regexFilter("name", mk),
	}
	rows, err := QueryPublishers(ctx, descParams)
	assert.NoError(suite.T(), err)
	got := make([]string, len(rows))
	for i, r := range rows {
		got[i] = r.Name
	}
	assert.Equal(suite.T(), []string{mk + " Charlie", mk + " Bravo", mk + " Alpha"}, got)

	// Ascending (plain sort=name) still works.
	ascParams := descParams
	ascParams.Sort = []apiutil.Sort{{Field: "name", Order: 1}}
	rows, err = QueryPublishers(ctx, ascParams)
	assert.NoError(suite.T(), err)
	for i, r := range rows {
		got[i] = r.Name
	}
	assert.Equal(suite.T(), []string{mk + " Alpha", mk + " Bravo", mk + " Charlie"}, got)
}

func (suite *QueryPushdownTestSuite) TestDescendingSortVolumesByPrefixedTitle() {
	ctx := suite.T().Context()
	mk := fmt.Sprintf("vsrt%d", time.Now().UnixNano())
	for _, t := range []string{mk + " C", mk + " A", mk + " B"} {
		_, err := AddVolume(ctx, &vo.VolumeVO{Title: t, Description: "x"})
		assert.NoError(suite.T(), err)
	}
	rows, err := QueryVolumes(ctx, apiutil.QueryParams{
		Limit:  100,
		Sort:   []apiutil.Sort{{Field: "-title", Order: 1}},
		Filter: []apiutil.Filter{{Field: "q", Value: []string{mk}}},
	})
	assert.NoError(suite.T(), err)
	got := make([]string, len(rows))
	for i, r := range rows {
		got[i] = r.Title
	}
	assert.Equal(suite.T(), []string{mk + " C", mk + " B", mk + " A"}, got)
}

func TestQueryPushdownTestSuite(t *testing.T) {
	suite.Run(t, new(QueryPushdownTestSuite))
}

// Metas are loaded as one batch per page; each row must still pair with its own record's meta,
// and a soft-deleted record must stay out of the page.
func (suite *QueryPushdownTestSuite) TestQueryPublishersPairsEachRowWithItsOwnMeta() {
	ctx := suite.T().Context()
	mk := fmt.Sprintf("bm%d", time.Now().UnixNano())
	ids := map[string]string{}
	for _, n := range []string{mk + " Alpha", mk + " Bravo", mk + " Charlie"} {
		id, err := AddPublisher(ctx, &vo.PublisherVO{Name: n})
		assert.NoError(suite.T(), err)
		ids[n] = *id
	}
	assert.NoError(suite.T(), SoftDeletePublisher(ctx, ids[mk+" Bravo"], "tester"))

	results, err := QueryPublishers(ctx, apiutil.QueryParams{Limit: 200, Filter: regexFilter("name", mk)})

	assert.NoError(suite.T(), err)
	got := map[string]string{}
	for _, r := range results {
		got[r.Name] = r.ID
	}
	assert.Equal(suite.T(), map[string]string{mk + " Alpha": ids[mk+" Alpha"], mk + " Charlie": ids[mk+" Charlie"]}, got)
}

func (suite *QueryPushdownTestSuite) TestQueryVolumesPairsEachRowWithItsOwnMeta() {
	ctx := suite.T().Context()
	mk := fmt.Sprintf("bv%d", time.Now().UnixNano())
	ids := map[string]string{}
	for _, n := range []string{mk + " One", mk + " Two", mk + " Three"} {
		id, err := AddVolume(ctx, &vo.VolumeVO{Title: n})
		assert.NoError(suite.T(), err)
		ids[n] = *id
	}
	assert.NoError(suite.T(), SoftDeleteVolume(ctx, ids[mk+" Two"], "tester"))

	results, err := QueryVolumes(ctx, apiutil.QueryParams{Limit: 200, Filter: []apiutil.Filter{{Field: "q", Value: []string{mk}}}})

	assert.NoError(suite.T(), err)
	got := map[string]string{}
	for _, r := range results {
		got[r.Title] = r.ID
	}
	assert.Equal(suite.T(), map[string]string{mk + " One": ids[mk+" One"], mk + " Three": ids[mk+" Three"]}, got)
}

// countFinds runs fn against a client that counts the find commands it sends, so the count is
// this test's alone and needs no server privileges.
func (suite *QueryPushdownTestSuite) countFinds(fn func()) int64 {
	var finds atomic.Int64
	monitor := &event.CommandMonitor{Started: func(_ context.Context, e *event.CommandStartedEvent) {
		if e.CommandName == "find" {
			finds.Add(1)
		}
	}}
	client, err := mongo.Connect(suite.T().Context(), options.Client().ApplyURI(os.Getenv("TEST_DB_URI")).SetMonitor(monitor))
	if !assert.NoError(suite.T(), err) {
		return 0
	}
	original := database.Db
	database.Db = client.Database(original.Name())
	defer func() {
		database.Db = original
		_ = client.Disconnect(context.Background())
	}()
	fn()
	return finds.Load()
}

// A list page costs the same number of queries whatever its size: metas load in one batch, not
// one per row.
func (suite *QueryPushdownTestSuite) TestListQueryCountDoesNotGrowWithPageSize() {
	ctx := suite.T().Context()
	mk := fmt.Sprintf("qc%d", time.Now().UnixNano())
	for i := 0; i < 30; i++ {
		_, err := AddPublisher(ctx, &vo.PublisherVO{Name: fmt.Sprintf("%s %02d", mk, i)})
		assert.NoError(suite.T(), err)
		_, err = AddVolume(ctx, &vo.VolumeVO{Title: fmt.Sprintf("%s %02d", mk, i)})
		assert.NoError(suite.T(), err)
	}
	queriesFor := func(list func(limit int) (int, error), limit int) int64 {
		return suite.countFinds(func() {
			rows, err := list(limit)
			assert.NoError(suite.T(), err)
			assert.Equal(suite.T(), limit, rows)
		})
	}
	publishers := func(limit int) (int, error) {
		rows, err := QueryPublishers(ctx, apiutil.QueryParams{Limit: limit, Filter: regexFilter("name", mk)})
		return len(rows), err
	}
	volumes := func(limit int) (int, error) {
		rows, err := QueryVolumes(ctx, apiutil.QueryParams{Limit: limit, Filter: []apiutil.Filter{{Field: "q", Value: []string{mk}}}})
		return len(rows), err
	}

	assert.Equal(suite.T(), queriesFor(publishers, 3), queriesFor(publishers, 30), "publishers")
	assert.Equal(suite.T(), queriesFor(volumes, 3), queriesFor(volumes, 30), "volumes")
}

// Resolving each contribution's person and volume takes a fixed number of queries per page, and
// every row still carries its own person and volume.
func (suite *QueryPushdownTestSuite) TestContributionQueryCountDoesNotGrowWithPageSize() {
	ctx := suite.T().Context()
	mk := fmt.Sprintf("qk%d", time.Now().UnixNano())
	volumeWith := func(title string, credits int) string {
		volume, err := AddVolume(ctx, &vo.VolumeVO{Title: mk + " " + title})
		assert.NoError(suite.T(), err)
		for i := 0; i < credits; i++ {
			person, err := AddPerson(ctx, &vo.PersonVO{Name: fmt.Sprintf("%s %s %02d", mk, title, i)})
			assert.NoError(suite.T(), err)
			_, err = AddContribution(ctx, *person, *volume, "Author", "tester")
			assert.NoError(suite.T(), err)
		}
		return *volume
	}
	small, large := volumeWith("small", 3), volumeWith("large", 30)
	queriesFor := func(volumeID string, want int) int64 {
		return suite.countFinds(func() {
			rows, err := QueryContributionsByVolume(ctx, volumeID)
			assert.NoError(suite.T(), err)
			assert.Len(suite.T(), rows, want)
			for _, row := range rows {
				if assert.NotNil(suite.T(), row.Person) && assert.NotNil(suite.T(), row.Volume) {
					assert.Equal(suite.T(), volumeID, row.Volume.ID)
					assert.Contains(suite.T(), row.Person.Name, mk)
				}
			}
		})
	}

	assert.Equal(suite.T(), queriesFor(small, 3), queriesFor(large, 30))
}

// A volume list page loads its publishers, studios and licenses in a fixed number of queries
// however many volumes it has, and each volume still gets its own.
func (suite *QueryPushdownTestSuite) TestVolumeListQueryCountDoesNotGrowWithPageSize() {
	ctx := suite.T().Context()
	mk := fmt.Sprintf("vr%d", time.Now().UnixNano())
	publisher, err := AddPublisher(ctx, &vo.PublisherVO{Name: mk + " Press"})
	assert.NoError(suite.T(), err)
	studio, err := AddStudio(ctx, &vo.StudioVO{Name: mk + " Studio"})
	assert.NoError(suite.T(), err)
	license, err := AddLicense(ctx, &vo.LicenseVO{Title: mk + " License"})
	assert.NoError(suite.T(), err)
	for i := 0; i < 30; i++ {
		_, err := AddVolume(ctx, &vo.VolumeVO{
			Title:      fmt.Sprintf("%s %02d", mk, i),
			Publishers: []*vo.PublisherVO{{ID: *publisher}},
			Studios:    []*vo.StudioVO{{ID: *studio}},
			Licenses:   []*vo.LicenseVO{{ID: *license}},
		})
		assert.NoError(suite.T(), err)
	}
	queriesFor := func(limit int) int64 {
		return suite.countFinds(func() {
			rows, err := QueryVolumes(ctx, apiutil.QueryParams{Limit: limit, Filter: []apiutil.Filter{{Field: "q", Value: []string{mk}}}})
			assert.NoError(suite.T(), err)
			assert.Len(suite.T(), rows, limit)
			for _, row := range rows {
				if assert.Len(suite.T(), row.Publishers, 1) && assert.Len(suite.T(), row.Studios, 1) && assert.Len(suite.T(), row.Licenses, 1) {
					assert.Equal(suite.T(), *publisher, row.Publishers[0].ID)
					assert.Equal(suite.T(), *studio, row.Studios[0].ID)
					assert.Equal(suite.T(), *license, row.Licenses[0].ID)
				}
			}
		})
	}

	assert.Equal(suite.T(), queriesFor(3), queriesFor(30))
}

// GetVolume (one record) and QueryVolumes (a page) assemble volumes by different paths; they must
// agree, including link order and the omission of a link to a record that isn't published.
func (suite *QueryPushdownTestSuite) TestGetVolumeAndQueryVolumesAgree() {
	ctx := suite.T().Context()
	mk := fmt.Sprintf("pr%d", time.Now().UnixNano())
	first, err := AddPublisher(ctx, &vo.PublisherVO{Name: mk + " First Press"})
	assert.NoError(suite.T(), err)
	second, err := AddPublisher(ctx, &vo.PublisherVO{Name: mk + " Second Press"})
	assert.NoError(suite.T(), err)
	unpublished, err := AddPendingPublisher(ctx, &vo.PublisherVO{Name: mk + " Pending Press"}, "auth0|parity-owner")
	assert.NoError(suite.T(), err)
	studio, err := AddStudio(ctx, &vo.StudioVO{Name: mk + " Studio"})
	assert.NoError(suite.T(), err)
	license, err := AddLicense(ctx, &vo.LicenseVO{Title: mk + " License"})
	assert.NoError(suite.T(), err)
	id, err := AddVolume(ctx, &vo.VolumeVO{
		Title:      mk + " Volume",
		Publishers: []*vo.PublisherVO{{ID: *second}, {ID: *unpublished}, {ID: *first}},
		Studios:    []*vo.StudioVO{{ID: *studio}},
		Licenses:   []*vo.LicenseVO{{ID: *license}},
	})
	assert.NoError(suite.T(), err)

	single, err := GetVolume(ctx, *id)
	assert.NoError(suite.T(), err)
	page, err := QueryVolumes(ctx, apiutil.QueryParams{Limit: 10, Filter: []apiutil.Filter{{Field: "q", Value: []string{mk}}}})
	assert.NoError(suite.T(), err)

	if assert.Len(suite.T(), page, 1) && assert.NotNil(suite.T(), single) {
		assert.Equal(suite.T(), single, page[0])
		var order []string
		for _, p := range page[0].Publishers {
			order = append(order, p.ID)
		}
		assert.Equal(suite.T(), []string{*second, *first}, order, "link order kept, unpublished link left out")
	}
}

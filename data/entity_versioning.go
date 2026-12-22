package data

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	apiutil "github.com/sweetrpg/api-core.go/util"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/common.go/logging"
	modelcore "github.com/sweetrpg/model-core.go/models"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// searchTermField is the reserved filter key for a multi-field substring search. A
// params.Filter entry with this Field is expanded to a case-insensitive $or across the
// entity's search fields (see design.md's "Multi-field substring search" decision) rather than
// passed through to ConvertQueryParams as a literal field match.
const searchTermField = "q"

// extractSearchTerm pulls a searchTermField filter out of params (returning its first value and
// a copy of params with that entry removed), so "q" never reaches ConvertQueryParams as a
// literal field. The returned QueryParams shares no backing array with the caller's.
func extractSearchTerm(params apiutil.QueryParams) (string, apiutil.QueryParams) {
	var term string
	kept := make([]apiutil.Filter, 0, len(params.Filter))
	for _, f := range params.Filter {
		if f.Field == searchTermField {
			if len(f.Value) > 0 {
				term = f.Value[0]
			}
			continue
		}
		kept = append(kept, f)
	}
	params.Filter = kept
	return term, params
}

// normalizeSort rewrites a ConvertQueryParams sort doc so the `sort=-field` descending form
// works. go.jtlabs.io/query keeps the leading "-" in the field name ("-name"), and
// api-core.go's GetQueryParams hardcodes every sort Order to 1 (ascending) - so "-name" arrives
// here as {"-name": 1}. Turn a "-" prefix into a real descending sort: {"name": -1}.
func normalizeSort(sortOrder bson.D) bson.D {
	if len(sortOrder) == 0 {
		return sortOrder
	}
	out := make(bson.D, len(sortOrder))
	for i, e := range sortOrder {
		if field, found := strings.CutPrefix(e.Key, "-"); found {
			out[i] = bson.E{Key: field, Value: -1}
		} else {
			out[i] = e
		}
	}
	return out
}

// appendSearchOr adds a case-insensitive "contains" $or across fields for a non-empty term.
// Each clause is the same { $regex, $options: "i" } shape api-core.go's contains operator
// produces, so a per-field filter[x][contains]=y and a multi-field q stay consistent - including
// regexp.QuoteMeta on the term, so it matches literally and a crafted value can't drive
// catastrophic $regex backtracking on the database.
func appendSearchOr(filter bson.D, term string, fields []string) bson.D {
	if term == "" || len(fields) == 0 {
		return filter
	}
	pattern := regexp.QuoteMeta(term)
	or := make(bson.A, 0, len(fields))
	for _, f := range fields {
		or = append(or, bson.D{{Key: f, Value: bson.D{{Key: "$regex", Value: pattern}, {Key: "$options", Value: "i"}}}})
	}
	return append(filter, bson.E{Key: "$or", Value: or})
}

// parseWebsite best-effort parses a VO's plain-string website into the url.URL the models layer
// still stores (Mongo bson round-trips url.URL fine - only the JSON:API wire format needed the
// plain-string fix). An unparseable or empty string yields the zero value, matching the
// server-layer field accessors' same silent-skip-on-parse-error behavior.
func parseWebsite(s string) url.URL {
	if u, err := url.Parse(s); err == nil && u != nil {
		return *u
	}
	return url.URL{}
}

// entityFieldAccessor reads/writes one substantive field on a version record - the version-model
// counterpart of server/entity_patch.go's entityFieldAccessor, used here for the accept-selected
// diff/apply logic instead of a live-record patch.
type entityFieldAccessor[T any] struct {
	get func(*T) any
	set func(*T, any)
}

// entityVersioningConfig wires the generic meta+version engine below (shared across publisher,
// studio, person, license, and system - the same meta-record+version-record model volume.go/
// volume_versioning.go implement bespoke, predating this shared type) to one entity type's
// collections and field accessors. See design.md's "share a generic version-store engine"
// decision - this avoids reimplementing the version lifecycle five times. Volume itself is not
// migrated onto this engine - its bespoke implementation is already shipped and tested, and it
// alone needs staged-asset handling this generic engine doesn't support.
type entityVersioningConfig[T any] struct {
	metaCollection    string
	versionCollection string
	typeName          string // for error messages, e.g. "publisher"
	lifecycle         func(*T) *models.VersionLifecycle
	setID             func(*T, string)
	setRecordID       func(*T, string)
	setVersion        func(*T, int)
	// recordID/displayName back the landing-page summary's per-type stats() query (catalog-
	// landing-page-summary) - the only two fields that query needs beyond what lifecycle()
	// already exposes (State, SubmittedAt).
	recordID    func(*T) string
	displayName func(*T) string
	// searchFields are the version-document bson fields a browse-page substring search covers,
	// in preference order. searchFields[0] is also this entity's default list sort. A `q` filter
	// param ORs a case-insensitive contains match across all of them; each is also indexed
	// (ensureIndexes) so an exact or anchored filter on the same field stays cheap.
	searchFields []string
	// fields are the substantive fields a submission can change and a review can selectively
	// accept - everything on T except its version-lifecycle bookkeeping.
	fields map[string]entityFieldAccessor[T]
}

// metaVersion pairs a live version record with its non-deleted meta record - what query returns
// for each match so the caller can flatten both into the entity's VO.
type metaVersion[T any] struct {
	Meta    *models.EntityMeta
	Version *T
}

// query lists the current (live) version of every record matching params, excluding
// soft-deleted records. The filter (including the soft-deleted exclusion), sort, and page window
// all push down to the version collection, so a page is full and agrees with count. A `q`
// filter param becomes a case-insensitive $or across cfg.searchFields; with no explicit sort,
// results order by searchFields[0].
func (cfg entityVersioningConfig[T]) query(c context.Context, params apiutil.QueryParams) ([]metaVersion[T], error) {
	term, rest := extractSearchTerm(params)
	filter, sortOrder, projection := apiutil.ConvertQueryParams(rest)
	filter = appendSearchOr(filter, term, cfg.searchFields)
	filter = append(filter, bson.E{Key: "state", Value: string(models.VersionStateLive)})
	filter, err := excludeSoftDeleted(c, cfg.metaCollection, filter)
	if err != nil {
		return nil, err
	}
	sortOrder = normalizeSort(sortOrder)
	if len(sortOrder) == 0 && len(cfg.searchFields) > 0 {
		sortOrder = bson.D{{Key: cfg.searchFields[0], Value: 1}}
	}

	versions, err := database.Query[T](cfg.versionCollection, filter, sortOrder, projection, params.Start, params.Limit)
	if err != nil {
		return nil, err
	}

	ids := make(bson.A, len(versions))
	for i, v := range versions {
		ids[i] = cfg.recordID(v)
	}
	metas, err := cfg.getMetas(c, ids)
	if err != nil {
		return nil, err
	}

	out := make([]metaVersion[T], 0, len(versions))
	for _, v := range versions {
		meta := metas[cfg.recordID(v)]
		if meta == nil || meta.DeletedAt != nil {
			continue
		}
		out = append(out, metaVersion[T]{Meta: meta, Version: v})
	}
	return out, nil
}

// count returns how many live, non-soft-deleted records match params' filter - the same `q` $or
// expansion over cfg.searchFields, `filter[...][contains]` clauses, and soft-deleted exclusion
// query() applies - via a driver CountDocuments. No documents, no sort, no page window. Backs
// catalog-api's list-response `meta.total`.
func (cfg entityVersioningConfig[T]) count(c context.Context, params apiutil.QueryParams) (int64, error) {
	term, rest := extractSearchTerm(params)
	filter, _, _ := apiutil.ConvertQueryParams(rest)
	filter = appendSearchOr(filter, term, cfg.searchFields)
	filter = append(filter, bson.E{Key: "state", Value: string(models.VersionStateLive)})
	filter, err := excludeSoftDeleted(c, cfg.metaCollection, filter)
	if err != nil {
		return 0, err
	}
	return database.Db.Collection(cfg.versionCollection).CountDocuments(c, filter)
}

// TypeStats is one entity type's catalog-landing-page-summary card: a live-record count plus
// the single most recently submitted live record, or zero-value/nil fields if the type has no
// live records yet (see spec's "degrades gracefully for an empty entity type" requirement).
type TypeStats struct {
	Count          int
	LastUpdated    *time.Time
	MostRecentID   string
	MostRecentName string
}

// stats computes a TypeStats over cfg's live, non-soft-deleted records: a driver-level
// CountDocuments plus the most recently created record (meta created_at, descending, limit 1) -
// "most recent" is the last record added, not the last one edited. See newestRecordStats.
func (cfg entityVersioningConfig[T]) stats(c context.Context) (*TypeStats, error) {
	return newestRecordStats(c, cfg.metaCollection, cfg.versionCollection, cfg.typeName, func(v *T) (time.Time, string, string) {
		return cfg.lifecycle(v).SubmittedAt, cfg.recordID(v), cfg.displayName(v)
	})
}

func (cfg entityVersioningConfig[T]) ensureIndexes(c context.Context) error {
	_, err := database.Db.Collection(cfg.versionCollection).Indexes().CreateOne(c, mongo.IndexModel{
		Keys:    bson.D{{Key: "record_id", Value: 1}, {Key: "version", Value: 1}},
		Options: options.Index().SetUnique(true),
	})
	if err != nil {
		return fmt.Errorf("%s: create record_id+version index: %w", cfg.typeName, err)
	}
	_, err = database.Db.Collection(cfg.versionCollection).Indexes().CreateOne(c, mongo.IndexModel{
		Keys: bson.D{{Key: "record_id", Value: 1}, {Key: "state", Value: 1}},
	})
	if err != nil {
		return fmt.Errorf("%s: create record_id+state index: %w", cfg.typeName, err)
	}
	// Backs stats()'s count (state-only equality) and most-recent (state equality + submitted_at
	// sort) queries - neither can use the record_id-leading index above, since neither filters on
	// record_id.
	_, err = database.Db.Collection(cfg.versionCollection).Indexes().CreateOne(c, mongo.IndexModel{
		Keys: bson.D{{Key: "state", Value: 1}, {Key: "submitted_at", Value: -1}},
	})
	if err != nil {
		return fmt.Errorf("%s: create state+submitted_at index: %w", cfg.typeName, err)
	}
	// Backs stats()'s newest-record lookup and the soft-deleted-id scan on the meta collection.
	if _, err := database.Db.Collection(cfg.metaCollection).Indexes().CreateOne(c, mongo.IndexModel{
		Keys: bson.D{{Key: "deleted_at", Value: 1}, {Key: "created_at", Value: -1}},
	}); err != nil {
		return fmt.Errorf("%s: create meta deleted_at+created_at index: %w", cfg.typeName, err)
	}
	// One index per search field so an exact/anchored filter (or the default searchFields[0]
	// sort) on it is index-backed. An unanchored contains $regex can't use these efficiently -
	// tracked as a follow-up (design.md's "Index every field a contains filter can target").
	for _, field := range cfg.searchFields {
		if _, err := database.Db.Collection(cfg.versionCollection).Indexes().CreateOne(c, mongo.IndexModel{
			Keys: bson.D{{Key: field, Value: 1}},
		}); err != nil {
			return fmt.Errorf("%s: create %s index: %w", cfg.typeName, field, err)
		}
	}
	return cfg.ensureNameMatchIndex(c)
}

func (cfg entityVersioningConfig[T]) getMeta(c context.Context, id string) (*models.EntityMeta, error) {
	results, err := database.Query[models.EntityMeta](cfg.metaCollection, bson.D{{Key: "_id", Value: id}}, nil, nil, 0, 1)
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, nil
	}
	return results[0], nil
}

// getMetas loads the meta records for ids in one query, keyed by ID. A list page would otherwise
// pay one database round trip per row.
func (cfg entityVersioningConfig[T]) getMetas(c context.Context, ids bson.A) (map[string]*models.EntityMeta, error) {
	out := make(map[string]*models.EntityMeta, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	results, err := database.Query[models.EntityMeta](cfg.metaCollection, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}}, nil, nil, 0, 0)
	if err != nil {
		return nil, err
	}
	for _, m := range results {
		out[m.ID] = m
	}
	return out, nil
}

// getPublished loads each id's meta and current version in two queries, keyed by ID. Ids that
// are missing or not yet published are left out.
func (cfg entityVersioningConfig[T]) getPublished(c context.Context, ids []string) (map[string]metaVersion[T], error) {
	out := make(map[string]metaVersion[T], len(ids))
	metas, err := cfg.getMetas(c, distinctIDs(ids))
	if err != nil {
		return nil, err
	}
	var pairs bson.A
	for id, meta := range metas {
		if isPublished(meta.CurrentVersion) {
			pairs = append(pairs, bson.D{{Key: "record_id", Value: id}, {Key: "version", Value: meta.CurrentVersion}})
		}
	}
	if len(pairs) == 0 {
		return out, nil
	}
	versions, err := database.Query[T](cfg.versionCollection, bson.D{{Key: "$or", Value: pairs}}, nil, nil, 0, 0)
	if err != nil {
		return nil, err
	}
	for _, v := range versions {
		id := cfg.recordID(v)
		out[id] = metaVersion[T]{Meta: metas[id], Version: v}
	}
	for _, pair := range pairs {
		if id := pair.(bson.D)[0].Value.(string); out[id].Version == nil {
			logging.Logger.Error(fmt.Sprintf("%s %s: meta points at missing current version %v", cfg.typeName, id, pair.(bson.D)[1].Value))
		}
	}
	return out, nil
}

// distinctIDs returns ids without duplicates or blanks, as a bson array for an $in filter.
func distinctIDs(ids []string) bson.A {
	seen := make(map[string]bool, len(ids))
	out := make(bson.A, 0, len(ids))
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (cfg entityVersioningConfig[T]) getVersion(c context.Context, recordID string, version int) (*T, error) {
	filter := bson.D{{Key: "record_id", Value: recordID}, {Key: "version", Value: version}}
	results, err := database.Query[T](cfg.versionCollection, filter, nil, nil, 0, 1)
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, nil
	}
	return results[0], nil
}

// readVersions is the caller-scoped query behind every public version read.
func (cfg entityVersioningConfig[T]) readVersions(c context.Context, filter bson.D, reader VersionReader, limit int) ([]*T, error) {
	sortOrder := bson.D{{Key: "version", Value: -1}}
	return database.Query[T](cfg.versionCollection, reader.scope(filter), sortOrder, nil, 0, limit)
}

func (cfg entityVersioningConfig[T]) setVersionState(c context.Context, recordID string, version int, fields bson.D) error {
	filter := bson.D{{Key: "record_id", Value: recordID}, {Key: "version", Value: version}}
	_, err := database.Db.Collection(cfg.versionCollection).UpdateOne(c, filter, bson.D{{Key: "$set", Value: fields}})
	return err
}

func (cfg entityVersioningConfig[T]) archiveVersion(c context.Context, recordID string, version int) error {
	return cfg.setVersionState(c, recordID, version, bson.D{{Key: "state", Value: string(models.VersionStateArchived)}})
}

func (cfg entityVersioningConfig[T]) setMetaCurrentVersion(c context.Context, recordID string, version int, actingUserID string) error {
	_, err := database.Db.Collection(cfg.metaCollection).UpdateOne(
		c,
		bson.D{{Key: "_id", Value: recordID}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "current_version", Value: version},
			{Key: "updated_at", Value: time.Now()},
			{Key: "updated_by", Value: actingUserID},
		}}},
	)
	return err
}

func (cfg entityVersioningConfig[T]) fieldValue(v *T, field string) any {
	accessor, ok := cfg.fields[field]
	if !ok {
		return nil
	}
	return accessor.get(v)
}

func (cfg entityVersioningConfig[T]) setFieldValue(v *T, field string, value any) {
	if accessor, ok := cfg.fields[field]; ok {
		accessor.set(v, value)
	}
}

func (cfg entityVersioningConfig[T]) changedFields(submitted, base *T) []string {
	var changed []string
	for field := range cfg.fields {
		if !reflect.DeepEqual(cfg.fieldValue(submitted, field), cfg.fieldValue(base, field)) {
			changed = append(changed, field)
		}
	}
	sort.Strings(changed)
	return changed
}

// addEntity creates a record's meta record and its first (live) version. entity must already
// carry its substantive field values; addEntity sets id/record_id/version/lifecycle fields.
func (cfg entityVersioningConfig[T]) addEntity(c context.Context, entity *T, createdBy string) (*string, error) {
	now := time.Now()
	metaID := primitive.NewObjectID().Hex()
	meta := models.EntityMeta{
		ID: metaID, CurrentVersion: 1,
		CreatedAt: now, CreatedBy: createdBy, UpdatedAt: now, UpdatedBy: createdBy,
	}
	if _, err := database.Insert[models.EntityMeta](cfg.metaCollection, meta); err != nil {
		return nil, err
	}

	cfg.setID(entity, primitive.NewObjectID().Hex())
	cfg.setRecordID(entity, metaID)
	cfg.setVersion(entity, 1)
	lc := cfg.lifecycle(entity)
	lc.State = models.VersionStateLive
	lc.BaseVersion = nil
	lc.SubmittedBy = createdBy
	lc.SubmittedByName = submitterNameFor(c, createdBy)
	lc.SubmittedAt = now

	if _, err := database.Insert[T](cfg.versionCollection, *entity); err != nil {
		return nil, err
	}
	return &metaID, nil
}

// createVersion creates a new version for an existing record - editor/admin: state Live, goes
// current immediately and archives the previous current version; submitter: state Submitted,
// current pointer untouched. entity must already carry its desired substantive field values.
func (cfg entityVersioningConfig[T]) createVersion(c context.Context, id string, entity *T, state models.VersionState, submittedBy string) (*T, error) {
	return cfg.createVersionWithSubmission(c, id, entity, state, submittedBy, time.Now())
}

// createVersionWithSubmission is createVersion with a caller-supplied submittedAt instead of
// always stamping "now" - used by migration, which preserves a migrated proposal's original
// submission time rather than the time of the migration run itself.
func (cfg entityVersioningConfig[T]) createVersionWithSubmission(c context.Context, id string, entity *T, state models.VersionState, submittedBy string, submittedAt time.Time) (*T, error) {
	meta, err := cfg.getMeta(c, id)
	if err != nil {
		return nil, err
	}
	if meta == nil {
		return nil, nil
	}

	nextVersion, err := cfg.nextVersionNumber(c, id)
	if err != nil {
		return nil, err
	}

	baseVersion := meta.CurrentVersion
	cfg.setID(entity, primitive.NewObjectID().Hex())
	cfg.setRecordID(entity, id)
	cfg.setVersion(entity, nextVersion)
	lc := cfg.lifecycle(entity)
	lc.State = state
	lc.BaseVersion = &baseVersion
	lc.SubmittedBy = submittedBy
	lc.SubmittedByName = submitterNameFor(c, submittedBy)
	lc.SubmittedAt = submittedAt
	lc.SubmissionID = ""
	if state == models.VersionStateSubmitted {
		lc.SubmissionID = submissionIDFor(c)
	}

	if _, err := database.Insert[T](cfg.versionCollection, *entity); err != nil {
		return nil, err
	}

	if state == models.VersionStateLive {
		if err := cfg.archiveVersion(c, id, meta.CurrentVersion); err != nil {
			return nil, err
		}
		if err := cfg.setMetaCurrentVersion(c, id, nextVersion, submittedBy); err != nil {
			return nil, err
		}
	}

	return entity, nil
}

// nextVersionNumber returns the next sequential version number for a record - 1 if it has none yet.
func (cfg entityVersioningConfig[T]) nextVersionNumber(c context.Context, recordID string) (int, error) {
	filter := bson.D{{Key: "record_id", Value: recordID}}
	sortOrder := bson.D{{Key: "version", Value: -1}}
	results, err := database.Query[T](cfg.versionCollection, filter, sortOrder, nil, 0, 1)
	if err != nil {
		return 0, err
	}
	if len(results) == 0 {
		return 1, nil
	}
	return cfg.versionOf(results[0]) + 1, nil
}

func (cfg entityVersioningConfig[T]) versionOf(v *T) int {
	// Version is always the second config-set field; read it back via the fields the caller
	// already exposed through setVersion's counterpart is unnecessary - version numbers are
	// looked up via the raw bson document's own "version" key by the query filter/sort, so a
	// dedicated getter is simplest here.
	rv := reflect.ValueOf(v).Elem().FieldByName("Version")
	return int(rv.Int())
}

// acceptVersion reviews a submitted version - see AcceptVolumeVersion's doc comment for the full
// accept-all/accept-selected/conflict semantics this mirrors exactly, minus staged-asset handling.
func (cfg entityVersioningConfig[T]) acceptVersion(c context.Context, id string, version int, selectedFields []string, reviewedBy string, reviewNote *string) (*T, []string, error) {
	release, err := claimForReview(c, cfg.versionCollection, id, version, reviewedBy)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	submitted, err := cfg.getVersion(c, id, version)
	if err != nil {
		return nil, nil, err
	}
	if submitted == nil {
		return nil, nil, fmt.Errorf("%s %s: version %d not found", cfg.typeName, id, version)
	}
	submittedLC := cfg.lifecycle(submitted)
	if submittedLC.BaseVersion == nil {
		return cfg.acceptFirstPublication(c, id, version, submitted, selectedFields, reviewedBy, reviewNote)
	}
	if submittedLC.State != models.VersionStateSubmitted {
		return nil, nil, fmt.Errorf("%s %s: version %d is not submitted (state: %s)", cfg.typeName, id, version, submittedLC.State)
	}

	meta, err := cfg.getMeta(c, id)
	if err != nil {
		return nil, nil, err
	}
	if meta == nil {
		return nil, nil, fmt.Errorf("%s %s: meta record not found", cfg.typeName, id)
	}

	current, err := cfg.getVersion(c, id, meta.CurrentVersion)
	if err != nil {
		return nil, nil, err
	}
	if current == nil {
		return nil, nil, fmt.Errorf("%s %s: current version %d not found", cfg.typeName, id, meta.CurrentVersion)
	}

	now := time.Now()

	if selectedFields == nil && *submittedLC.BaseVersion == meta.CurrentVersion {
		if len(cfg.changedFields(submitted, current)) == 0 {
			return nil, nil, ErrNoChangesAccepted
		}
		if err := cfg.archiveVersion(c, id, meta.CurrentVersion); err != nil {
			return nil, nil, err
		}
		submittedLC.State = models.VersionStateLive
		submittedLC.ReviewedBy = &reviewedBy
		submittedLC.ReviewedAt = &now
		submittedLC.ReviewNote = reviewNote
		if err := cfg.setVersionState(c, id, version, bson.D{
			{Key: "state", Value: string(models.VersionStateLive)},
			{Key: "reviewed_by", Value: reviewedBy},
			{Key: "reviewed_at", Value: now},
			{Key: "review_note", Value: reviewNote},
		}); err != nil {
			return nil, nil, err
		}
		if err := cfg.setMetaCurrentVersion(c, id, version, reviewedBy); err != nil {
			return nil, nil, err
		}
		return submitted, nil, nil
	}

	baseVersion, err := cfg.getVersion(c, id, *submittedLC.BaseVersion)
	if err != nil {
		return nil, nil, err
	}
	if baseVersion == nil {
		return nil, nil, fmt.Errorf("%s %s: base version %d not found", cfg.typeName, id, *submittedLC.BaseVersion)
	}

	changed := cfg.changedFields(submitted, baseVersion)
	target := changed
	if selectedFields != nil {
		selectedSet := make(map[string]bool, len(selectedFields))
		for _, f := range selectedFields {
			selectedSet[f] = true
		}
		var filtered []string
		for _, f := range changed {
			if selectedSet[f] {
				filtered = append(filtered, f)
			}
		}
		target = filtered
	}

	derived := *current
	var conflicts []string
	for _, field := range target {
		if !reflect.DeepEqual(cfg.fieldValue(current, field), cfg.fieldValue(baseVersion, field)) {
			conflicts = append(conflicts, field)
			continue
		}
		cfg.setFieldValue(&derived, field, cfg.fieldValue(submitted, field))
	}
	if len(cfg.changedFields(&derived, current)) == 0 {
		return nil, conflicts, ErrNoChangesAccepted
	}

	nextVersion, err := cfg.nextVersionNumber(c, id)
	if err != nil {
		return nil, nil, err
	}

	cfg.setID(&derived, primitive.NewObjectID().Hex())
	cfg.setRecordID(&derived, id)
	cfg.setVersion(&derived, nextVersion)
	derivedLC := cfg.lifecycle(&derived)
	derivedLC.State = models.VersionStateLive
	derivedLC.BaseVersion = &meta.CurrentVersion
	derivedLC.SubmittedBy = submittedLC.SubmittedBy
	derivedLC.SubmittedByName = submittedLC.SubmittedByName
	derivedLC.SubmittedAt = now
	derivedLC.ReviewedBy = &reviewedBy
	derivedLC.ReviewedAt = &now
	derivedLC.ReviewNote = reviewNote
	derivedLC.ResultingVersion = nil

	if _, err := database.Insert[T](cfg.versionCollection, derived); err != nil {
		return nil, nil, err
	}
	if err := cfg.archiveVersion(c, id, meta.CurrentVersion); err != nil {
		return nil, nil, err
	}
	if err := cfg.setMetaCurrentVersion(c, id, nextVersion, reviewedBy); err != nil {
		return nil, nil, err
	}
	if err := cfg.setVersionState(c, id, version, bson.D{
		{Key: "state", Value: string(models.VersionStatePartiallyAccepted)},
		{Key: "reviewed_by", Value: reviewedBy},
		{Key: "reviewed_at", Value: now},
		{Key: "review_note", Value: reviewNote},
		{Key: "resulting_version", Value: nextVersion},
	}); err != nil {
		return nil, nil, err
	}

	return &derived, conflicts, nil
}

// rejectVersion marks a submitted version rejected, with an optional note.
func (cfg entityVersioningConfig[T]) rejectVersion(c context.Context, id string, version int, reviewedBy string, reviewNote *string) error {
	release, err := claimForReview(c, cfg.versionCollection, id, version, reviewedBy)
	if err != nil {
		return err
	}
	defer release()
	submitted, err := cfg.getVersion(c, id, version)
	if err != nil {
		return err
	}
	if submitted == nil {
		return fmt.Errorf("%s %s: version %d not found", cfg.typeName, id, version)
	}
	if cfg.lifecycle(submitted).State != models.VersionStateSubmitted {
		return fmt.Errorf("%s %s: version %d is not submitted", cfg.typeName, id, version)
	}
	now := time.Now()
	return cfg.setVersionState(c, id, version, bson.D{
		{Key: "state", Value: string(models.VersionStateRejected)},
		{Key: "reviewed_by", Value: reviewedBy},
		{Key: "reviewed_at", Value: now},
		{Key: "review_note", Value: reviewNote},
	})
}

// retractVersion lets the original submitter withdraw their own pending submission.
func (cfg entityVersioningConfig[T]) retractVersion(c context.Context, id string, version int, submitterID string) (*T, error) {
	submitted, err := cfg.getVersion(c, id, version)
	if err != nil {
		return nil, err
	}
	// Ownership comes before state, so a refusal says nothing about someone else's version.
	if submitted == nil || !(VersionReader{UserID: submitterID}).owns(cfg.lifecycle(submitted).SubmittedBy) {
		return nil, fmt.Errorf("%s %s: version %d: %w", cfg.typeName, id, version, ErrVersionNotFound)
	}
	lc := cfg.lifecycle(submitted)
	if lc.State != models.VersionStateSubmitted {
		return nil, fmt.Errorf("%s %s: version %d is not submitted", cfg.typeName, id, version)
	}
	if err := withdrawUnclaimed(c, cfg.versionCollection, VersionRef{id, version}, submitterID); err != nil {
		if errors.Is(err, errNotClaimable) {
			return nil, fmt.Errorf("%s %s: version %d is not submitted", cfg.typeName, id, version)
		}
		return nil, err
	}
	lc.State = models.VersionStateWithdrawn
	return submitted, nil
}

// setCurrentVersion rolls a record back (or forward) to an arbitrary existing version.
func (cfg entityVersioningConfig[T]) setCurrentVersion(c context.Context, id string, version int, actingUserID string) (*T, error) {
	meta, err := cfg.getMeta(c, id)
	if err != nil {
		return nil, err
	}
	if meta == nil || !isPublished(meta.CurrentVersion) {
		return nil, nil
	}
	target, err := cfg.getVersion(c, id, version)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, fmt.Errorf("%s %s: version %d not found", cfg.typeName, id, version)
	}
	if version == meta.CurrentVersion {
		return target, nil
	}
	if err := cfg.archiveVersion(c, id, meta.CurrentVersion); err != nil {
		return nil, err
	}
	if err := cfg.setVersionState(c, id, version, bson.D{{Key: "state", Value: string(models.VersionStateLive)}}); err != nil {
		return nil, err
	}
	if err := cfg.setMetaCurrentVersion(c, id, version, actingUserID); err != nil {
		return nil, err
	}
	cfg.lifecycle(target).State = models.VersionStateLive
	return target, nil
}

// softDelete sets the meta record's deleted_at/deleted_by, hiding it from Query*/List* reads
// without touching version history. No-op fields on an already-deleted record are overwritten
// with the new deletion's stamp - matches restore's own idempotent behavior.
func (cfg entityVersioningConfig[T]) softDelete(c context.Context, id string, deletedBy string) error {
	now := time.Now()
	_, err := database.Db.Collection(cfg.metaCollection).UpdateOne(
		c,
		bson.D{{Key: "_id", Value: id}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "deleted_at", Value: now}, {Key: "deleted_by", Value: deletedBy},
			{Key: "updated_at", Value: now}, {Key: "updated_by", Value: deletedBy},
		}}},
	)
	return err
}

// restore clears the meta record's deleted_at/deleted_by, returning it to every normal read path.
func (cfg entityVersioningConfig[T]) restore(c context.Context, id string, restoredBy string) error {
	now := time.Now()
	_, err := database.Db.Collection(cfg.metaCollection).UpdateOne(
		c,
		bson.D{{Key: "_id", Value: id}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "deleted_at", Value: nil}, {Key: "deleted_by", Value: nil},
			{Key: "updated_at", Value: now}, {Key: "updated_by", Value: restoredBy},
		}}},
	)
	return err
}

// countSubmittedBySubmitter counts the slots a submitter holds; see CountOpenSubmissions.
func (cfg entityVersioningConfig[T]) countSubmittedBySubmitter(c context.Context, submittedBy string) (int64, error) {
	return countOpenSubmissions(c, cfg.versionCollection, submittedBy)
}

// migrationConfig wires the generic one-time backfill below (shared across publisher, studio,
// person, license, and system - see MigrateVolumes' doc comment for the bespoke original this
// mirrors) to one entity type's old flat collection and old/new model shapes.
type migrationConfig[Old any, New any] struct {
	oldCollection string
	versioning    entityVersioningConfig[New]
	id            func(*Old) string
	auditable     func(*Old) modelcore.Auditable
	toVersion     func(*Old) New // substantive fields only - lifecycle fields are set generically
}

// migrateEntity backfills every existing document in cfg.oldCollection (the pre-versioning flat
// model) into a meta record plus a single live version, per design.md's Migration Plan.
// Idempotent - a record that already has a meta record (recognized by the same ID) is left
// untouched, so this is safe to re-run after a partial failure.
func migrateEntity[Old any, New any](c context.Context, cfg migrationConfig[Old, New]) (int, error) {
	all, err := database.Query[Old](cfg.oldCollection, bson.D{}, nil, nil, 0, 0)
	if err != nil {
		return 0, fmt.Errorf("migrate %s: query existing documents: %w", cfg.oldCollection, err)
	}

	migrated := 0
	for _, old := range all {
		id := cfg.id(old)
		existing, err := cfg.versioning.getMeta(c, id)
		if err != nil {
			return migrated, err
		}
		if existing != nil {
			continue
		}

		aud := cfg.auditable(old)
		meta := models.EntityMeta{
			ID: id, CurrentVersion: 1,
			CreatedAt: aud.CreatedAt, CreatedBy: aud.CreatedBy,
			UpdatedAt: aud.UpdatedAt, UpdatedBy: aud.UpdatedBy,
			DeletedAt: aud.DeletedAt, DeletedBy: aud.DeletedBy,
		}
		if _, err := database.Insert[models.EntityMeta](cfg.versioning.metaCollection, meta); err != nil {
			return migrated, fmt.Errorf("migrate %s: insert meta for %s: %w", cfg.oldCollection, id, err)
		}

		version := cfg.toVersion(old)
		cfg.versioning.setID(&version, primitive.NewObjectID().Hex())
		cfg.versioning.setRecordID(&version, id)
		cfg.versioning.setVersion(&version, 1)
		lc := cfg.versioning.lifecycle(&version)
		lc.State = models.VersionStateLive
		lc.BaseVersion = nil
		lc.SubmittedBy = aud.UpdatedBy
		// Migrated records have no submitter name: it is a snapshot taken at submission, and
		// these predate it, so SubmittedByName stays empty on purpose.
		lc.SubmittedAt = aud.UpdatedAt
		if _, err := database.Insert[New](cfg.versioning.versionCollection, version); err != nil {
			return migrated, fmt.Errorf("migrate %s: insert version for %s: %w", cfg.oldCollection, id, err)
		}

		migrated++
	}

	return migrated, nil
}

// searchResultLimit caps how many matches a Search* call returns; results come back ordered by
// the entity's first search field, so the cap keeps the first page of an autocomplete/picker.
const searchResultLimit = 100

// searchParams is the QueryParams every Search* function runs: a `q` filter (matched across the
// entity's search fields in Mongo, see appendSearchOr) capped at searchResultLimit.
func searchParams(query string) apiutil.QueryParams {
	return apiutil.QueryParams{
		Limit:  searchResultLimit,
		Filter: []apiutil.Filter{{Field: searchTermField, Value: []string{query}}},
	}
}

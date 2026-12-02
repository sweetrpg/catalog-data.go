package data

import (
	"context"
	"errors"
	"fmt"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	defaultPendingPageSize = 50
	maxPendingPageSize     = 200
	maxNameMatches         = 20
)

// ErrUnknownReferenceKind is returned by ListPendingVolumesReferencing for a kind that volumes
// don't reference.
var ErrUnknownReferenceKind = errors.New("unknown reference kind")

// nameCollation makes name matches case-insensitive; nameMatchIndex serves them.
var nameCollation = &options.Collation{Locale: "en", Strength: 2}

const nameMatchIndex = "name_ci"

// pendingNewFilter selects never-published submissions: submitted and with no base version.
// The reader's scope is part of the filter: a reviewer sees every submitter, anyone else only
// their own, and a non-reviewer with no ID fails closed.
func (r VersionReader) pendingNewFilter(extra bson.D) (bson.D, error) {
	filter := append(bson.D{
		{Key: "state", Value: string(models.VersionStateSubmitted)},
		{Key: "base_version", Value: nil},
	}, extra...)
	if r.Reviewer {
		return filter, nil
	}
	if r.UserID == "" {
		return nil, ErrSubmitterRequired
	}
	return append(filter, bson.E{Key: "submitted_by", Value: r.UserID}), nil
}

func pageWindow(start int64, limit int) (int64, int) {
	if start < 0 {
		start = 0
	}
	if limit <= 0 {
		limit = defaultPendingPageSize
	}
	return start, min(limit, maxPendingPageSize)
}

// pendingPage pages pending new versions of one collection, oldest submission first, and
// counts all matches. Filter, sort, and window all run in the query.
func pendingPage[T any](c context.Context, collection string, reader VersionReader, extra bson.D, start int64, limit int) ([]*T, int64, error) {
	filter, err := reader.pendingNewFilter(extra)
	if err != nil {
		return nil, 0, err
	}
	start, limit = pageWindow(start, limit)
	sortOrder := bson.D{{Key: "submitted_at", Value: 1}, {Key: "_id", Value: 1}}
	items, err := database.Query[T](collection, filter, sortOrder, nil, start, limit)
	if err != nil {
		return nil, 0, err
	}
	total, err := database.Db.Collection(collection).CountDocuments(c, filter)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (cfg entityVersioningConfig[T]) listPending(c context.Context, reader VersionReader, start int64, limit int) ([]*T, int64, error) {
	return pendingPage[T](c, cfg.versionCollection, reader, nil, start, limit)
}

// nameMatches returns published records named name (case-insensitive, exact) plus the pending
// records the reader may see. Matches are a warning for the submitter, never a uniqueness rule.
func (cfg entityVersioningConfig[T]) nameMatches(c context.Context, reader VersionReader, name string) ([]*T, error) {
	if name == "" {
		return nil, nil
	}
	pending, err := reader.pendingNewFilter(nil)
	if err != nil {
		// A signed-out reader sees published matches only.
		pending = nil
	}
	live := bson.D{{Key: "state", Value: string(models.VersionStateLive)}}
	live, err = excludeSoftDeleted(c, cfg.metaCollection, live)
	if err != nil {
		return nil, err
	}
	branches := bson.A{live}
	if pending != nil {
		branches = append(branches, pending)
	}
	filter := bson.D{
		{Key: "$or", Value: branches},
		{Key: cfg.searchFields[0], Value: name},
	}
	cur, err := database.Db.Collection(cfg.versionCollection).Find(c, filter,
		options.Find().SetCollation(nameCollation).SetLimit(maxNameMatches).
			SetSort(bson.D{{Key: "submitted_at", Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []*T
	if err := cur.All(c, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (cfg entityVersioningConfig[T]) ensureNameMatchIndex(c context.Context) error {
	_, err := database.Db.Collection(cfg.versionCollection).Indexes().CreateOne(c, mongo.IndexModel{
		Keys:    bson.D{{Key: cfg.searchFields[0], Value: 1}},
		Options: options.Index().SetName(nameMatchIndex).SetCollation(nameCollation),
	})
	if err != nil {
		return fmt.Errorf("%s: create name match index: %w", cfg.typeName, err)
	}
	// Backs the pending lists: state and base_version equality, scoped by submitter, in
	// submission order.
	_, err = database.Db.Collection(cfg.versionCollection).Indexes().CreateOne(c, mongo.IndexModel{
		Keys: bson.D{
			{Key: "state", Value: 1}, {Key: "submitted_by", Value: 1}, {Key: "submitted_at", Value: 1},
		},
	})
	if err != nil {
		return fmt.Errorf("%s: create pending list index: %w", cfg.typeName, err)
	}
	return nil
}

func entityPendingVOs[T, V any](items []*T, toVO func(*T) *V, redact func(*V)) []*V {
	out := make([]*V, 0, len(items))
	for _, item := range items {
		v := toVO(item)
		redact(v)
		out = append(out, v)
	}
	return out
}

// ListPendingPublishers pages publishers awaiting first publication. A reviewer sees every
// submitter's; anyone else sees only their own, and a reader with no ID gets ErrSubmitterRequired.
func ListPendingPublishers(c context.Context, reader VersionReader, start int64, limit int) ([]*vo.PublisherVersionVO, int64, error) {
	items, total, err := publisherVersioning.listPending(c, reader, start, limit)
	return entityPendingVOs(items, publisherVersionToVO, func(v *vo.PublisherVersionVO) { reader.redactLifecycle(&v.VersionLifecycleVO) }), total, err
}

// ListPendingStudios is ListPendingPublishers for studios.
func ListPendingStudios(c context.Context, reader VersionReader, start int64, limit int) ([]*vo.StudioVersionVO, int64, error) {
	items, total, err := studioVersioning.listPending(c, reader, start, limit)
	return entityPendingVOs(items, studioVersionToVO, func(v *vo.StudioVersionVO) { reader.redactLifecycle(&v.VersionLifecycleVO) }), total, err
}

// ListPendingPersons is ListPendingPublishers for persons.
func ListPendingPersons(c context.Context, reader VersionReader, start int64, limit int) ([]*vo.PersonVersionVO, int64, error) {
	items, total, err := personVersioning.listPending(c, reader, start, limit)
	return entityPendingVOs(items, personVersionToVO, func(v *vo.PersonVersionVO) { reader.redactLifecycle(&v.VersionLifecycleVO) }), total, err
}

// ListPendingLicenses is ListPendingPublishers for licenses.
func ListPendingLicenses(c context.Context, reader VersionReader, start int64, limit int) ([]*vo.LicenseVersionVO, int64, error) {
	items, total, err := licenseVersioning.listPending(c, reader, start, limit)
	return entityPendingVOs(items, licenseVersionToVO, func(v *vo.LicenseVersionVO) { reader.redactLifecycle(&v.VersionLifecycleVO) }), total, err
}

// ListPendingVolumes is ListPendingPublishers for volumes.
func ListPendingVolumes(c context.Context, reader VersionReader, start int64, limit int) ([]*vo.VolumeVersionVO, int64, error) {
	return listPendingVolumes(c, reader, nil, start, limit)
}

func listPendingVolumes(c context.Context, reader VersionReader, extra bson.D, start int64, limit int) ([]*vo.VolumeVersionVO, int64, error) {
	items, total, err := pendingPage[models.VolumeVersion](c, volumeVersionCollection, reader, extra, start, limit)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*vo.VolumeVersionVO, 0, len(items))
	for _, item := range items {
		v := volumeVersionModelToVO(c, item)
		reader.redactVolume(v)
		out = append(out, v)
	}
	return out, total, nil
}

// Kinds of record a pending volume can reference.
const (
	ReferencePublisher = "publisher"
	ReferenceStudio    = "studio"
	ReferenceLicense   = "license"
	ReferencePerson    = "person"
)

var volumeReferenceFields = map[string]string{
	ReferencePublisher: "publisher_ids",
	ReferenceStudio:    "studio_ids",
	ReferenceLicense:   "license_ids",
	ReferencePerson:    "pending_credits.person_id",
}

// ListPendingVolumesReferencing pages the pending new volumes that reference a record, scoped
// to the reader like ListPendingVolumes. Reviewers use it to see what depends on a pending
// publisher, studio, license, or person before deciding on it.
func ListPendingVolumesReferencing(c context.Context, reader VersionReader, kind, refID string, start int64, limit int) ([]*vo.VolumeVersionVO, int64, error) {
	field, ok := volumeReferenceFields[kind]
	if !ok {
		return nil, 0, fmt.Errorf("%w: %q", ErrUnknownReferenceKind, kind)
	}
	return listPendingVolumes(c, reader, bson.D{{Key: field, Value: refID}}, start, limit)
}

// FindPublisherNameMatches returns publishers (published, plus pending ones the reader may see)
// whose name equals name ignoring case. It is a duplicate warning, not a uniqueness check.
func FindPublisherNameMatches(c context.Context, reader VersionReader, name string) ([]*vo.PublisherVersionVO, error) {
	items, err := publisherVersioning.nameMatches(c, reader, name)
	return entityPendingVOs(items, publisherVersionToVO, func(v *vo.PublisherVersionVO) { reader.redactLifecycle(&v.VersionLifecycleVO) }), err
}

// FindStudioNameMatches is FindPublisherNameMatches for studios.
func FindStudioNameMatches(c context.Context, reader VersionReader, name string) ([]*vo.StudioVersionVO, error) {
	items, err := studioVersioning.nameMatches(c, reader, name)
	return entityPendingVOs(items, studioVersionToVO, func(v *vo.StudioVersionVO) { reader.redactLifecycle(&v.VersionLifecycleVO) }), err
}

// FindPersonNameMatches is FindPublisherNameMatches for persons.
func FindPersonNameMatches(c context.Context, reader VersionReader, name string) ([]*vo.PersonVersionVO, error) {
	items, err := personVersioning.nameMatches(c, reader, name)
	return entityPendingVOs(items, personVersionToVO, func(v *vo.PersonVersionVO) { reader.redactLifecycle(&v.VersionLifecycleVO) }), err
}

// FindLicenseNameMatches is FindPublisherNameMatches for licenses, matching on title.
func FindLicenseNameMatches(c context.Context, reader VersionReader, title string) ([]*vo.LicenseVersionVO, error) {
	items, err := licenseVersioning.nameMatches(c, reader, title)
	return entityPendingVOs(items, licenseVersionToVO, func(v *vo.LicenseVersionVO) { reader.redactLifecycle(&v.VersionLifecycleVO) }), err
}

// ensureVolumePendingIndexes creates the volume indexes behind the pending list and the
// reference lookups. Called from EnsureVolumeVersioningIndexes.
func ensureVolumePendingIndexes(c context.Context) error {
	coll := database.Db.Collection(volumeVersionCollection)
	if _, err := coll.Indexes().CreateOne(c, mongo.IndexModel{Keys: bson.D{
		{Key: "state", Value: 1}, {Key: "submitted_by", Value: 1}, {Key: "submitted_at", Value: 1},
	}}); err != nil {
		return fmt.Errorf("volumes: create pending list index: %w", err)
	}
	for _, field := range volumeReferenceFields {
		if _, err := coll.Indexes().CreateOne(c, mongo.IndexModel{Keys: bson.D{{Key: field, Value: 1}}}); err != nil {
			return fmt.Errorf("volumes: create %s index: %w", field, err)
		}
	}
	return nil
}

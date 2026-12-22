package data

import (
	"context"
	"fmt"
	"time"

	"github.com/sweetrpg/api-core.go/tracing"
	apiutil "github.com/sweetrpg/api-core.go/util"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	modelcoreutil "github.com/sweetrpg/model-core.go/util"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// AddVolume creates a volume's meta record and its first (live) version.
func AddVolume(c context.Context, volume *vo.VolumeVO) (*string, error) {
	logging.Logger.Info("AddVolume", "c", c, "volume", volume)

	_, span := otel.Tracer("volume").Start(c, "db-add-volume", oteltrace.WithAttributes())
	defer span.End()

	version := volumeVOToVersionFields(volume)
	if err := validateItems(version.Tags, version.Properties, nil, nil); err != nil {
		return nil, err
	}
	if _, err := filterDeletedSystems(c, &version); err != nil {
		return nil, err
	}

	now := time.Now()
	metaID := primitive.NewObjectID().Hex()
	meta := models.VolumeMeta{
		ID:             metaID,
		CurrentVersion: 1,
		CreatedAt:      now,
		CreatedBy:      volume.CreatedBy,
		UpdatedAt:      now,
		UpdatedBy:      volume.CreatedBy,
	}
	if _, err := database.Insert[models.VolumeMeta](volumeMetaCollection, meta); err != nil {
		logging.Logger.Error("Error while inserting VolumeMeta object", "error", err)
		return nil, err
	}

	version.ID = primitive.NewObjectID().Hex()
	version.RecordID = metaID
	version.Version = 1
	version.State = models.VersionStateLive
	version.BaseVersion = nil
	version.SubmittedBy = volume.CreatedBy
	version.SubmittedByName = submitterNameFor(c, volume.CreatedBy)
	version.SubmittedAt = now
	if _, err := database.Insert[models.VolumeVersion](volumeVersionCollection, version); err != nil {
		logging.Logger.Error("Error while inserting VolumeVersion object", "error", err)
		return nil, err
	}

	return &metaID, nil
}

// UpdateVolume creates a new version of the volume rather than mutating the record in place.
// For state VersionStateLive, the new version becomes current immediately and the previously
// current version is archived; any other state (VersionStateSubmitted) leaves the current
// pointer untouched. Returns the created version, or nil if the record doesn't exist.
func UpdateVolume(c context.Context, id string, volume *vo.VolumeVO, state models.VersionState) (*vo.VolumeVersionVO, error) {
	logging.Logger.Info("UpdateVolume", "c", c, "id", id, "volume", volume, "state", state)

	_, span := otel.Tracer("volume").Start(c, "db-update-volume", oteltrace.WithAttributes(attribute.String("id", id)))
	defer span.End()

	return createVolumeVersion(c, id, volume, state, volume.UpdatedBy, time.Now(), nil, nil)
}

// CreateSubmittedVolumeVersion creates a submitted version stamped with a caller-supplied
// submittedBy/submittedAt, for migrating a pre-versioning proposed_changes entry into the
// version model - unlike UpdateVolume, which always stamps "now", this preserves the original
// proposal's submission audit per design.md's Migration Plan.
func CreateSubmittedVolumeVersion(c context.Context, id string, volume *vo.VolumeVO, submittedBy string, submittedAt time.Time) (*vo.VolumeVersionVO, error) {
	return createVolumeVersion(c, id, volume, models.VersionStateSubmitted, submittedBy, submittedAt, nil, nil)
}

// CreateSubmittedVolumeVersionWithStagedAssets is CreateSubmittedVolumeVersion's edit-session
// counterpart (see design.md's "Staged edit-session assets ride on the submitted version as
// separate staged fields") - volume's own CoverAssetId/SampleAssetIds are expected to still be
// the current live values (nothing has been promoted yet); stagedCoverAssetId/
// stagedSampleAssetIds carry the session's not-yet-promoted uploads instead.
func CreateSubmittedVolumeVersionWithStagedAssets(c context.Context, id string, volume *vo.VolumeVO, submittedBy string, stagedCoverAssetId *string, stagedSampleAssetIds []string) (*vo.VolumeVersionVO, error) {
	return createVolumeVersion(c, id, volume, models.VersionStateSubmitted, submittedBy, time.Now(), stagedCoverAssetId, stagedSampleAssetIds)
}

// CreateSubmittedVolumeEdit is a submitter's edit of a volume, with its credits held on the
// version until it is accepted. The credits the volume has now are stored as the base, so a
// review can tell a removal from a credit added later. A nil credits proposes no credit change.
func CreateSubmittedVolumeEdit(c context.Context, id string, volume *vo.VolumeVO, submittedBy string, stagedCoverAssetId *string, stagedSampleAssetIds []string, credits *[]models.Credit) (*vo.VolumeVersionVO, error) {
	contributions, err := QueryContributionsByVolume(c, id)
	if err != nil {
		return nil, err
	}
	var base []models.Credit
	for _, contribution := range contributions {
		// A credit whose person no longer reads as published is left alone, here and at accept.
		if contribution.Person != nil {
			base = append(base, models.Credit{PersonID: contribution.Person.ID, Role: contribution.Role})
		}
	}
	pending := base
	if credits != nil {
		pending = *credits
	}
	return createVolumeVersion(c, id, volume, models.VersionStateSubmitted, submittedBy, time.Now(), stagedCoverAssetId, stagedSampleAssetIds,
		func(v *models.VolumeVersion) { v.BaseCredits, v.PendingCredits = base, pending })
}

func createVolumeVersion(c context.Context, id string, volume *vo.VolumeVO, state models.VersionState, submittedBy string, submittedAt time.Time, stagedCoverAssetId *string, stagedSampleAssetIds []string, adjust ...func(*models.VolumeVersion)) (*vo.VolumeVersionVO, error) {
	meta, err := getVolumeMeta(c, id)
	if err != nil {
		logging.Logger.Error("Error while looking up VolumeMeta for update", "id", id, "error", err)
		return nil, err
	}
	if meta == nil {
		logging.Logger.Info(fmt.Sprintf("Volume not found for update, ID: %s", id))
		return nil, nil
	}

	nextVersion, err := nextVolumeVersionNumber(c, id)
	if err != nil {
		return nil, err
	}

	baseVersion := meta.CurrentVersion
	newVersion := volumeVOToVersionFields(volume)
	if err := validateAgainstCurrent(c, id, meta.CurrentVersion, &newVersion); err != nil {
		return nil, err
	}
	if _, err := filterDeletedSystems(c, &newVersion); err != nil {
		return nil, err
	}
	newVersion.ID = primitive.NewObjectID().Hex()
	newVersion.RecordID = id
	newVersion.Version = nextVersion
	newVersion.State = state
	newVersion.BaseVersion = &baseVersion
	newVersion.SubmittedBy = submittedBy
	newVersion.SubmittedByName = submitterNameFor(c, submittedBy)
	newVersion.SubmittedAt = submittedAt
	newVersion.SubmissionID = ""
	if state == models.VersionStateSubmitted {
		newVersion.SubmissionID = submissionIDFor(c)
	}
	newVersion.StagedCoverAssetId = stagedCoverAssetId
	newVersion.StagedSampleAssetIds = stagedSampleAssetIds
	applyStagedDigests(c, &newVersion)
	for _, apply := range adjust {
		apply(&newVersion)
	}

	if _, err := database.Insert[models.VolumeVersion](volumeVersionCollection, newVersion); err != nil {
		logging.Logger.Error("Error while inserting VolumeVersion object", "error", err)
		return nil, err
	}

	if state == models.VersionStateLive {
		if err := archiveVolumeVersion(c, id, meta.CurrentVersion); err != nil {
			return nil, err
		}
		if err := setVolumeMetaCurrentVersion(c, id, nextVersion, submittedBy); err != nil {
			return nil, err
		}
	}

	return volumeVersionModelToVO(c, &newVersion), nil
}

func DeleteVolume(c context.Context, id string) error {
	_, span := otel.Tracer("volume").Start(c, "db-delete-volume", oteltrace.WithAttributes(attribute.String("id", id)))

	// TODO

	span.End()

	return nil
}

// SoftDeleteVolume sets the volume meta record's deleted_at/deleted_by, hiding it from
// QueryVolumes without touching its version history - Volume's own non-generic path mirroring
// entityVersioningConfig.softDelete, since Volume isn't on the shared engine (see design.md).
func SoftDeleteVolume(c context.Context, id string, deletedBy string) error {
	now := time.Now()
	_, err := database.Db.Collection(volumeMetaCollection).UpdateOne(
		c,
		bson.D{{Key: "_id", Value: id}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "deleted_at", Value: now}, {Key: "deleted_by", Value: deletedBy},
			{Key: "updated_at", Value: now}, {Key: "updated_by", Value: deletedBy},
		}}},
	)
	return err
}

// RestoreVolume clears a soft-deleted volume's deletion, returning it to QueryVolumes.
func RestoreVolume(c context.Context, id string, restoredBy string) error {
	now := time.Now()
	_, err := database.Db.Collection(volumeMetaCollection).UpdateOne(
		c,
		bson.D{{Key: "_id", Value: id}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "deleted_at", Value: nil}, {Key: "deleted_by", Value: nil},
			{Key: "updated_at", Value: now}, {Key: "updated_by", Value: restoredBy},
		}}},
	)
	return err
}

// GetVolume returns the flattened view of a volume - its meta record merged with its current
// version's data - matching the shape this function returned before meta/version were split.
func GetVolume(c context.Context, id string) (*vo.VolumeVO, error) {
	_, span := otel.Tracer("volume").Start(c, "db-get-volume", oteltrace.WithAttributes(attribute.String("id", id)))
	defer span.End()

	meta, err := getVolumeMeta(c, id)
	if err != nil {
		logging.Logger.Error(fmt.Sprintf("Error while querying database for VolumeMeta: %+v", err))
		return nil, err
	}
	if meta == nil || !isPublished(meta.CurrentVersion) {
		logging.Logger.Info(fmt.Sprintf("Volume not found for ID: %s", id))
		return nil, nil
	}

	version, err := getVolumeVersion(c, id, meta.CurrentVersion)
	if err != nil {
		logging.Logger.Error(fmt.Sprintf("Error while querying database for VolumeVersion: %+v", err))
		return nil, err
	}
	if version == nil {
		err := fmt.Errorf("volume %s: meta points at missing current version %d", id, meta.CurrentVersion)
		logging.Logger.Error(err.Error())
		return nil, err
	}

	return flattenVolume(c, meta, version), nil
}

// publishedVolumes resolves ids to their published volumes in two queries, keyed by ID.
func publishedVolumes(c context.Context, ids []string) (map[string]*vo.VolumeVO, error) {
	out := make(map[string]*vo.VolumeVO, len(ids))
	metas, err := getVolumeMetas(c, distinctIDs(ids))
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
	versions, err := database.Query[models.VolumeVersion](volumeVersionCollection, bson.D{{Key: "$or", Value: pairs}}, nil, nil, 0, 0)
	if err != nil {
		return nil, err
	}
	relations, err := resolveRelationsForPage(c, versions)
	if err != nil {
		return nil, err
	}
	for _, v := range versions {
		out[v.RecordID] = relations.flatten(metas[v.RecordID], v)
	}
	for _, pair := range pairs {
		if id := pair.(bson.D)[0].Value.(string); out[id] == nil {
			logging.Logger.Error(fmt.Sprintf("volume %s: meta points at missing current version %v", id, pair.(bson.D)[1].Value))
		}
	}
	return out, nil
}

// relationIDs extracts each element's ID from a pointer-slice relationship field - the
// counterpart to the *ByIDs functions below, which resolve IDs back into VOs. Both directions
// live here rather than using util.Map (which always dereferences into a value slice) since
// VolumeVO's relationship fields are pointer slices - see that struct's own doc comment for why.
func relationIDs[T any](relations []*T, id func(*T) string) []string {
	ids := make([]string, 0, len(relations))
	for _, r := range relations {
		if r != nil {
			ids = append(ids, id(r))
		}
	}
	return ids
}

// systemsFromTitles builds a volume's system relationship VOs from its denormalized
// SystemTitles snapshot - no game-systems-api call. A system whose stored title is absent or
// empty renders its ID as the name (see catalog-volume-detail spec's ID-fallback requirement).
func systemsFromTitles(systemIds []string, titles map[string]string) []*vo.SystemVO {
	systems := make([]*vo.SystemVO, 0, len(systemIds))
	for _, id := range systemIds {
		name := id
		if t, ok := titles[id]; ok && t != "" {
			name = t
		}
		systems = append(systems, &vo.SystemVO{ID: id, GameSystem: name})
	}
	return systems
}

// pruneSystemTitles drops any stored title whose system is no longer referenced, keeping the
// map parallel to systemIds when a reference is removed on edit.
func pruneSystemTitles(titles map[string]string, systemIds []string) map[string]string {
	if len(titles) == 0 {
		return nil
	}
	kept := make(map[string]string, len(systemIds))
	for _, id := range systemIds {
		if t, ok := titles[id]; ok && t != "" {
			kept[id] = t
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// resolveVolumeRelations resolves a volume's non-system relationship IDs into their VOs. System
// references are resolved separately from the volume's stored SystemTitles (systemsFromTitles),
// so this makes no game-systems-api call.
func resolveVolumeRelations(c context.Context, publisherIds, studioIds, licenseIds []string) (
	publishers []*vo.PublisherVO, studios []*vo.StudioVO, licenses []*vo.LicenseVO,
) {
	publishers = make([]*vo.PublisherVO, 0, len(publisherIds))
	for _, id := range publisherIds {
		publisher, err := GetPublisher(c, id)
		if err != nil {
			logging.Logger.Error(fmt.Sprintf("No Publisher found from Volume for ID %s: %s", id, err.Error()))
			continue
		}
		if publisher != nil {
			publishers = append(publishers, publisher)
		}
	}
	studios = make([]*vo.StudioVO, 0, len(studioIds))
	for _, id := range studioIds {
		studio, err := GetStudio(c, id)
		if err != nil {
			logging.Logger.Error(fmt.Sprintf("No Studio found from Volume for ID %s: %s", id, err.Error()))
			continue
		}
		if studio != nil {
			studios = append(studios, studio)
		}
	}
	licenses = make([]*vo.LicenseVO, 0, len(licenseIds))
	for _, id := range licenseIds {
		license, err := GetLicense(c, id)
		if err != nil {
			logging.Logger.Error(fmt.Sprintf("No License found from Volume for ID %s: %s", id, err.Error()))
			continue
		}
		if license != nil {
			licenses = append(licenses, license)
		}
	}
	return
}

// flattenVolume merges a meta record with its current version into the pre-versioning VolumeVO
// shape. The full audit block (created/updated/deleted) comes from the meta record - the stable
// record's own audit trail, stamped whenever its current-version pointer moves or it is
// soft-deleted (PADR-0001).
func flattenVolume(c context.Context, meta *models.VolumeMeta, version *models.VolumeVersion) *vo.VolumeVO {
	publishers, studios, licenses := resolveVolumeRelations(c, version.PublisherIds, version.StudioIds, version.LicenseIds)
	return buildVolume(meta, version, publishers, studios, licenses)
}

// buildVolume assembles a VolumeVO from a meta, its version, and already-resolved relations.
func buildVolume(meta *models.VolumeMeta, version *models.VolumeVersion,
	publishers []*vo.PublisherVO, studios []*vo.StudioVO, licenses []*vo.LicenseVO) *vo.VolumeVO {

	return &vo.VolumeVO{
		ID:             meta.ID,
		Title:          version.Title,
		Description:    version.Description,
		Notes:          version.Notes,
		Format:         version.Format,
		CoverAssetId:   version.CoverAssetId,
		SampleAssetIds: version.SampleAssetIds,
		Systems:        systemsFromTitles(version.SystemIds, version.SystemTitles),
		SystemTitles:   version.SystemTitles,
		Publishers:     publishers,
		Studios:        studios,
		Licenses:       licenses,
		Properties:     modelcoreutil.FromPropertyModels(version.Properties),
		Tags:           modelcoreutil.FromTagModels(version.Tags),
		CreatedAt:      meta.CreatedAt,
		CreatedBy:      meta.CreatedBy,
		UpdatedAt:      meta.UpdatedAt,
		UpdatedBy:      meta.UpdatedBy,
		DeletedAt:      meta.DeletedAt,
		DeletedBy:      meta.DeletedBy,
	}
}

// volumeVersionModelToVO converts a version record on its own (no meta) into the version-history
// API shape, resolving its relationship IDs the same way a flattened read does.
func volumeVersionModelToVO(c context.Context, version *models.VolumeVersion) *vo.VolumeVersionVO {
	publishers, studios, licenses := resolveVolumeRelations(c, version.PublisherIds, version.StudioIds, version.LicenseIds)

	return &vo.VolumeVersionVO{
		ID:                   version.ID,
		RecordID:             version.RecordID,
		Version:              version.Version,
		Title:                version.Title,
		Description:          version.Description,
		Notes:                version.Notes,
		Format:               version.Format,
		CoverAssetId:         version.CoverAssetId,
		SampleAssetIds:       version.SampleAssetIds,
		StagedCoverAssetId:   version.StagedCoverAssetId,
		StagedSampleAssetIds: version.StagedSampleAssetIds,
		StagedCoverDigest:    version.StagedCoverDigest,
		StagedSampleDigests:  version.StagedSampleDigests,
		Systems:              systemsFromTitles(version.SystemIds, version.SystemTitles),
		SystemTitles:         version.SystemTitles,
		Publishers:           publishers,
		Studios:              studios,
		Licenses:             licenses,
		Properties:           modelcoreutil.FromPropertyModels(version.Properties),
		Tags:                 modelcoreutil.FromTagModels(version.Tags),
		State:                vo.VersionState(version.State),
		BaseVersion:          version.BaseVersion,
		SubmittedBy:          version.SubmittedBy,
		SubmittedByName:      version.SubmittedByName,
		SubmittedAt:          version.SubmittedAt,
		ReviewedBy:           version.ReviewedBy,
		ReviewedAt:           version.ReviewedAt,
		ReviewNote:           version.ReviewNote,
		ResultingVersion:     version.ResultingVersion,
		SubmissionID:         version.SubmissionID,
		PendingCredits:       creditVOs(version.PendingCredits),
	}
}

func creditVOs(credits []models.Credit) []vo.CreditVO {
	if len(credits) == 0 {
		return nil
	}
	out := make([]vo.CreditVO, len(credits))
	for i, c := range credits {
		out[i] = vo.CreditVO{PersonID: c.PersonID, Role: c.Role}
	}
	return out
}

// volumeVOToVersionFields maps a request VolumeVO's substantive fields onto a new
// models.VolumeVersion - the caller fills in the version-lifecycle fields (ID, RecordID,
// Version, State, BaseVersion, SubmittedBy/At).
func volumeVOToVersionFields(volume *vo.VolumeVO) models.VolumeVersion {
	return models.VolumeVersion{
		Title:          volume.Title,
		Description:    volume.Description,
		Notes:          volume.Notes,
		Format:         volume.Format,
		CoverAssetId:   volume.CoverAssetId,
		SampleAssetIds: volume.SampleAssetIds,
		Properties:     modelcoreutil.ToPropertyModels(volume.Properties),
		Tags:           modelcoreutil.ToTagModels(volume.Tags),
		SystemIds:      relationIDs(volume.Systems, func(s *vo.SystemVO) string { return s.ID }),
		SystemTitles:   pruneSystemTitles(volume.SystemTitles, relationIDs(volume.Systems, func(s *vo.SystemVO) string { return s.ID })),
		PublisherIds:   relationIDs(volume.Publishers, func(p *vo.PublisherVO) string { return p.ID }),
		StudioIds:      relationIDs(volume.Studios, func(s *vo.StudioVO) string { return s.ID }),
		LicenseIds:     relationIDs(volume.Licenses, func(l *vo.LicenseVO) string { return l.ID }),
	}
}

// volumeSearchFields are the fields a volume `q` search ORs over, each backed by an index.
// Tags match on name: writers leave a tag's value empty.
var volumeSearchFields = []string{"title", "description", "tags.name"}

// QueryVolumes lists the current (live) version of every volume matching params - the live
// version's data is exactly today's flat volume shape, since exactly one version per record is
// ever live at a time.
func QueryVolumes(c context.Context, params apiutil.QueryParams) ([]*vo.VolumeVO, error) {
	logging.Logger.Info("QueryVolumes", "c", c, "params", params)

	span := tracing.BuildSpanWithParams(c, "volumes", "db-get-volumes", params)
	defer span.End()

	// A `q` filter param is a browse-page multi-field search: a case-insensitive contains match
	// ORed across a volume's title, description, and tag names (design.md's "Multi-field
	// substring search" decision), rather than a literal `q` field match.
	term, params := extractSearchTerm(params)
	filter, sort, projection := apiutil.ConvertQueryParams(params)
	filter = appendSearchOr(filter, term, volumeSearchFields)
	filter = append(filter, bson.E{Key: "state", Value: string(models.VersionStateLive)})
	filter, err := excludeSoftDeleted(c, volumeMetaCollection, filter)
	if err != nil {
		return nil, err
	}
	sort = normalizeSort(sort)
	if len(sort) == 0 {
		// Without an explicit sort, Mongo returns natural (insertion) order - stable for an
		// untouched record, but an edit re-inserts that record's new live version, so it jumps
		// to the back of natural order and can fall outside a caller's default page size. A
		// browse list shouldn't reorder itself just because one record was edited.
		sort = bson.D{{Key: "title", Value: 1}}
	}
	logging.Logger.Debug("query volumes", "filter", filter, "sort", sort, "projection", projection)

	versions, err := database.Query[models.VolumeVersion](volumeVersionCollection, filter, sort, projection, params.Start, params.Limit)
	if err != nil {
		logging.Logger.Error(fmt.Sprintf("Error while querying database for Volumes: %+v", err))
		return nil, err
	}

	// System names come from each volume's denormalized SystemTitles snapshot (see
	// flattenVolume -> systemsFromTitles), so serving a page of volumes makes no
	// game-systems-api call. This replaced a per-volume GetSystem fan-out that was measured
	// taking 10+ seconds for one page.
	ids := make(bson.A, len(versions))
	for i, version := range versions {
		ids[i] = version.RecordID
	}
	metas, err := getVolumeMetas(c, ids)
	if err != nil {
		logging.Logger.Error(fmt.Sprintf("Error while querying database for VolumeMetas: %+v", err))
		return nil, err
	}

	relations, err := resolveRelationsForPage(c, versions)
	if err != nil {
		return nil, err
	}

	vos := make([]*vo.VolumeVO, 0, len(versions))
	for _, version := range versions {
		meta := metas[version.RecordID]
		if meta == nil {
			logging.Logger.Error(fmt.Sprintf("No VolumeMeta found for VolumeVersion record %s", version.RecordID))
			continue
		}
		if meta.DeletedAt != nil {
			continue
		}
		vos = append(vos, relations.flatten(meta, version))
	}

	logging.Logger.Debug("returning volume value objects", "vos", vos)
	return vos, nil
}

// CountVolumes returns how many live, non-soft-deleted volumes match params' filter - the same
// `q` $or expansion (title/description/tag names), `filter[...][contains]` clauses, and
// soft-deleted exclusion QueryVolumes applies - via a driver CountDocuments. No documents, no
// sort, no page window. Backs catalog-api's list-response `meta.total`.
func CountVolumes(c context.Context, params apiutil.QueryParams) (int64, error) {
	span := tracing.BuildSpanWithParams(c, "volumes", "db-count-volumes", params)
	defer span.End()

	term, rest := extractSearchTerm(params)
	filter, _, _ := apiutil.ConvertQueryParams(rest)
	filter = appendSearchOr(filter, term, volumeSearchFields)
	filter = append(filter, bson.E{Key: "state", Value: string(models.VersionStateLive)})
	filter, err := excludeSoftDeleted(c, volumeMetaCollection, filter)
	if err != nil {
		return 0, err
	}

	return database.Db.Collection(volumeVersionCollection).CountDocuments(c, filter)
}

// CatalogStats is a small aggregate over the live volume set - the total count and the most
// recent submission time - for callers that need a catalog-wide summary (e.g. a landing page)
// without paginating through every volume themselves.
type CatalogStats struct {
	VolumeCount int
	LastUpdated *time.Time
}

// GetCatalogStats computes CatalogStats over every live volume version - a driver-level
// CountDocuments for the count plus a sorted-descending-limit-1 query for LastUpdated (was
// `len(unlimited Query(...))` pulling every live document over the wire just to count/max them;
// fine at hobby-catalog scale, not once a bulk import inflates the collection). Both queries
// share the state+submitted_at index EnsureVolumeVersioningIndexes creates.
func GetCatalogStats(c context.Context) (*CatalogStats, error) {
	logging.Logger.Info("GetCatalogStats", "c", c)

	span := tracing.BuildSpanWithParams(c, "volumes", "db-get-catalog-stats", apiutil.QueryParams{})
	defer span.End()

	filter, err := liveVersionFilter(c, volumeMetaCollection)
	if err != nil {
		return nil, err
	}

	count, err := database.Db.Collection(volumeVersionCollection).CountDocuments(c, filter)
	if err != nil {
		logging.Logger.Error(fmt.Sprintf("Error while querying database for catalog stats: %+v", err))
		return nil, err
	}

	stats := &CatalogStats{VolumeCount: int(count)}
	if stats.VolumeCount == 0 {
		return stats, nil
	}

	sortOrder := bson.D{{Key: "submitted_at", Value: -1}}
	projection := bson.D{{Key: "submitted_at", Value: 1}}
	recent, err := database.Query[models.VolumeVersion](volumeVersionCollection, filter, sortOrder, projection, 0, 1)
	if err != nil {
		logging.Logger.Error(fmt.Sprintf("Error while querying database for catalog stats: %+v", err))
		return nil, err
	}
	if len(recent) > 0 {
		stats.LastUpdated = &recent[0].SubmittedAt
	}

	logging.Logger.Debug("returning catalog stats", "stats", stats)
	return stats, nil
}

// GetVolumeTypeStats returns the volumes landing-page-summary card's count/most-recent data (live,
// non-soft-deleted volumes; most recent = last created) -
// TypeStats-shaped like the other five entity types' Get*Stats (catalog-landing-page-summary),
// but implemented directly against volumeVersionCollection rather than entityVersioningConfig
// since Volume isn't on that shared engine (see entity_versioning.go's own doc comment).
func GetVolumeTypeStats(c context.Context) (*TypeStats, error) {
	span := tracing.BuildSpanWithParams(c, "volumes", "db-get-volume-type-stats", apiutil.QueryParams{})
	defer span.End()

	return newestRecordStats(c, volumeMetaCollection, volumeVersionCollection, "volume", func(v *models.VolumeVersion) (time.Time, string, string) {
		return v.SubmittedAt, v.RecordID, v.Title
	})
}

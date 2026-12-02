package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// ErrWholeVersionOnly is returned when a reviewer selects fields to accept on a version that has
// no base to merge into. A never-published record is published whole or not at all.
var ErrWholeVersionOnly = errors.New("a never-published record accepts the whole version only")

// addPendingEntity creates a record a submitter proposed: meta with current_version 0 (never
// published) and version 1 in state submitted. The record is invisible to every public read
// until a reviewer accepts it.
func (cfg entityVersioningConfig[T]) addPendingEntity(c context.Context, entity *T, submittedBy string) (*string, error) {
	now := time.Now()
	metaID := primitive.NewObjectID().Hex()
	meta := models.EntityMeta{
		ID: metaID, CurrentVersion: 0,
		CreatedAt: now, CreatedBy: submittedBy, UpdatedAt: now, UpdatedBy: submittedBy,
	}
	if _, err := database.Insert[models.EntityMeta](cfg.metaCollection, meta); err != nil {
		return nil, err
	}

	cfg.setID(entity, primitive.NewObjectID().Hex())
	cfg.setRecordID(entity, metaID)
	cfg.setVersion(entity, 1)
	lc := cfg.lifecycle(entity)
	lc.State = models.VersionStateSubmitted
	lc.BaseVersion = nil
	lc.SubmittedBy = submittedBy
	lc.SubmittedAt = now

	if _, err := database.Insert[T](cfg.versionCollection, *entity); err != nil {
		return nil, err
	}
	return &metaID, nil
}

// acceptFirstPublication publishes version 1 of a never-published record. Repeating it is safe:
// a version already live with a reviewer finishes a pointer move a crash left at 0, and
// otherwise changes nothing.
func (cfg entityVersioningConfig[T]) acceptFirstPublication(c context.Context, id string, version int, submitted *T, selectedFields []string, reviewedBy string, reviewNote *string) (*T, []string, error) {
	meta, err := cfg.getMeta(c, id)
	if err != nil {
		return nil, nil, err
	}
	if meta == nil {
		return nil, nil, fmt.Errorf("%s %s: meta record not found", cfg.typeName, id)
	}
	lc := cfg.lifecycle(submitted)

	if firstPublicationDone(lc.State, lc.ReviewedBy) {
		if !isPublished(meta.CurrentVersion) {
			if err := cfg.setMetaCurrentVersion(c, id, version, reviewedBy); err != nil {
				return nil, nil, err
			}
		}
		return submitted, nil, nil
	}
	if err := checkFirstPublication(lc.State, meta.CurrentVersion, selectedFields); err != nil {
		return nil, nil, fmt.Errorf("%s %s: version %d: %w", cfg.typeName, id, version, err)
	}

	now := time.Now()
	if err := cfg.setVersionState(c, id, version, firstPublicationFields(reviewedBy, now, reviewNote)); err != nil {
		return nil, nil, err
	}
	if err := cfg.setMetaCurrentVersion(c, id, version, reviewedBy); err != nil {
		return nil, nil, err
	}
	lc.State = models.VersionStateLive
	lc.ReviewedBy = &reviewedBy
	lc.ReviewedAt = &now
	lc.ReviewNote = reviewNote
	return submitted, nil, nil
}

// firstPublicationDone reports a base-less version a reviewer already made live.
func firstPublicationDone(state models.VersionState, reviewedBy *string) bool {
	return state == models.VersionStateLive && reviewedBy != nil
}

// checkFirstPublication refuses a first-publication accept that can't proceed.
func checkFirstPublication(state models.VersionState, currentVersion int, selectedFields []string) error {
	switch {
	case state != models.VersionStateSubmitted:
		return fmt.Errorf("is not submitted (state: %s)", state)
	case isPublished(currentVersion):
		return errors.New("has no base version to review against")
	case selectedFields != nil:
		return ErrWholeVersionOnly
	}
	return nil
}

// firstPublicationFields is the version update that makes a first version live.
func firstPublicationFields(reviewedBy string, at time.Time, reviewNote *string) bson.D {
	return bson.D{
		{Key: "state", Value: string(models.VersionStateLive)},
		{Key: "reviewed_by", Value: reviewedBy},
		{Key: "reviewed_at", Value: at},
		{Key: "review_note", Value: reviewNote},
	}
}

// AddPendingVolume creates a volume a submitter proposed: never published, version 1 submitted.
func AddPendingVolume(c context.Context, volume *vo.VolumeVO, submittedBy string) (*string, error) {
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
		ID: metaID, CurrentVersion: 0,
		CreatedAt: now, CreatedBy: submittedBy, UpdatedAt: now, UpdatedBy: submittedBy,
	}
	if _, err := database.Insert[models.VolumeMeta](volumeMetaCollection, meta); err != nil {
		return nil, err
	}

	version.ID = primitive.NewObjectID().Hex()
	version.RecordID = metaID
	version.Version = 1
	version.State = models.VersionStateSubmitted
	version.BaseVersion = nil
	version.SubmittedBy = submittedBy
	version.SubmittedAt = now
	if _, err := database.Insert[models.VolumeVersion](volumeVersionCollection, version); err != nil {
		return nil, err
	}
	return &metaID, nil
}

// acceptFirstVolumePublication is acceptFirstPublication for a volume. liveCoverAssetId and
// liveSampleAssetIds carry promoted staged assets, as in AcceptVolumeVersion.
func acceptFirstVolumePublication(c context.Context, id string, version int, submitted *models.VolumeVersion, selectedFields []string, reviewedBy string, reviewNote *string, liveCoverAssetId *string, liveSampleAssetIds []string) (*vo.VolumeVersionVO, []string, error) {
	meta, err := getVolumeMeta(c, id)
	if err != nil {
		return nil, nil, err
	}
	if meta == nil {
		return nil, nil, fmt.Errorf("volume %s: meta record not found", id)
	}

	if firstPublicationDone(submitted.State, submitted.ReviewedBy) {
		if !isPublished(meta.CurrentVersion) {
			if err := setVolumeMetaCurrentVersion(c, id, version, reviewedBy); err != nil {
				return nil, nil, err
			}
		}
		return volumeVersionModelToVO(c, submitted), nil, nil
	}
	if err := checkFirstPublication(submitted.State, meta.CurrentVersion, selectedFields); err != nil {
		return nil, nil, fmt.Errorf("volume %s: version %d: %w", id, version, err)
	}

	filtered, err := filterDeletedSystems(c, submitted)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	update := append(firstPublicationFields(reviewedBy, now, reviewNote),
		bson.E{Key: "staged_cover_asset_id", Value: nil},
		bson.E{Key: "staged_sample_asset_ids", Value: nil})
	if filtered {
		update = append(update,
			bson.E{Key: "system_ids", Value: submitted.SystemIds},
			bson.E{Key: "system_titles", Value: submitted.SystemTitles})
	}
	if liveCoverAssetId != nil {
		update = append(update, bson.E{Key: "cover_asset_id", Value: *liveCoverAssetId})
		submitted.CoverAssetId = *liveCoverAssetId
	}
	if liveSampleAssetIds != nil {
		update = append(update, bson.E{Key: "sample_asset_ids", Value: liveSampleAssetIds})
		submitted.SampleAssetIds = liveSampleAssetIds
	}
	if err := setVolumeVersionState(c, id, version, update); err != nil {
		return nil, nil, err
	}
	if err := setVolumeMetaCurrentVersion(c, id, version, reviewedBy); err != nil {
		return nil, nil, err
	}

	submitted.State = models.VersionStateLive
	submitted.ReviewedBy = &reviewedBy
	submitted.ReviewedAt = &now
	submitted.ReviewNote = reviewNote
	submitted.StagedCoverAssetId = nil
	submitted.StagedSampleAssetIds = nil
	return volumeVersionModelToVO(c, submitted), nil, nil
}

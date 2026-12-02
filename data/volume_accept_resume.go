package data

import (
	"context"
	"errors"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

// An edit-path accept writes in this order, so no reader or query sees two live versions and a
// crash at any point can be finished by accepting again:
//
//	promote:  submission live (staged ids kept) → pointer moves → staged ids cleared, base archived
//	derived:  derived inserted archived → submission partially_accepted + resulting_version →
//	          pointer moves → derived live → base archived
//
// The pointer move is the commit point. It is conditional, and a loser (ErrConcurrentAccept) puts
// back what it wrote. Any other error leaves everything in place, since the move may have been
// applied; accepting again resumes.

// revertVolumeAccept puts a submission that lost the pointer race back to submitted.
func revertVolumeAccept(c context.Context, id string, version int, from models.VersionState) {
	c = context.WithoutCancel(c)
	_, _ = database.Db.Collection(volumeVersionCollection).UpdateOne(c,
		bson.D{{Key: "record_id", Value: id}, {Key: "version", Value: version}, {Key: "state", Value: string(from)}},
		bson.D{
			{Key: "$set", Value: bson.D{{Key: "state", Value: string(models.VersionStateSubmitted)}}},
			{Key: "$unset", Value: bson.D{{Key: "reviewed_by", Value: ""}, {Key: "reviewed_at", Value: ""},
				{Key: "review_note", Value: ""}, {Key: "resulting_version", Value: ""}}},
		})
}

// dropLostDerivedVolumeVersion removes a derived version whose accept lost the pointer race.
func dropLostDerivedVolumeVersion(c context.Context, derivedID string) {
	_, _ = database.Db.Collection(volumeVersionCollection).DeleteOne(context.WithoutCancel(c), bson.D{{Key: "_id", Value: derivedID}})
}

// finishPromotion completes a promoted submission once the pointer is on it.
func finishPromotion(c context.Context, id string, version, base int) error {
	if err := setVolumeVersionState(c, id, version, bson.D{
		{Key: "staged_cover_asset_id", Value: nil}, {Key: "staged_sample_asset_ids", Value: nil}}); err != nil {
		return err
	}
	return archiveVolumeVersion(c, id, base)
}

// resumeVolumeAccept finishes an accept a crash interrupted. handled is false when the submission
// isn't mid-accept, so the caller reports its state as before.
func resumeVolumeAccept(c context.Context, id string, submitted *models.VolumeVersion, meta *models.VolumeMeta, reviewedBy string) (result *vo.VolumeVersionVO, handled bool, err error) {
	base := *submitted.BaseVersion
	switch {
	case submitted.State == models.VersionStateLive && submitted.ReviewedBy != nil &&
		(meta.CurrentVersion == base || meta.CurrentVersion == submitted.Version):
		if meta.CurrentVersion == base {
			if err := moveVolumePointer(c, id, base, submitted.Version, reviewedBy); err != nil {
				return nil, true, err
			}
		}
		if err := finishPromotion(c, id, submitted.Version, base); err != nil {
			return nil, true, err
		}
		submitted.StagedCoverAssetId, submitted.StagedSampleAssetIds = nil, nil
		return volumeVersionModelToVO(c, submitted), true, nil

	case submitted.State == models.VersionStatePartiallyAccepted && submitted.ResultingVersion != nil:
		derived, err := getVolumeVersion(c, id, *submitted.ResultingVersion)
		if err != nil {
			return nil, true, err
		}
		if derived == nil || derived.State == models.VersionStateLive || derived.BaseVersion == nil {
			return nil, false, nil
		}
		switch meta.CurrentVersion {
		case *derived.BaseVersion:
			if err := moveVolumePointer(c, id, *derived.BaseVersion, derived.Version, reviewedBy); err != nil {
				return nil, true, err
			}
		case derived.Version:
		default:
			return nil, true, ErrConcurrentAccept
		}
		if err := finishDerived(c, id, derived); err != nil {
			return nil, true, err
		}
		return volumeVersionModelToVO(c, derived), true, nil
	}
	return nil, false, nil
}

// finishDerived makes a derived version live and archives the version it replaced.
func finishDerived(c context.Context, id string, derived *models.VolumeVersion) error {
	if err := setVolumeVersionState(c, id, derived.Version, bson.D{{Key: "state", Value: string(models.VersionStateLive)}}); err != nil {
		return err
	}
	derived.State = models.VersionStateLive
	return archiveVolumeVersion(c, id, *derived.BaseVersion)
}

// isConcurrentAccept reports a lost pointer race, the only failure that is safe to undo.
func isConcurrentAccept(err error) bool { return errors.Is(err, ErrConcurrentAccept) }

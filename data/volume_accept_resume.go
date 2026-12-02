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
//	derived:  submission partially_accepted + resulting_version → derived inserted archived →
//	          pointer moves → derived live → base archived
//
// There is no transaction. In steady state at most one version is live; a crash or an accept in
// flight can leave a brief overlap or a half-finished accept, which accepting again repairs.
// Readers go by the pointer, which is why they don't check state.
//
// The pointer move is the commit point. It is conditional, and a loser (ErrConcurrentAccept) puts
// back what it wrote. Any other error leaves everything in place, since the move may have been
// applied; accepting again resumes.

// revertVolumeAccept puts a submission that lost the pointer race back to submitted. It does
// nothing once the pointer is on the version, so a late revert can't un-publish a resumed accept
// (CancelReviewClaim on a live accept reopens that window). Promoted asset copies are not
// restored: catalog-api, which promoted them, deletes them on ErrConcurrentAccept.
func revertVolumeAccept(c context.Context, id string, version int, from models.VersionState) {
	c = context.WithoutCancel(c)
	if meta, err := getVolumeMeta(c, id); err != nil || (meta != nil && meta.CurrentVersion == version) {
		return
	}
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

// resumeVolumeAccept finishes an accept a crash interrupted. A resumed derived accept returns the
// result but not the original conflicts list. handled is false when the submission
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
		if derived == nil {
			// Crashed before the derived version was inserted: nothing was published, so go back
			// to submitted and let the caller derive afresh.
			revertVolumeAccept(c, id, submitted.Version, models.VersionStatePartiallyAccepted)
			submitted.State, submitted.ReviewedBy, submitted.ReviewedAt = models.VersionStateSubmitted, nil, nil
			submitted.ReviewNote, submitted.ResultingVersion = nil, nil
			return nil, false, nil
		}
		if derived.BaseVersion == nil {
			return nil, false, nil
		}
		if derived.State == models.VersionStateLive {
			if meta.CurrentVersion != derived.Version {
				return nil, false, nil
			}
			// Crashed after the derived version went live: only the base archive may be missing.
			if err := archiveVolumeVersion(c, id, *derived.BaseVersion); err != nil {
				return nil, true, err
			}
			return volumeVersionModelToVO(c, derived), true, nil
		}
		switch meta.CurrentVersion {
		case *derived.BaseVersion:
			if err := moveVolumePointer(c, id, *derived.BaseVersion, derived.Version, reviewedBy); err != nil {
				return nil, true, err
			}
		case derived.Version:
		default:
			// Another accept took the pointer; this one can never publish.
			dropLostDerivedVolumeVersion(c, derived.ID)
			revertVolumeAccept(c, id, submitted.Version, models.VersionStatePartiallyAccepted)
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

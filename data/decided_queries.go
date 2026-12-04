package data

import (
	"context"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

// decidedStates are the states of a submission version that has left review: returned to its
// submitter, or closed.
var decidedStates = bson.A{
	string(models.VersionStateReturned), string(models.VersionStateRejected),
	string(models.VersionStateWithdrawn), string(models.VersionStatePartiallyAccepted),
}

// decidedPage pages one submitter's decided versions in one collection, newest submission first,
// and counts them. The owner is part of the filter; an empty one fails closed.
func decidedPage[T any](c context.Context, collection, submitterID string, start int64, limit int) ([]*T, int64, error) {
	if submitterID == "" {
		return nil, 0, ErrSubmitterRequired
	}
	filter := bson.D{{Key: "state", Value: bson.D{{Key: "$in", Value: decidedStates}}}, {Key: "submitted_by", Value: submitterID}}
	start, limit = pageWindow(start, limit)
	order := bson.D{{Key: "submitted_at", Value: -1}, {Key: "_id", Value: -1}}
	items, err := database.Query[T](collection, filter, order, nil, start, limit)
	if err != nil {
		return nil, 0, err
	}
	total, err := database.Db.Collection(collection).CountDocuments(c, filter)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func listOwnDecided[T, V any](c context.Context, collection, submitterID string, start int64, limit int,
	toVO func(*T) *V, lifecycle func(*V) *vo.VersionLifecycleVO) ([]*V, int64, error) {
	items, total, err := decidedPage[T](c, collection, submitterID, start, limit)
	if err != nil {
		return nil, 0, err
	}
	reader := VersionReader{UserID: submitterID}
	return entityPendingVOs(items, toVO, func(v *V) { reader.redactLifecycle(lifecycle(v)) }), total, nil
}

// ListOwnDecidedPublishers pages the caller's publisher submissions that have left review, with
// their review notes: returned, rejected, withdrawn (including ones a resubmission superseded),
// and partially accepted. An empty submitterID is ErrSubmitterRequired.
func ListOwnDecidedPublishers(c context.Context, submitterID string, start int64, limit int) ([]*vo.PublisherVersionVO, int64, error) {
	return listOwnDecided(c, publisherVersionCollection, submitterID, start, limit, publisherVersionToVO,
		func(v *vo.PublisherVersionVO) *vo.VersionLifecycleVO { return &v.VersionLifecycleVO })
}

// ListOwnDecidedStudios is ListOwnDecidedPublishers for studios.
func ListOwnDecidedStudios(c context.Context, submitterID string, start int64, limit int) ([]*vo.StudioVersionVO, int64, error) {
	return listOwnDecided(c, studioVersionCollection, submitterID, start, limit, studioVersionToVO,
		func(v *vo.StudioVersionVO) *vo.VersionLifecycleVO { return &v.VersionLifecycleVO })
}

// ListOwnDecidedPersons is ListOwnDecidedPublishers for persons.
func ListOwnDecidedPersons(c context.Context, submitterID string, start int64, limit int) ([]*vo.PersonVersionVO, int64, error) {
	return listOwnDecided(c, personVersionCollection, submitterID, start, limit, personVersionToVO,
		func(v *vo.PersonVersionVO) *vo.VersionLifecycleVO { return &v.VersionLifecycleVO })
}

// ListOwnDecidedLicenses is ListOwnDecidedPublishers for licenses.
func ListOwnDecidedLicenses(c context.Context, submitterID string, start int64, limit int) ([]*vo.LicenseVersionVO, int64, error) {
	return listOwnDecided(c, licenseVersionCollection, submitterID, start, limit, licenseVersionToVO,
		func(v *vo.LicenseVersionVO) *vo.VersionLifecycleVO { return &v.VersionLifecycleVO })
}

// ListOwnDecidedVolumes is ListOwnDecidedPublishers for volumes.
func ListOwnDecidedVolumes(c context.Context, submitterID string, start int64, limit int) ([]*vo.VolumeVersionVO, int64, error) {
	items, total, err := decidedPage[models.VolumeVersion](c, volumeVersionCollection, submitterID, start, limit)
	if err != nil {
		return nil, 0, err
	}
	reader := VersionReader{UserID: submitterID}
	out := make([]*vo.VolumeVersionVO, 0, len(items))
	for _, item := range items {
		v := volumeVersionModelToVO(c, item)
		reader.redactVolume(v)
		out = append(out, v)
	}
	return out, total, nil
}

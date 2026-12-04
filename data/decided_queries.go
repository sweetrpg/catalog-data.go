package data

import (
	"context"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// decidedStates are the states only a version that has left review can be in: returned to its
// submitter, or closed without being published as submitted.
var decidedStates = bson.A{
	string(models.VersionStateReturned), string(models.VersionStateRejected),
	string(models.VersionStateWithdrawn), string(models.VersionStatePartiallyAccepted),
}

// decidedPipeline selects one submitter's decided versions: those in decidedStates, plus accepted
// ones, which are live or archived with a reviewer (a direct editor write has none). The version
// a partial accept derives is left out, since the partially accepted submission already stands for
// it. resulting_version alone doesn't identify one: a combined review can point it at a real
// submission. A derived version's submitted_at is the partial's reviewed_at. The owner is the first stage's filter.
func decidedPipeline(collection, submitterID string) mongo.Pipeline {
	match := bson.D{{Key: "submitted_by", Value: submitterID}, {Key: "$or", Value: bson.A{
		bson.D{{Key: "state", Value: bson.D{{Key: "$in", Value: decidedStates}}}},
		bson.D{
			{Key: "state", Value: bson.D{{Key: "$in", Value: bson.A{string(models.VersionStateLive), string(models.VersionStateArchived)}}}},
			{Key: "reviewed_by", Value: bson.D{{Key: "$ne", Value: nil}}},
		},
	}}}
	derivedFrom := bson.D{{Key: "$lookup", Value: bson.D{
		{Key: "from", Value: collection},
		{Key: "localField", Value: "record_id"},
		{Key: "foreignField", Value: "record_id"},
		{Key: "let", Value: bson.D{{Key: "number", Value: "$version"}, {Key: "submitted", Value: "$submitted_at"}}},
		{Key: "pipeline", Value: bson.A{
			bson.D{{Key: "$match", Value: bson.D{
				{Key: "state", Value: string(models.VersionStatePartiallyAccepted)},
				{Key: "$expr", Value: bson.D{{Key: "$and", Value: bson.A{
					bson.D{{Key: "$eq", Value: bson.A{"$resulting_version", "$$number"}}},
					bson.D{{Key: "$eq", Value: bson.A{"$reviewed_at", "$$submitted"}}},
				}}}},
			}}},
			bson.D{{Key: "$limit", Value: 1}},
		}},
		{Key: "as", Value: "derived_from"},
	}}}
	return mongo.Pipeline{
		{{Key: "$match", Value: match}},
		derivedFrom,
		{{Key: "$match", Value: bson.D{{Key: "derived_from", Value: bson.D{{Key: "$size", Value: 0}}}}}},
		{{Key: "$project", Value: bson.D{{Key: "derived_from", Value: 0}}}},
	}
}

// decidedPage pages one submitter's decided versions in one collection, newest submission first,
// and counts them. An empty submitter fails closed.
func decidedPage[T any](c context.Context, collection, submitterID string, start int64, limit int) ([]*T, int64, error) {
	if submitterID == "" {
		return nil, 0, ErrSubmitterRequired
	}
	start, limit = pageWindow(start, limit)
	pipeline := append(decidedPipeline(collection, submitterID), bson.D{{Key: "$facet", Value: bson.D{
		{Key: "items", Value: bson.A{
			bson.D{{Key: "$sort", Value: bson.D{{Key: "submitted_at", Value: -1}, {Key: "_id", Value: -1}}}},
			bson.D{{Key: "$skip", Value: start}},
			bson.D{{Key: "$limit", Value: limit}},
		}},
		{Key: "total", Value: bson.A{bson.D{{Key: "$count", Value: "n"}}}},
	}}})
	cur, err := database.Db.Collection(collection).Aggregate(c, pipeline)
	if err != nil {
		return nil, 0, err
	}
	var pages []struct {
		Items []*T `bson:"items"`
		Total []struct {
			N int64 `bson:"n"`
		} `bson:"total"`
	}
	if err := cur.All(c, &pages); err != nil {
		return nil, 0, err
	}
	if len(pages) == 0 || len(pages[0].Total) == 0 {
		return nil, 0, nil
	}
	return pages[0].Items, pages[0].Total[0].N, nil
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
// and accepted in full or in part. An empty submitterID is ErrSubmitterRequired.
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

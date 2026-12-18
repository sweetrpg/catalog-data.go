package data

import (
	"context"

	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// pageRelations holds the published publishers, studios and licenses that one page of volumes
// refers to, loaded with a fixed number of queries however many volumes the page has.
type pageRelations struct {
	publishers map[string]*vo.PublisherVO
	studios    map[string]*vo.StudioVO
	licenses   map[string]*vo.LicenseVO
}

// resolveRelationsForPage loads every publisher, studio and license the versions link to in two
// queries per kind, instead of two queries per link per volume.
func resolveRelationsForPage(c context.Context, versions []*models.VolumeVersion) (pageRelations, error) {
	var publisherIDs, studioIDs, licenseIDs []string
	for _, v := range versions {
		publisherIDs = append(publisherIDs, v.PublisherIds...)
		studioIDs = append(studioIDs, v.StudioIds...)
		licenseIDs = append(licenseIDs, v.LicenseIds...)
	}
	var out pageRelations
	var err error
	if out.publishers, err = publishedPublishers(c, publisherIDs); err != nil {
		return pageRelations{}, err
	}
	if out.studios, err = publishedStudios(c, studioIDs); err != nil {
		return pageRelations{}, err
	}
	if out.licenses, err = publishedLicenses(c, licenseIDs); err != nil {
		return pageRelations{}, err
	}
	return out, nil
}

// flatten builds a volume from the page's already-loaded relations; a link to a record that
// isn't published is left out, as in resolveVolumeRelations.
func (r pageRelations) flatten(meta *models.VolumeMeta, version *models.VolumeVersion) *vo.VolumeVO {
	publishers := make([]*vo.PublisherVO, 0, len(version.PublisherIds))
	for _, id := range version.PublisherIds {
		if p := r.publishers[id]; p != nil {
			publishers = append(publishers, p)
		}
	}
	studios := make([]*vo.StudioVO, 0, len(version.StudioIds))
	for _, id := range version.StudioIds {
		if s := r.studios[id]; s != nil {
			studios = append(studios, s)
		}
	}
	licenses := make([]*vo.LicenseVO, 0, len(version.LicenseIds))
	for _, id := range version.LicenseIds {
		if l := r.licenses[id]; l != nil {
			licenses = append(licenses, l)
		}
	}
	return buildVolume(meta, version, publishers, studios, licenses)
}

func publishedPublishers(c context.Context, ids []string) (map[string]*vo.PublisherVO, error) {
	found, err := publisherVersioning.getPublished(c, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*vo.PublisherVO, len(found))
	for id, mv := range found {
		out[id] = flattenPublisher(mv.Meta, mv.Version)
	}
	return out, nil
}

func publishedStudios(c context.Context, ids []string) (map[string]*vo.StudioVO, error) {
	found, err := studioVersioning.getPublished(c, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*vo.StudioVO, len(found))
	for id, mv := range found {
		out[id] = flattenStudio(mv.Meta, mv.Version)
	}
	return out, nil
}

func publishedLicenses(c context.Context, ids []string) (map[string]*vo.LicenseVO, error) {
	found, err := licenseVersioning.getPublished(c, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*vo.LicenseVO, len(found))
	for id, mv := range found {
		out[id] = flattenLicense(mv.Meta, mv.Version)
	}
	return out, nil
}

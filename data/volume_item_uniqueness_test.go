package data

import (
	"github.com/stretchr/testify/assert"
	"github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	modelcore "github.com/sweetrpg/model-core.go/vo"
)

func (suite *VolumeDataTestSuite) TestAddVolumeRefusesRepeatedTagName() {
	id, err := AddVolume(suite.T().Context(), &vo.VolumeVO{
		Title: "Tagged", Tags: []modelcore.TagVO{{Name: "Fantasy"}, {Name: " fantasy "}},
	})
	assert.ErrorIs(suite.T(), err, ErrDuplicateItem)
	assert.Nil(suite.T(), id)
}

func (suite *VolumeDataTestSuite) TestUpdateVolumeRefusesRepeatedPropertyNameAndValue() {
	_, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title: "Props", Properties: []modelcore.PropertyVO{{Name: "Level", Value: "1"}, {Name: "level", Value: "1"}},
	}, models.VersionStateSubmitted)
	assert.ErrorIs(suite.T(), err, ErrDuplicateItem)
}

func (suite *VolumeDataTestSuite) TestUpdateVolumeAllowsRepeatedPropertyNameWithDifferentValues() {
	version, err := UpdateVolume(suite.T().Context(), suite.seedVolumeID, &vo.VolumeVO{
		Title: "Props", Properties: []modelcore.PropertyVO{{Name: "Level", Value: "1"}, {Name: "Level", Value: "2"}},
	}, models.VersionStateSubmitted)
	assert.NoError(suite.T(), err)
	assert.NotNil(suite.T(), version)
}

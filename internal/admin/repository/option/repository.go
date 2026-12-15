package option

import "github.com/yeying-community/router/internal/admin/model"

func init() {
	model.BindOptionRepository(model.OptionRepository{
		AllOption:    All,
		UpdateOption: update,
	})
}

func All() ([]*model.Option, error) {
	var options []*model.Option
	err := model.DB.Find(&options).Error
	return options, err
}

func update(key string, value string) error {
	if err := model.DB.Save(&model.Option{Key: key, Value: value}).Error; err != nil {
		return err
	}
	return model.UpdateOptionMap(key, value)
}

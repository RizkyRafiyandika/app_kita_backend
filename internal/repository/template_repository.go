package repository

import (
	"app-kita/internal/model"

	"gorm.io/gorm"
)

// TemplateRepository mendefinisikan kontrak interface database layer
type TemplateRepository interface {
	FindAll() ([]model.TemplateModel, error)
	FindByID(id uint) (*model.TemplateModel, error)
	Create(data *model.TemplateModel) error
	Update(data *model.TemplateModel) error
	Delete(id uint) error
}

type templateRepository struct {
	db *gorm.DB
}

func NewTemplateRepository(db *gorm.DB) TemplateRepository {
	return &templateRepository{db: db}
}

func (r *templateRepository) FindAll() ([]model.TemplateModel, error) {
	var list []model.TemplateModel
	err := r.db.Find(&list).Error
	return list, err
}

func (r *templateRepository) FindByID(id uint) (*model.TemplateModel, error) {
	var data model.TemplateModel
	err := r.db.First(&data, id).Error
	if err != nil {
		return nil, err
	}
	return &data, nil
}

func (r *templateRepository) Create(data *model.TemplateModel) error {
	return r.db.Create(data).Error
}

func (r *templateRepository) Update(data *model.TemplateModel) error {
	return r.db.Save(data).Error
}

func (r *templateRepository) Delete(id uint) error {
	return r.db.Delete(&model.TemplateModel{}, id).Error
}

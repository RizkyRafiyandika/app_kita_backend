package service

import (
	"app-kita/internal/model"
	"app-kita/internal/repository"
	"errors"
)

// TemplateService mendefinisikan kontrak interface business logic layer
type TemplateService interface {
	GetAll() ([]model.TemplateModel, error)
	GetByID(id uint) (*model.TemplateModel, error)
	Create(req *model.CreateTemplateRequest) (*model.TemplateModel, error)
	Update(id uint, req *model.UpdateTemplateRequest) (*model.TemplateModel, error)
	Delete(id uint) error
}

type templateService struct {
	repo repository.TemplateRepository
}

func NewTemplateService(repo repository.TemplateRepository) TemplateService {
	return &templateService{repo: repo}
}

func (s *templateService) GetAll() ([]model.TemplateModel, error) {
	return s.repo.FindAll()
}

func (s *templateService) GetByID(id uint) (*model.TemplateModel, error) {
	return s.repo.FindByID(id)
}

func (s *templateService) Create(req *model.CreateTemplateRequest) (*model.TemplateModel, error) {
	if req.Name == "" {
		return nil, errors.New("field name tidak boleh kosong")
	}

	data := model.TemplateModel{
		Name: req.Name,
	}

	if err := s.repo.Create(&data); err != nil {
		return nil, err
	}
	return &data, nil
}

func (s *templateService) Update(id uint, req *model.UpdateTemplateRequest) (*model.TemplateModel, error) {
	data, err := s.repo.FindByID(id)
	if err != nil {
		return nil, errors.New("data tidak ditemukan")
	}

	if req.Name != "" {
		data.Name = req.Name
	}

	if err := s.repo.Update(data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *templateService) Delete(id uint) error {
	_, err := s.repo.FindByID(id)
	if err != nil {
		return errors.New("data tidak ditemukan")
	}
	return s.repo.Delete(id)
}

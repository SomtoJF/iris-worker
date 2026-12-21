package sqldb

import (
	"context"
	"errors"
	"time"

	"github.com/SomtoJF/iris-api/model"
	"gorm.io/gorm"
)

type CoverLetter = model.CoverLetter
type CoverLetterStatus = model.CoverLetterStatus

const (
	CoverLetterStatusProcessing = model.CoverLetterStatusProcessing
	CoverLetterStatusReady      = model.CoverLetterStatusReady
	CoverLetterStatusFailed     = model.CoverLetterStatusFailed
)

type GetCoverLetterInput struct {
	IdCoverLetter uint `json:"id_cover_letter"`
}

func (a *Activity) GetCoverLetter(ctx context.Context, input GetCoverLetterInput) (CoverLetter, error) {
	var coverLetter CoverLetter
	if err := a.db.Where("id_cover_letter = ?", input.IdCoverLetter).First(&coverLetter).Error; err != nil {
		return CoverLetter{}, err
	}
	return coverLetter, nil
}

type GetCoverLetterCompanyInput struct {
	IdCoverLetter    uint
	IdJobApplication *uint
	IdUser           uint
}

type CoverLetterCompany struct {
	CompanyMatch
	ResearchExpiry time.Time
}

func (a *Activity) GetCoverLetterCompany(ctx context.Context, input GetCoverLetterCompanyInput) (*CoverLetterCompany, error) {
	db := a.db.WithContext(ctx)
	owner := db.Model(&CoverLetter{}).Where("id_cover_letter = ? AND id_job_application IS NULL", input.IdCoverLetter)
	if input.IdJobApplication != nil {
		owner = db.Model(&JobApplication{}).Where("id_job_application = ?", *input.IdJobApplication)
	}
	owner = owner.Select("id_company").Where("id_user = ? AND deleted_at IS NULL", input.IdUser)
	var company model.Company
	err := db.Where("id_company = (?) AND deleted_at IS NULL", owner).Take(&company).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &CoverLetterCompany{
		CompanyMatch:   CompanyMatch{ID: company.IdCompany, CompanyDetails: companyDetails(company)},
		ResearchExpiry: company.ResearchExpiry,
	}, nil
}

type LinkCoverLetterCompanyInput struct {
	IdCoverLetter uint
	IdUser        uint
	CompanyID     uint
	WorkflowID    string
}

func (a *Activity) LinkCoverLetterCompany(ctx context.Context, input LinkCoverLetterCompanyInput) error {
	result := a.db.WithContext(ctx).Model(&CoverLetter{}).
		Where("id_cover_letter = ? AND id_user = ? AND deleted_at IS NULL AND id_job_application IS NULL", input.IdCoverLetter, input.IdUser).
		Where("workflow_id = ?", input.WorkflowID).
		Where("EXISTS (SELECT 1 FROM company WHERE id_company = ? AND deleted_at IS NULL)", input.CompanyID).
		UpdateColumn("id_company", input.CompanyID)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

type UpsertCoverLetterInput struct {
	IdUser           uint              `json:"id_user"`
	IdJobApplication uint              `json:"id_job_application"`
	IdResume         uint              `json:"id_resume"`
	JobTitle         string            `json:"job_title"`
	CompanyName      string            `json:"company_name"`
	JobDescription   string            `json:"job_description"`
	Url              string            `json:"url"`
	Body             string            `json:"body"`
	Status           CoverLetterStatus `json:"status"`
}

func (a *Activity) UpsertCoverLetter(ctx context.Context, input UpsertCoverLetterInput) error {
	jobAppID := input.IdJobApplication
	body := input.Body
	status := input.Status
	if status == "" {
		status = CoverLetterStatusReady
	}

	var coverLetter CoverLetter
	err := a.db.Where("id_job_application = ?", input.IdJobApplication).First(&coverLetter).Error
	switch {
	case err == nil:
		return a.db.Model(&coverLetter).Updates(map[string]any{
			"id_resume":       input.IdResume,
			"job_title":       input.JobTitle,
			"company_name":    input.CompanyName,
			"job_description": input.JobDescription,
			"url":             input.Url,
			"body":            &body,
			"status":          status,
		}).Error
	case errors.Is(err, gorm.ErrRecordNotFound):
		coverLetter = CoverLetter{
			UserId:           input.IdUser,
			ResumeId:         input.IdResume,
			JobApplicationId: &jobAppID,
			JobTitle:         input.JobTitle,
			CompanyName:      input.CompanyName,
			JobDescription:   input.JobDescription,
			Url:              input.Url,
			Body:             &body,
			Status:           status,
		}
		return a.db.Create(&coverLetter).Error
	default:
		return err
	}
}

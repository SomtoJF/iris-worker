package sqldb

import (
	"context"
	"strings"
	"time"

	"github.com/SomtoJF/iris-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CompanyDetails struct {
	CompanyName string `json:"companyName"`
	Domain      string `json:"domain"`
	Description string `json:"description"`
}

type CompanyMatch struct {
	ID uint `json:"id"`
	CompanyDetails
}

type SearchCompanyInput struct {
	CompanyName  string    `json:"companyName"`
	ExpiresAfter time.Time `json:"expiresAfter"`
}

func (a *Activity) SearchCompany(ctx context.Context, input SearchCompanyInput) ([]CompanyMatch, error) {
	name := strings.TrimSpace(input.CompanyName)
	var companies []model.Company
	err := a.db.WithContext(ctx).
		Where(`deleted_at IS NULL AND id_company IN (
			SELECT id_company FROM company
				WHERE deleted_at IS NULL AND lower(btrim(company_name)) = lower(?)
			UNION ALL
			SELECT id_company FROM company_alias WHERE alias = lower(?)
		)`, name, name).
		Order("id_company").
		Limit(2).
		Find(&companies).Error
	if err != nil {
		return nil, err
	}

	// An expired match still makes the name ambiguous when another company uses it.
	if len(companies) != 1 || !companies[0].ResearchExpiry.After(input.ExpiresAfter) {
		return []CompanyMatch{}, nil
	}
	company := companies[0]
	return []CompanyMatch{{ID: company.IdCompany, CompanyDetails: companyDetails(company)}}, nil
}

type SaveApplicationCompanyInput struct {
	IdJobApplication uint
	IdUser           uint
	CachedCompanyID  uint
	Researched       *CompanyDetails
	LookupTime       time.Time
	ResearchExpiry   time.Time
}

type SaveResearchedCompanyInput struct {
	PostingCompanyName string
	Company            CompanyDetails
	LookupTime         time.Time
	ResearchExpiry     time.Time
}

func (a *Activity) SaveResearchedCompany(ctx context.Context, input SaveResearchedCompanyInput) (CompanyMatch, error) {
	var company model.Company
	err := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		company, err = saveResearchedCompany(tx, input)
		return err
	})
	if err != nil {
		return CompanyMatch{}, err
	}
	return CompanyMatch{ID: company.IdCompany, CompanyDetails: companyDetails(company)}, nil
}

func (a *Activity) SaveApplicationCompany(ctx context.Context, input SaveApplicationCompanyInput) (CompanyDetails, error) {
	var company model.Company
	err := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var application JobApplication
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id_job_application", "company_name").
			Where("id_job_application = ? AND id_user = ? AND deleted_at IS NULL", input.IdJobApplication, input.IdUser).
			Take(&application).Error; err != nil {
			return err
		}

		var err error
		if input.Researched != nil {
			company, err = saveResearchedCompany(tx, SaveResearchedCompanyInput{
				PostingCompanyName: application.CompanyName, Company: *input.Researched,
				LookupTime: input.LookupTime, ResearchExpiry: input.ResearchExpiry,
			})
		} else {
			err = tx.Clauses(clause.Locking{Strength: "SHARE"}).
				Where("id_company = ? AND deleted_at IS NULL AND research_expiry > ?", input.CachedCompanyID, input.LookupTime).
				Take(&company).Error
		}
		if err != nil {
			return err
		}

		return tx.Model(&application).
			Where("id_company IS DISTINCT FROM ?", company.IdCompany).
			Update("id_company", company.IdCompany).Error
	})
	if err != nil {
		return CompanyDetails{}, err
	}
	return companyDetails(company), nil
}

func saveResearchedCompany(tx *gorm.DB, input SaveResearchedCompanyInput) (model.Company, error) {
	company, err := upsertResearchedCompany(tx, input)
	if err != nil {
		return model.Company{}, err
	}

	if err := tx.Exec(`
		INSERT INTO company_alias (id_company, alias)
		SELECT ?, lower(name) FROM (VALUES (CAST(? AS text)), (CAST(? AS text))) AS names(name)
		WHERE name <> ''
		ON CONFLICT (id_company, alias) DO NOTHING
	`, company.IdCompany, strings.TrimSpace(input.PostingCompanyName), strings.TrimSpace(input.Company.CompanyName)).Error; err != nil {
		return model.Company{}, err
	}
	return company, nil
}

func upsertResearchedCompany(tx *gorm.DB, input SaveResearchedCompanyInput) (model.Company, error) {
	company := model.Company{
		CompanyName:    input.Company.CompanyName,
		Domain:         input.Company.Domain,
		Description:    input.Company.Description,
		ResearchExpiry: input.ResearchExpiry,
	}
	result := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "domain"}},
		DoUpdates: clause.AssignmentColumns([]string{"company_name", "description", "research_expiry", "updated_at"}),
		Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "company.deleted_at IS NULL AND company.research_expiry <= ?", Vars: []any{input.LookupTime}}}},
	}, clause.Returning{}).Create(&company)
	if result.Error != nil {
		return model.Company{}, result.Error
	}
	if result.RowsAffected == 0 {
		err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("domain = ? AND deleted_at IS NULL", company.Domain).
			Take(&company).Error
		return company, err
	}
	return company, nil
}

func companyDetails(company model.Company) CompanyDetails {
	return CompanyDetails{CompanyName: company.CompanyName, Domain: company.Domain, Description: company.Description}
}

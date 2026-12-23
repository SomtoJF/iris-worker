package sqldb

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/SomtoJF/iris-api/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type JobSearchPosting struct {
	LocationUnverified bool   `json:"location_unverified,omitempty"`
	ID                 uint   `json:"id,omitempty"`
	Title              string `json:"title"`
	URL                string `json:"url"`
	CompanyName        string `json:"company_name"`
	CompanyDomain      string `json:"company_domain,omitempty"`
	IndexedSnippet     string `json:"indexed_snippet"`
	DatePosted         string `json:"date_posted"`
}

type SaveJobSearchInput struct {
	TrackStatus bool
	RunID       uuid.UUID
	UserID      uint
	SearchText  string
	Location    string
	DateCutoff  string
	StartedAt   time.Time
	Jobs        []JobSearchPosting
}

func (a *Activity) SaveJobSearch(ctx context.Context, input SaveJobSearchInput) ([]JobSearchPosting, error) {
	run := model.JobSearchRun{
		IdExternal: input.RunID, UserID: input.UserID, SearchText: input.SearchText,
		Location: input.Location, CreatedAt: input.StartedAt,
	}
	if input.DateCutoff != "" {
		run.DateCutoff = &input.DateCutoff
	}
	var jobs []JobSearchPosting
	err := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if input.TrackStatus {
			if err := finishTrackedJobSearch(tx, &run, input); err != nil {
				return err
			}
		} else if err := saveUntrackedJobSearch(tx, &run, input); err != nil {
			return err
		}
		var results []model.JobSearchResult
		if err := tx.Preload("Company", "deleted_at IS NULL").
			Where("id_job_search_run = ?", run.IdJobSearchRun).Order("id_job_search_result").Find(&results).Error; err != nil {
			return err
		}
		jobs = storedJobSearchPostings(results)
		return nil
	})
	return jobs, err
}

func finishTrackedJobSearch(tx *gorm.DB, run *model.JobSearchRun, input SaveJobSearchInput) error {
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id_external = ? AND id_user = ?", input.RunID, input.UserID).Take(run).Error; err != nil {
		return err
	}
	switch run.Status {
	case model.JobSearchRunStatusCompleted:
		return nil
	case model.JobSearchRunStatusProcessing:
		if err := saveJobSearchPostings(tx, run.IdJobSearchRun, input); err != nil {
			return err
		}
		return tx.Model(run).Update("status", model.JobSearchRunStatusCompleted).Error
	default:
		return fmt.Errorf("job search run %s is %s", input.RunID, run.Status)
	}
}

func saveUntrackedJobSearch(tx *gorm.DB, run *model.JobSearchRun, input SaveJobSearchInput) error {
	run.Status = model.JobSearchRunStatusCompleted
	insert := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id_external"}}, DoNothing: true,
	}).Create(run)
	if insert.Error != nil {
		return insert.Error
	}
	if insert.RowsAffected == 0 {
		return tx.Where("id_external = ? AND id_user = ?", input.RunID, input.UserID).Take(run).Error
	}
	return saveJobSearchPostings(tx, run.IdJobSearchRun, input)
}

func (a *Activity) FailJobSearch(ctx context.Context, runID uuid.UUID, userID uint) error {
	return a.db.WithContext(ctx).Model(&model.JobSearchRun{}).
		Where("id_external = ? AND id_user = ? AND status = ?", runID, userID, model.JobSearchRunStatusProcessing).
		Update("status", model.JobSearchRunStatusFailed).Error
}

func saveJobSearchPostings(tx *gorm.DB, runID uint, input SaveJobSearchInput) error {
	if len(input.Jobs) == 0 {
		return nil
	}
	names := make([]string, 0, len(input.Jobs))
	for _, job := range input.Jobs {
		names = append(names, companyLookupKey(job.CompanyName))
	}
	matches, err := findJobSearchCompanies(tx, names, input.StartedAt)
	if err != nil {
		return err
	}
	results := make([]model.JobSearchResult, 0, len(input.Jobs))
	for _, job := range input.Jobs {
		result := model.JobSearchResult{
			JobSearchRunID: runID, Title: job.Title, URL: job.URL,
			CompanyName: job.CompanyName, IndexedSnippet: job.IndexedSnippet, LocationUnverified: job.LocationUnverified,
		}
		if match, ok := matches[companyLookupKey(job.CompanyName)]; ok {
			result.CompanyID = &match.ID
		}
		if parsed, err := time.Parse(time.DateOnly, job.DatePosted); err == nil {
			result.DatePosted = &parsed
		}
		results = append(results, result)
	}
	return tx.Create(&results).Error
}

func companyLookupKey(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func findJobSearchCompanies(tx *gorm.DB, names []string, asOf time.Time) (map[string]CompanyMatch, error) {
	type candidate struct {
		Name           string
		CompanyID      uint
		Domain         string
		ResearchExpiry time.Time
	}
	var candidates []candidate
	err := tx.Raw(`
		SELECT matched.name, company.id_company AS company_id, company.domain, company.research_expiry
		FROM (
			SELECT lower(btrim(company_name)) AS name, id_company
			FROM company WHERE deleted_at IS NULL AND lower(btrim(company_name)) IN ?
			UNION
			SELECT alias AS name, id_company FROM company_alias WHERE alias IN ?
		) AS matched
		JOIN company ON company.id_company = matched.id_company AND company.deleted_at IS NULL
	`, names, names).Scan(&candidates).Error
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(names))
	matches := make(map[string]CompanyMatch, len(names))
	for _, row := range candidates {
		counts[row.Name]++
		if counts[row.Name] > 1 {
			delete(matches, row.Name)
		} else if row.ResearchExpiry.After(asOf) {
			matches[row.Name] = CompanyMatch{ID: row.CompanyID, CompanyDetails: CompanyDetails{Domain: row.Domain}}
		}
	}
	return matches, nil
}

func storedJobSearchPostings(results []model.JobSearchResult) []JobSearchPosting {
	postings := make([]JobSearchPosting, 0, len(results))
	for _, row := range results {
		job := JobSearchPosting{
			ID: row.IdJobSearchResult, Title: row.Title, URL: row.URL,
			CompanyName: row.CompanyName, IndexedSnippet: row.IndexedSnippet, LocationUnverified: row.LocationUnverified,
		}
		if row.DatePosted != nil {
			job.DatePosted = row.DatePosted.Format(time.DateOnly)
		}
		if row.Company != nil {
			job.CompanyDomain = row.Company.Domain
		}
		postings = append(postings, job)
	}
	return postings
}

type LinkJobSearchCompanyInput struct {
	RunID     uuid.UUID
	UserID    uint
	JobIDs    []uint
	CompanyID uint
}

func (a *Activity) LinkJobSearchCompany(ctx context.Context, input LinkJobSearchCompanyInput) error {
	return a.db.WithContext(ctx).Model(&model.JobSearchResult{}).
		Where("id_job_search_result IN ? AND id_company IS NULL", input.JobIDs).
		Where("id_job_search_run IN (SELECT id_job_search_run FROM job_search_run WHERE id_external = ? AND id_user = ?)", input.RunID, input.UserID).
		Where("EXISTS (SELECT 1 FROM company WHERE id_company = ? AND deleted_at IS NULL)", input.CompanyID).
		Update("id_company", input.CompanyID).Error
}

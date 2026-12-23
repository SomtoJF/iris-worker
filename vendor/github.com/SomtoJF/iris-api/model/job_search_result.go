package model

import (
	"time"

	"github.com/google/uuid"
)

type JobSearchResult struct {
	IdJobSearchResult  uint         `gorm:"primaryKey;autoIncrement;column:id_job_search_result"`
	IdExternal         uuid.UUID    `gorm:"unique;type:uuid;not null;default:gen_random_uuid()" json:"id"`
	JobSearchRunID     uint         `gorm:"column:id_job_search_run;not null;uniqueIndex:idx_job_search_result_run_url,priority:1"`
	JobSearchRun       JobSearchRun `gorm:"foreignKey:JobSearchRunID;references:IdJobSearchRun;constraint:OnDelete:CASCADE"`
	CompanyID          *uint        `gorm:"column:id_company;index"`
	Company            *Company     `gorm:"foreignKey:CompanyID;references:IdCompany;constraint:OnDelete:SET NULL"`
	URL                string       `gorm:"column:url;type:text;not null;uniqueIndex:idx_job_search_result_run_url,priority:2"`
	Title              string       `gorm:"column:title;type:text;not null"`
	CompanyName        string       `gorm:"column:company_name;type:text;not null"`
	LocationUnverified bool         `gorm:"column:location_unverified;not null;default:false"`
	IndexedSnippet     string       `gorm:"column:indexed_snippet;type:text;not null"`
	DatePosted         *time.Time   `gorm:"column:date_posted;type:date"`
	CreatedAt          time.Time    `gorm:"type:timestamptz;not null;default:CURRENT_TIMESTAMP"`
	UpdatedAt          time.Time    `gorm:"type:timestamptz;not null;default:CURRENT_TIMESTAMP;autoUpdateTime"`
}

func (JobSearchResult) TableName() string {
	return "job_search_result"
}

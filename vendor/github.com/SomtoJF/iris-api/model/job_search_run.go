package model

import (
	"time"

	"github.com/google/uuid"
)

type JobSearchRunStatus string

const (
	JobSearchRunStatusProcessing JobSearchRunStatus = "processing"
	JobSearchRunStatusCompleted  JobSearchRunStatus = "completed"
	JobSearchRunStatusFailed     JobSearchRunStatus = "failed"
)

type JobSearchRun struct {
	IdJobSearchRun uint               `gorm:"primaryKey;autoIncrement;column:id_job_search_run"`
	IdExternal     uuid.UUID          `gorm:"unique;type:uuid;not null;default:gen_random_uuid()" json:"id"`
	UserID         uint               `gorm:"column:id_user;not null;index"`
	User           User               `gorm:"foreignKey:UserID;references:IdUser;constraint:OnDelete:CASCADE"`
	Status         JobSearchRunStatus `gorm:"column:status;type:varchar(50);not null;default:completed"`
	SearchText     string             `gorm:"column:search_text;type:text;not null"`
	Location       string             `gorm:"column:location;type:text;not null"`
	DateCutoff     *string            `gorm:"column:date_cutoff;type:text"`
	Results        []JobSearchResult  `gorm:"foreignKey:JobSearchRunID;references:IdJobSearchRun;constraint:OnDelete:CASCADE"`
	CreatedAt      time.Time          `gorm:"type:timestamptz;not null;default:CURRENT_TIMESTAMP"`
	UpdatedAt      time.Time          `gorm:"type:timestamptz;not null;default:CURRENT_TIMESTAMP;autoUpdateTime"`
}

func (JobSearchRun) TableName() string {
	return "job_search_run"
}

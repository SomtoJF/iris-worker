package model

import (
	"time"

	"github.com/google/uuid"
)

type Company struct {
	IdCompany      uint       `gorm:"primaryKey;autoIncrement;column:id_company" json:"-"`
	IdExternal     uuid.UUID  `gorm:"unique;type:uuid;default:gen_random_uuid()" json:"id"`
	CompanyName    string     `gorm:"column:company_name;type:text;not null"`
	Domain         string     `gorm:"column:domain;type:varchar(253);not null;unique;check:chk_company_domain,domain ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?([.][a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$'"`
	Description    string     `gorm:"column:description;type:text;not null;default:''"`
	ResearchExpiry time.Time  `gorm:"column:research_expiry;type:timestamptz;not null"`
	CreatedAt      time.Time  `gorm:"default:CURRENT_TIMESTAMP"`
	UpdatedAt      time.Time  `gorm:"default:CURRENT_TIMESTAMP;autoUpdateTime"`
	DeletedAt      *time.Time `gorm:"index;default:NULL"`
}

func (Company) TableName() string {
	return "company"
}

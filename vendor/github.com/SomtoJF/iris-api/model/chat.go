package model

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Chat struct {
	IdChat           uint            `gorm:"primaryKey;autoIncrement;column:id_chat" json:"-"`
	IdExternal       uuid.UUID       `gorm:"unique;type:uuid;default:gen_random_uuid()" json:"id"`
	UserId           uint            `gorm:"column:id_user;not null;uniqueIndex:idx_chat_unlinked_user,where:id_job_application IS NULL;uniqueIndex:idx_chat_user_application,priority:1"`
	User             User            `gorm:"foreignKey:UserId;references:IdUser"`
	JobApplicationId *uint           `gorm:"column:id_job_application;uniqueIndex:idx_chat_user_application,priority:2"`
	JobApplication   *JobApplication `gorm:"foreignKey:UserId,JobApplicationId;references:UserId,IdJobApplication"`
	CreatedAt        time.Time       `gorm:"not null;default:CURRENT_TIMESTAMP"`
	UpdatedAt        time.Time       `gorm:"not null;default:CURRENT_TIMESTAMP;autoUpdateTime"`
	DeletedAt        gorm.DeletedAt  `gorm:"index"`
}

func (Chat) TableName() string {
	return "chat"
}

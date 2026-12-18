package model

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type ChatMessage struct {
	IdChatMessage uint           `gorm:"primaryKey;autoIncrement;column:id_chat_message" json:"-"`
	IdExternal    uuid.UUID      `gorm:"unique;type:uuid;default:gen_random_uuid()" json:"id"`
	ChatId        uint           `gorm:"column:id_chat;not null;index"`
	Chat          Chat           `gorm:"foreignKey:ChatId;references:IdChat"`
	MessageText   string         `gorm:"column:message_text;type:text;not null"`
	IsUser        bool           `gorm:"column:is_user;not null"`
	CreatedAt     time.Time      `gorm:"not null;default:CURRENT_TIMESTAMP"`
	UpdatedAt     time.Time      `gorm:"not null;default:CURRENT_TIMESTAMP;autoUpdateTime"`
	DeletedAt     gorm.DeletedAt `gorm:"index"`
}

func (ChatMessage) TableName() string {
	return "chat_message"
}

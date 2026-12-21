package sqldb

import (
	"context"
	"errors"

	"github.com/SomtoJF/iris-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ResumeCandidate struct {
	ID      uint `gorm:"column:id_resume"`
	Content string
}

type ResumeSelectionStore struct {
	db *gorm.DB
}

func NewResumeSelectionStore(db *gorm.DB) *ResumeSelectionStore {
	return &ResumeSelectionStore{db: db}
}

func (s *ResumeSelectionStore) ListResumeCandidates(ctx context.Context, userID uint) ([]ResumeCandidate, error) {
	var resumes []ResumeCandidate
	err := liveUserResumes(s.db.WithContext(ctx), userID).
		Select("id_resume", "content").Order("id_resume").Find(&resumes).Error
	return resumes, err
}

// AssignApplicationResume honors resume changes made after initiation began. It
// also checks availability again after the model call and on activity retries.
func (s *ResumeSelectionStore) AssignApplicationResume(ctx context.Context, userID, applicationID, fallbackID, selectedID uint) (uint, error) {
	var resumeID uint
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var application model.JobApplication
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id_job_application", "id_resume").
			Where("id_job_application = ? AND id_user = ? AND deleted_at IS NULL", applicationID, userID).
			Take(&application).Error; err != nil {
			return err
		}

		if application.ResumeId != fallbackID {
			var err error
			resumeID, err = findLiveResume(tx, userID, application.ResumeId)
			return err
		}

		id, err := resolveLiveResume(tx, userID, selectedID, fallbackID)
		if err != nil {
			return err
		}
		resumeID = id
		if id == application.ResumeId {
			return nil
		}
		return tx.Model(&application).Update("id_resume", id).Error
	})
	return resumeID, err
}

func (s *ResumeSelectionStore) AssignCoverLetterResume(ctx context.Context, userID, coverLetterID uint, workflowID string, fallbackID, selectedID uint) (uint, error) {
	var resumeID uint
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var letter model.CoverLetter
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id_cover_letter", "id_resume").
			Where("id_cover_letter = ? AND id_user = ? AND deleted_at IS NULL AND id_job_application IS NULL", coverLetterID, userID).
			Where("workflow_id = ? AND status = ?", workflowID, model.CoverLetterStatusProcessing).
			Take(&letter).Error; err != nil {
			return err
		}
		if letter.ResumeId != fallbackID {
			var err error
			resumeID, err = findLiveResume(tx, userID, letter.ResumeId)
			return err
		}
		id, err := resolveLiveResume(tx, userID, selectedID, fallbackID)
		if err != nil {
			return err
		}
		resumeID = id
		if id == letter.ResumeId {
			return nil
		}
		return tx.Model(&letter).Update("id_resume", id).Error
	})
	return resumeID, err
}

func liveUserResumes(db *gorm.DB, userID uint) *gorm.DB {
	return db.Model(&model.Resume{}).Where("id_user = ? AND deleted_at IS NULL", userID)
}

func resolveLiveResume(tx *gorm.DB, userID, selectedID, fallbackID uint) (uint, error) {
	for _, id := range []uint{selectedID, fallbackID} {
		if id == 0 {
			continue
		}
		id, err := findLiveResume(tx, userID, id)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return id, err
		}
	}
	var resume model.Resume
	err := liveUserResumes(tx, userID).Clauses(clause.Locking{Strength: "SHARE"}).
		Select("id_resume").Order("is_active DESC NULLS LAST, created_at DESC, id_resume DESC").Take(&resume).Error
	return resume.IdResume, err
}

func findLiveResume(tx *gorm.DB, userID, resumeID uint) (uint, error) {
	var resume model.Resume
	err := liveUserResumes(tx, userID).Clauses(clause.Locking{Strength: "SHARE"}).
		Select("id_resume").Where("id_resume = ?", resumeID).Take(&resume).Error
	return resume.IdResume, err
}

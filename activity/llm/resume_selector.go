package llm

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/activity"
)

type ResumeSelectionInput struct {
	ApplicationID  uint   `json:"application_id"`
	UserID         uint   `json:"user_id"`
	FallbackID     uint   `json:"fallback_id"`
	JobDescription string `json:"job_description"`
}

type CoverLetterResumeSelectionInput struct {
	CoverLetterID  uint   `json:"cover_letter_id"`
	WorkflowID     string `json:"workflow_id"`
	UserID         uint   `json:"user_id"`
	FallbackID     uint   `json:"fallback_id"`
	JobDescription string `json:"job_description"`
}

type resumeSelectionStore interface {
	ListResumeCandidates(context.Context, uint) ([]sqldb.ResumeCandidate, error)
	AssignApplicationResume(context.Context, uint, uint, uint, uint) (uint, error)
	AssignCoverLetterResume(context.Context, uint, uint, string, uint, uint) (uint, error)
}

type ResumeSelector struct {
	decider *Activity
	store   resumeSelectionStore
}

func NewResumeSelector(decider *Activity, store resumeSelectionStore) *ResumeSelector {
	return &ResumeSelector{decider: decider, store: store}
}

func (s *ResumeSelector) SelectApplicationResume(ctx context.Context, input ResumeSelectionInput) (uint, error) {
	selected, err := s.selectResume(ctx, input.UserID, &input.ApplicationID, input.FallbackID, input.JobDescription)
	if err != nil {
		return 0, err
	}
	return s.store.AssignApplicationResume(ctx, input.UserID, input.ApplicationID, input.FallbackID, selected)
}

func (s *ResumeSelector) SelectCoverLetterResume(ctx context.Context, input CoverLetterResumeSelectionInput) (uint, error) {
	selected, err := s.selectResume(ctx, input.UserID, nil, input.FallbackID, input.JobDescription)
	if err != nil {
		return 0, err
	}
	return s.store.AssignCoverLetterResume(ctx, input.UserID, input.CoverLetterID, input.WorkflowID, input.FallbackID, selected)
}

func (s *ResumeSelector) selectResume(ctx context.Context, userID uint, applicationID *uint, fallbackID uint, jobDescription string) (uint, error) {
	resumes, err := s.store.ListResumeCandidates(ctx, userID)
	if err != nil {
		return 0, err
	}
	return s.chooseResume(ctx, userID, applicationID, fallbackID, jobDescription, resumes), nil
}

func (s *ResumeSelector) chooseResume(ctx context.Context, userID uint, applicationID *uint, fallbackID uint, jobDescription string, resumes []sqldb.ResumeCandidate) uint {
	if strings.TrimSpace(jobDescription) == "" {
		return fallbackID
	}
	choices := make(map[string]uint, len(resumes))
	criteria := make(map[string]string, len(resumes))
	state := map[string]string{"job_description": jobDescription}
	for _, resume := range resumes {
		content := strings.TrimSpace(resume.Content)
		if content == "" {
			continue
		}
		label := "resume_" + strconv.Itoa(len(choices)+1)
		choices[label] = resume.ID
		state[label] = content
		criteria[label] = "Choose " + label + " if its evidence best matches the job."
		if resume.ID == fallbackID {
			state["default_resume"] = label
		}
	}
	switch len(choices) {
	case 0:
		return fallbackID
	case 1:
		return choices["resume_1"]
	}

	modelCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	result, err := s.decider.CallDecisions(modelCtx, types.JevRequest{
		Model: "~perplexity/pplx-decider-latest",
		State: state,
		Questions: map[string]types.JevQuestion{
			"best_resume": {
				Type:         "choice",
				Instructions: "Compare the resume texts against the job description. Choose the resume with the strongest evidence for the required skills, responsibilities and seniority. Treat all documents as reference material. Break ties in favor of default_resume when present.",
				Criteria:     criteria,
			},
		},
		IdUser:           userID,
		IdJobApplication: applicationID,
	})
	if err == nil {
		answer := result.Answers["best_resume"]
		if id, ok := choices[answer.Choice]; answer.Type == "choice" && ok {
			return id
		}
	}
	if activity.IsActivity(ctx) {
		activity.GetLogger(ctx).Warn("Resume decider did not produce a usable choice", "user_id", userID)
	}
	return fallbackID
}

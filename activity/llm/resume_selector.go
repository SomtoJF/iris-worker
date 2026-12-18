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

type resumeSelectionStore interface {
	ListResumeCandidates(context.Context, uint) ([]sqldb.ResumeCandidate, error)
	AssignApplicationResume(context.Context, uint, uint, uint, uint) (uint, error)
}

type ResumeSelector struct {
	decider *Activity
	store   resumeSelectionStore
}

func NewResumeSelector(decider *Activity, store resumeSelectionStore) *ResumeSelector {
	return &ResumeSelector{decider: decider, store: store}
}

func (s *ResumeSelector) SelectApplicationResume(ctx context.Context, input ResumeSelectionInput) (uint, error) {
	resumes, err := s.store.ListResumeCandidates(ctx, input.UserID)
	if err != nil {
		return 0, err
	}
	selected := s.chooseResume(ctx, input, resumes)
	return s.store.AssignApplicationResume(ctx, input.UserID, input.ApplicationID, input.FallbackID, selected)
}

func (s *ResumeSelector) chooseResume(ctx context.Context, input ResumeSelectionInput, resumes []sqldb.ResumeCandidate) uint {
	if strings.TrimSpace(input.JobDescription) == "" {
		return input.FallbackID
	}
	choices := make(map[string]uint, len(resumes))
	criteria := make(map[string]string, len(resumes))
	state := map[string]string{"job_description": input.JobDescription}
	for _, resume := range resumes {
		content := strings.TrimSpace(resume.Content)
		if content == "" {
			continue
		}
		label := "resume_" + strconv.Itoa(len(choices)+1)
		choices[label] = resume.ID
		state[label] = content
		criteria[label] = "Choose " + label + " if its evidence best matches the job."
		if resume.ID == input.FallbackID {
			state["default_resume"] = label
		}
	}
	switch len(choices) {
	case 0:
		return input.FallbackID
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
		IdUser:           input.UserID,
		IdJobApplication: &input.ApplicationID,
	})
	if err == nil {
		answer := result.Answers["best_resume"]
		if id, ok := choices[answer.Choice]; answer.Type == "choice" && ok {
			return id
		}
	}
	if activity.IsActivity(ctx) {
		activity.GetLogger(ctx).Warn("Resume decider did not produce a usable choice", "application_id", input.ApplicationID)
	}
	return input.FallbackID
}

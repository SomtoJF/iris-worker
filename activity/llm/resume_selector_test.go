package llm

import (
	"context"
	"errors"
	"testing"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"github.com/stretchr/testify/require"
)

type resumeDeciderStub struct {
	types.AIPI
	req      *types.JevRequest
	decision string
	err      error
}

func (s *resumeDeciderStub) GetDecisionsCompletion(_ context.Context, req types.JevRequest) (types.JevResponse, error) {
	s.req = &req
	return types.JevResponse{Answers: map[string]types.JevAnswer{
		"best_resume": {Type: "choice", Choice: s.decision},
	}}, s.err
}

type resumeStoreStub struct {
	candidates []sqldb.ResumeCandidate
	assigned   uint
}

func (s *resumeStoreStub) ListResumeCandidates(_ context.Context, _ uint) ([]sqldb.ResumeCandidate, error) {
	return s.candidates, nil
}

func (s *resumeStoreStub) AssignApplicationResume(_ context.Context, _, _, _, selectedID uint) (uint, error) {
	s.assigned = selectedID
	return selectedID, nil
}

func (s *resumeStoreStub) AssignCoverLetterResume(_ context.Context, _, _ uint, _ string, _, selectedID uint) (uint, error) {
	s.assigned = selectedID
	return selectedID, nil
}

func TestSelectCoverLetterResume(t *testing.T) {
	decider := &resumeDeciderStub{decision: "resume_2"}
	store := &resumeStoreStub{candidates: []sqldb.ResumeCandidate{
		{ID: 5, Content: "Product portfolio"},
		{ID: 7, Content: "Go and Postgres"},
	}}
	selector := NewResumeSelector(NewActivity(decider), store)
	id, err := selector.SelectCoverLetterResume(context.Background(), CoverLetterResumeSelectionInput{
		CoverLetterID: 2, WorkflowID: "cover-letter-test", UserID: 8, FallbackID: 5, JobDescription: "Backend engineer",
	})
	require.NoError(t, err)
	require.Equal(t, uint(7), id)
	require.Equal(t, id, store.assigned)
	require.NotNil(t, decider.req)
	require.Nil(t, decider.req.IdJobApplication)
}

func TestSelectApplicationResume(t *testing.T) {
	candidates := []sqldb.ResumeCandidate{
		{ID: 5, Content: "Product portfolio"},
		{ID: 6, Content: "  "},
		{ID: 7, Content: "Go and Postgres"},
	}
	for _, tt := range []struct {
		name       string
		candidates []sqldb.ResumeCandidate
		choice     string
		modelErr   error
		want       uint
		callModel  bool
	}{
		{"best match", candidates, "resume_2", nil, 7, true},
		{"unknown option", candidates, "resume_3", nil, 5, true},
		{"model unavailable", candidates, "", errors.New("unavailable"), 5, true},
		{"single readable resume", candidates[1:], "", nil, 7, false},
		{"no readable resumes", candidates[1:2], "", nil, 5, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			decider := &resumeDeciderStub{decision: tt.choice, err: tt.modelErr}
			store := &resumeStoreStub{candidates: tt.candidates}
			selector := NewResumeSelector(NewActivity(decider), store)
			id, err := selector.SelectApplicationResume(context.Background(), ResumeSelectionInput{
				UserID: 8, ApplicationID: 41, FallbackID: 5, JobDescription: "Backend engineer",
			})
			require.NoError(t, err)
			require.Equal(t, tt.want, id)
			require.Equal(t, tt.want, store.assigned)
			if !tt.callModel {
				require.Nil(t, decider.req)
				return
			}
			require.NotNil(t, decider.req)
			require.Equal(t, uint(8), decider.req.IdUser)
			require.Equal(t, uint(41), *decider.req.IdJobApplication)
			require.Equal(t, map[string]string{
				"job_description": "Backend engineer",
				"default_resume":  "resume_1",
				"resume_1":        "Product portfolio",
				"resume_2":        "Go and Postgres",
			}, decider.req.State)
		})
	}
}

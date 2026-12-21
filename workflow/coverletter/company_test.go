package coverletter

import (
	"context"
	"testing"
	"time"

	"github.com/SomtoJF/iris-worker/activity/llm"
	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"github.com/SomtoJF/iris-worker/workflow/companyresearch"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestCoverLetterCompanyContext(t *testing.T) {
	SetTemplates()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	applicationID := uint(21)
	draft := "Existing draft."
	profile := sqldb.CompanyDetails{CompanyName: "Acme", Domain: "acme.com", Description: "Makes widgets."}
	fresh := &sqldb.CoverLetterCompany{
		CompanyMatch: sqldb.CompanyMatch{ID: 42, CompanyDetails: profile}, ResearchExpiry: now.Add(time.Hour),
	}
	expired := *fresh
	expired.ResearchExpiry = now.Add(-time.Hour)

	for _, tc := range []struct {
		name        string
		attached    bool
		autonomous  bool
		edit        bool
		ultraWrite  bool
		legacy      bool
		autoSelect  bool
		linked      *sqldb.CoverLetterCompany
		research    bool
		researchErr error
		wantProfile bool
	}{
		{name: "standalone resolves and links", research: true, wantProfile: true},
		{name: "standalone uses auto-selected resume", autoSelect: true, research: true, wantProfile: true},
		{name: "UltraWrite reuses fresh profile", edit: true, ultraWrite: true, linked: fresh, wantProfile: true},
		{name: "expired standalone refreshes", linked: &expired, research: true, wantProfile: true},
		{name: "extension inherits even an expired profile", attached: true, linked: &expired, wantProfile: true},
		{name: "autonomous inherits application profile", attached: true, autonomous: true, linked: fresh, wantProfile: true},
		{name: "attached can generate before application research", attached: true},
		{name: "lightweight edit never researches", edit: true},
		{name: "research failure does not block generation", research: true, researchErr: temporal.NewNonRetryableApplicationError("unavailable", "ResearchError", nil)},
		{name: "research timeout does not block generation", research: true, researchErr: temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_START_TO_CLOSE, nil)},
		{name: "old workflow uses its original research path", legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartTime(now)
			input := CoverLetterWorkflowInput{IdCoverLetter: 10, IdUser: 7, UltraWrite: tc.ultraWrite, ResumeAutoSelect: tc.autoSelect}
			var attachedTo *uint
			if tc.attached {
				attachedTo = &applicationID
			}
			if tc.autonomous {
				input.IdCoverLetter = 0
				input.IdJobApplication = attachedTo
			}
			if tc.edit {
				input.EditInstructions = &EditInstructions{Instructions: "Shorten it."}
			}
			env.RegisterActivityWithOptions(func(context.Context, sqldb.GetCoverLetterInput) (sqldb.CoverLetter, error) {
				return sqldb.CoverLetter{IdCoverLetter: 10, JobApplicationId: attachedTo, ResumeId: 1, Body: &draft, CompanyName: "Acme", Url: "https://jobs.example.org/acme", JobDescription: "Build Go services."}, nil
			}, activity.RegisterOptions{Name: "GetCoverLetter"})
			env.RegisterActivityWithOptions(func(context.Context, sqldb.GetJobApplicationInput) (sqldb.JobApplication, error) {
				return sqldb.JobApplication{ResumeId: 1, CompanyName: "Acme"}, nil
			}, activity.RegisterOptions{Name: "GetJobApplication"})
			if tc.autoSelect {
				env.RegisterActivityWithOptions(func(_ context.Context, req llm.CoverLetterResumeSelectionInput) (uint, error) {
					if req.CoverLetterID != 10 || req.UserID != 7 || req.FallbackID != 1 || req.WorkflowID == "" || req.JobDescription != "Build Go services." {
						t.Errorf("unexpected selection input: %+v", req)
					}
					return 2, nil
				}, activity.RegisterOptions{Name: "SelectCoverLetterResume"})
			}
			env.RegisterActivityWithOptions(func(_ context.Context, id uint) (sqldb.Resume, error) {
				if id == 2 {
					return sqldb.Resume{Content: "Auto-selected backend résumé."}, nil
				}
				return sqldb.Resume{Content: "Test résumé."}, nil
			}, activity.RegisterOptions{Name: "GetResumeByID"})
			if tc.legacy {
				env.OnGetVersion("shared-company-profile", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion).Once()
				env.RegisterActivityWithOptions(func(context.Context, web.WebSearchInput) (web.WebSearchOutput, error) {
					return web.WebSearchOutput{}, nil
				}, activity.RegisterOptions{Name: "WebSearch"})
			} else if !tc.edit || tc.ultraWrite {
				env.RegisterActivityWithOptions(func(_ context.Context, req sqldb.GetCoverLetterCompanyInput) (*sqldb.CoverLetterCompany, error) {
					if (req.IdJobApplication == nil) != (attachedTo == nil) || req.IdUser != input.IdUser ||
						req.IdCoverLetter != input.IdCoverLetter {
						t.Errorf("unexpected company lookup: %+v", req)
					}
					return tc.linked, nil
				}, activity.RegisterOptions{Name: "GetCoverLetterCompany"})
			}
			if tc.research {
				env.OnWorkflow(companyresearch.ResolveCompanyWorkflow, mock.Anything, mock.MatchedBy(func(req companyresearch.ResolveInput) bool {
					return req.IdUser == input.IdUser && req.IdJobApplication == nil && req.CompanyName == "Acme" && req.URL == "https://jobs.example.org/acme"
				})).Return(companyresearch.Result{CompanyID: 42, ResearchResults: &profile}, tc.researchErr).Once()
			}
			links := 0
			if tc.research && tc.researchErr == nil {
				env.RegisterActivityWithOptions(func(_ context.Context, req sqldb.LinkCoverLetterCompanyInput) error {
					links++
					if req.IdCoverLetter != 10 || req.IdUser != 7 || req.CompanyID != 42 || req.WorkflowID == "" {
						t.Errorf("unexpected cover letter link: %+v", req)
					}
					return nil
				}, activity.RegisterOptions{Name: "LinkCoverLetterCompany"})
			}
			env.RegisterActivityWithOptions(func(_ context.Context, req types.AIPIRequest) (types.AIPIResponse, error) {
				if tc.autoSelect {
					require.Contains(t, req.UserMessage, "Auto-selected backend résumé.")
				}
				if tc.wantProfile {
					require.Contains(t, req.UserMessage, "<description>Makes widgets.</description>")
				} else {
					require.NotContains(t, req.UserMessage, "<company_profile>")
				}
				return types.AIPIResponse{Content: `{"cover_letter":"First paragraph.\n\nSecond paragraph.\n\nThird paragraph."}`}, nil
			}, activity.RegisterOptions{Name: "CallLLM"})
			env.ExecuteWorkflow(CoverLetterWorkflow, input)
			require.NoError(t, env.GetWorkflowError())
			require.Equal(t, tc.research && tc.researchErr == nil, links == 1)
			env.AssertExpectations(t)
		})
	}
}

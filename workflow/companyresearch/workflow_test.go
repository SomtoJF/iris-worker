package companyresearch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/SomtoJF/iris-worker/activity/realtimeevent"
	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/agent/tools"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

func TestCompanyResearchWorkflow(t *testing.T) {
	company := sqldb.CompanyDetails{CompanyName: "Acme", Domain: "acme.com", Description: "Makes widgets."}
	cached := sqldb.CompanyMatch{ID: 42, CompanyDetails: company}
	now := time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC)
	applicationID := uuid.MustParse("d1f2febc-f34a-4e28-949a-cb8091ab86dc")
	lookupFailure := temporal.NewNonRetryableApplicationError("database unavailable", "TestDatabaseError", nil)
	webFailure := temporal.NewNonRetryableApplicationError("search unavailable", "TestSearchError", nil)

	tests := []struct {
		name         string
		posting      string
		matches      []sqldb.CompanyMatch
		lookupErr    error
		webErr       error
		webSource    string
		useAllRounds bool
		wantWeb      bool
		wantSave     bool
	}{
		{name: "fresh canonical match", matches: []sqldb.CompanyMatch{cached}, wantSave: true},
		{name: "fresh alias match", posting: "Acme Widgets", matches: []sqldb.CompanyMatch{cached}, wantSave: true},
		{name: "no fresh match", webSource: "https://acme.com/about", wantWeb: true, wantSave: true},
		{name: "final round completes research", webSource: "https://acme.com/about", useAllRounds: true, wantWeb: true, wantSave: true},
		{name: "ambiguous matches", matches: []sqldb.CompanyMatch{cached, {ID: 43}}, webSource: "https://acme.com/about", wantWeb: true, wantSave: true},
		{name: "unverified domain", webSource: "https://directory.example.org/acme", useAllRounds: true, wantWeb: true},
		{name: "database failure", lookupErr: lookupFailure},
		{name: "web failure", webErr: webFailure, wantWeb: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartTime(now)
			var searchCount, saveCount, linkCount, eventCount int
			posting := tc.posting
			if posting == "" {
				posting = company.CompanyName
			}
			searchArgs, err := json.Marshal(tools.SearchCompanyArguments{CompanyName: posting})
			require.NoError(t, err)

			env.RegisterActivityWithOptions(func(context.Context, sqldb.GetJobApplicationInput) (sqldb.JobApplication, error) {
				return sqldb.JobApplication{IdJobApplication: 14, IdExternal: applicationID, UserId: 7, CompanyName: posting, Url: "https://jobs.example.org/acme"}, nil
			}, activity.RegisterOptions{Name: "GetJobApplication"})
			env.RegisterActivityWithOptions(func(_ context.Context, req types.AIPIRequest) (types.AIPIResponse, error) {
				switch req.Tools[0].Name {
				case string(tools.SearchCompany):
					if len(req.History) == 0 {
						return toolResponse(req.Tools[0].Name, string(searchArgs)), nil
					}
					return types.AIPIResponse{Content: "Done"}, nil
				default:
					if len(req.History) == 0 {
						if !strings.Contains(req.UserMessage, "Acme makes widgets") {
							t.Error("web prompt missing job description")
						}
						if req.ToolChoice != string(tools.WebSearch) {
							t.Errorf("initial tool choice = %q, want WebSearch", req.ToolChoice)
						}
						return webSearchResponse(), nil
					}
					if tc.useAllRounds && len(req.History) < 6 {
						if req.ToolChoice != "auto" {
							t.Errorf("follow-up tool choice = %q, want auto", req.ToolChoice)
						}
						return webSearchResponse(), nil
					}
					if tc.useAllRounds && (req.ToolChoice != "none" || req.ResponseSchema == nil) {
						t.Errorf("final request requires tool choice none and a response schema, got %q and %v", req.ToolChoice, req.ResponseSchema)
						return webSearchResponse(), nil
					}
					return types.AIPIResponse{Content: `{"researched":false,"researchResults":{"companyName":"Acme","domain":"acme.com","description":"Makes widgets."}}`}, nil
				}
			}, activity.RegisterOptions{Name: "CallLLM"})
			env.RegisterActivityWithOptions(func(_ context.Context, input sqldb.SearchCompanyInput) ([]sqldb.CompanyMatch, error) {
				if input.CompanyName != posting || !input.ExpiresAfter.Equal(now) {
					t.Errorf("unexpected search input: %+v", input)
				}
				return tc.matches, tc.lookupErr
			}, activity.RegisterOptions{Name: "SearchCompany"})
			env.RegisterActivityWithOptions(func(context.Context, web.WebSearchInput) (web.WebSearchOutput, error) {
				searchCount++
				return web.WebSearchOutput{Organic: []web.SerperOrganicResult{{Title: "About Acme", Link: tc.webSource}}}, tc.webErr
			}, activity.RegisterOptions{Name: "WebSearch"})
			env.RegisterActivityWithOptions(func(context.Context, types.JevRequest) (types.JevResponse, error) {
				return types.JevResponse{}, temporal.NewNonRetryableApplicationError("use search ordering", "TestRanking", nil)
			}, activity.RegisterOptions{Name: "CallDecisions"})
			env.RegisterActivityWithOptions(func(context.Context, web.ScrapeWebPageInput) (web.ScrapeWebPageOutput, error) {
				return web.ScrapeWebPageOutput{Data: "Acme makes widgets."}, nil
			}, activity.RegisterOptions{Name: "ScrapeWebPage"})
			env.RegisterActivityWithOptions(func(_ context.Context, input sqldb.SaveResearchedCompanyInput) (sqldb.CompanyMatch, error) {
				saveCount++
				if input.PostingCompanyName != posting || input.Company != company || !input.ResearchExpiry.Equal(now.AddDate(0, 6, 0)) {
					t.Errorf("unexpected researched write: %+v", input)
				}
				return cached, nil
			}, activity.RegisterOptions{Name: "SaveResearchedCompany"})
			env.RegisterActivityWithOptions(func(_ context.Context, input sqldb.SaveApplicationCompanyInput) (sqldb.CompanyDetails, error) {
				linkCount++
				if input.IdJobApplication != 14 || input.IdUser != 7 || input.CachedCompanyID != 42 || input.Researched != nil {
					t.Errorf("unexpected application link: %+v", input)
				}
				return company, nil
			}, activity.RegisterOptions{Name: "SaveApplicationCompany"})
			env.RegisterActivityWithOptions(func(_ context.Context, userID uint, event string, data map[string]string) error {
				eventCount++
				if userID != 7 || event != string(realtimeevent.EventApplicationCompanyUpdated) || data["id"] != applicationID.String() ||
					linkCount == 0 {
					t.Errorf("unexpected event: %d %s %v", userID, event, data)
				}
				return nil
			}, activity.RegisterOptions{Name: "PublishRedisEvent"})

			env.ExecuteWorkflow(CompanyResearchWorkflow, Input{IdJobApplication: 14, JobDescription: "Acme makes widgets"})
			wantSearches := 0
			if tc.wantWeb {
				wantSearches = 1
			}
			if tc.useAllRounds {
				wantSearches = 3
			}
			require.Equal(t, wantSearches, searchCount)
			require.Equal(t, tc.wantWeb && tc.wantSave, saveCount == 1)
			require.Equal(t, tc.wantSave, linkCount == 1)
			if tc.lookupErr != nil || tc.webErr != nil {
				require.Error(t, env.GetWorkflowError())
				require.Zero(t, eventCount)
				return
			}
			require.NoError(t, env.GetWorkflowError())
			require.Equal(t, linkCount, eventCount)
			var result Result
			require.NoError(t, env.GetWorkflowResult(&result))
			require.Equal(t, tc.wantWeb, result.Researched)
			if tc.wantSave {
				require.Equal(t, cached.ID, result.CompanyID)
				require.Equal(t, &company, result.ResearchResults)
			} else {
				require.Nil(t, result.ResearchResults)
			}
		})
	}
}

func webSearchResponse() types.AIPIResponse {
	return toolResponse(string(tools.WebSearch), `{"searchTerm":"Acme widget company","query":"official company website"}`)
}

func toolResponse(name, arguments string) types.AIPIResponse {
	return types.AIPIResponse{ToolCalls: []types.ToolCall{{ID: "test-tool-call", Name: name, Arguments: arguments}}}
}

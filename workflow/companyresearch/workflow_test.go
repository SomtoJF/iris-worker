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
	blockedPage := temporal.NewNonRetryableApplicationError("scrape page: Forbidden", "TestForbidden", nil)
	officialSnippet := web.SerperOrganicResult{Title: "About Acme", Link: "https://www.acme.com/about", Snippet: "Acme makes widgets."}
	independentSnippet := web.SerperOrganicResult{Title: "Acme investor profile", Link: "https://investor.example.org/acme", Snippet: "We invest in Acme, a widget maker at acme.com."}
	indexedEvidence := &IndexedEvidence{OfficialURL: officialSnippet.Link, IndependentURL: independentSnippet.Link}
	homepageEvidence := &IndexedEvidence{OfficialURL: "https://acme.com/", IndependentURL: independentSnippet.Link}
	subdomain := web.SerperOrganicResult{Title: "Acme Support", Link: "https://support.acme.com/about", Snippet: "Acme makes widgets."}
	redirect := web.SerperOrganicResult{Title: "Acme profile", Link: "https://www.google.com/goto?url=opaque", Snippet: "Acme makes widgets."}

	tests := []struct {
		name           string
		posting        string
		matches        []sqldb.CompanyMatch
		variantMatches map[string][]sqldb.CompanyMatch
		lookupErr      error
		webErr         error
		webSource      string
		useAllRounds   bool
		blocked        bool
		indexed        []web.SerperOrganicResult
		followUp       []web.SerperOrganicResult
		evidence       *IndexedEvidence
		wantAssessment bool
		rejectEvidence bool
		wantBatch      bool
		batchResults   []web.WebSearchOutput
		wantWeb        bool
		wantSave       bool
	}{
		{name: "fresh canonical match", matches: []sqldb.CompanyMatch{cached}, wantSave: true},
		{name: "fresh alias match", posting: "Acme Widgets", matches: []sqldb.CompanyMatch{cached}, wantSave: true},
		{name: "no fresh match", webSource: "https://acme.com/about", wantWeb: true, wantSave: true},
		{name: "final round completes research", webSource: "https://acme.com/about", useAllRounds: true, wantWeb: true, wantSave: true},
		{name: "conflicting variant matches", variantMatches: map[string][]sqldb.CompanyMatch{
			"Acme Widgets": {cached}, "Acme Inc.": {{ID: 43}},
		}, webSource: "https://acme.com/about", wantWeb: true, wantSave: true},
		{name: "unverified domain", webSource: "https://directory.example.org/acme", useAllRounds: true, wantWeb: true, wantBatch: true},
		{name: "blocked domain verified in one search", blocked: true, indexed: []web.SerperOrganicResult{officialSnippet, independentSnippet}, evidence: indexedEvidence, wantWeb: true, wantSave: true},
		{name: "agent searches official domain when needed", blocked: true, indexed: []web.SerperOrganicResult{independentSnippet}, followUp: []web.SerperOrganicResult{officialSnippet}, evidence: indexedEvidence, wantWeb: true, wantSave: true},
		{name: "homepage citation recovered from returned excerpts", blocked: true,
			indexed: []web.SerperOrganicResult{officialSnippet, independentSnippet}, evidence: homepageEvidence,
			wantWeb: true, wantSave: true, wantAssessment: true},
		{name: "homepage citation triggers targeted search when required", blocked: true,
			indexed: []web.SerperOrganicResult{independentSnippet}, evidence: homepageEvidence,
			batchResults: []web.WebSearchOutput{{Organic: []web.SerperOrganicResult{officialSnippet}}, {Organic: []web.SerperOrganicResult{independentSnippet}}, {}},
			wantWeb:      true, wantSave: true, wantAssessment: true, wantBatch: true},
		{name: "homepage citation cannot rescue insufficient excerpts", blocked: true,
			indexed: []web.SerperOrganicResult{officialSnippet, independentSnippet}, evidence: homepageEvidence,
			wantWeb: true, wantAssessment: true, rejectEvidence: true, wantBatch: true},
		{name: "fabricated official citation", blocked: true, indexed: []web.SerperOrganicResult{independentSnippet}, evidence: indexedEvidence, wantWeb: true, wantBatch: true},
		{name: "missing independent citation", blocked: true, indexed: []web.SerperOrganicResult{officialSnippet}, wantWeb: true, wantBatch: true},
		{name: "company subdomain cannot corroborate the index", blocked: true, indexed: []web.SerperOrganicResult{officialSnippet, subdomain}, evidence: &IndexedEvidence{OfficialURL: officialSnippet.Link, IndependentURL: subdomain.Link}, wantWeb: true, wantBatch: true},
		{name: "search redirect cannot corroborate the index", blocked: true, indexed: []web.SerperOrganicResult{officialSnippet, redirect}, evidence: &IndexedEvidence{OfficialURL: officialSnippet.Link, IndependentURL: redirect.Link}, wantWeb: true, wantBatch: true},
		{name: "database failure", lookupErr: lookupFailure},
		{name: "web failure", webErr: webFailure, wantWeb: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartTime(now)
			var modelCalls, variantCalls, searchCount, batchCount, assessmentCount, saveCount, linkCount, eventCount int
			posting := tc.posting
			if posting == "" {
				posting = company.CompanyName
			}
			env.RegisterActivityWithOptions(func(context.Context, sqldb.GetJobApplicationInput) (sqldb.JobApplication, error) {
				return sqldb.JobApplication{IdJobApplication: 14, IdExternal: applicationID, UserId: 7, CompanyName: posting, Url: "https://jobs.example.org/acme"}, nil
			}, activity.RegisterOptions{Name: "GetJobApplication"})
			env.RegisterActivityWithOptions(func(_ context.Context, req types.AIPIRequest) (types.AIPIResponse, error) {
				modelCalls++
				if len(req.Tools) == 0 {
					if strings.HasPrefix(req.SystemMessage, "Verify the employer") {
						assessmentCount++
						var candidates indexedCompanySources
						if err := json.Unmarshal([]byte(req.UserMessage), &candidates); err != nil {
							return types.AIPIResponse{}, err
						}
						if len(candidates.Official) == 0 || candidates.Official[0].URL != officialSnippet.Link ||
							len(candidates.Independent) == 0 || candidates.Independent[0].URL != independentSnippet.Link {
							t.Errorf("assessor did not receive the returned pages: %+v", candidates)
						}
						if tc.rejectEvidence {
							return types.AIPIResponse{Content: `{"official":0,"independent":0,"description":""}`}, nil
						}
						return types.AIPIResponse{Content: `{"official":1,"independent":1,"description":"Makes widgets."}`}, nil
					}
					variantCalls++
					if !strings.Contains(req.SystemMessage, "same employer") {
						t.Error("unexpected model call without tools")
					}
					if tc.variantMatches != nil {
						return types.AIPIResponse{Content: `{"names":["Acme Widgets","Acme Inc."]}`}, nil
					}
					return types.AIPIResponse{Content: `{"names":[]}`}, nil
				}
				if len(req.History) == 0 {
					if !strings.Contains(req.UserMessage, "Acme makes widgets") {
						t.Error("web prompt missing job description")
					}
					if req.ToolChoice != string(tools.WebSearch) {
						t.Errorf("initial tool choice = %q, want WebSearch", req.ToolChoice)
					}
					return webSearchResponse(), nil
				}
				if len(tc.followUp) > 0 && len(req.History) == 2 {
					return toolResponse(string(tools.WebSearch), `{"searchTerm":"site:acme.com about","query":"official company website"}`), nil
				}
				if tc.useAllRounds && len(req.History) < 2*(webResearchRounds-1) {
					if req.ToolChoice != "auto" {
						t.Errorf("follow-up tool choice = %q, want auto", req.ToolChoice)
					}
					return webSearchResponse(), nil
				}
				if tc.useAllRounds && (req.ToolChoice != "none" || req.ResponseSchema == nil) {
					t.Errorf("final request requires tool choice none and a response schema, got %q and %v", req.ToolChoice, req.ResponseSchema)
					return webSearchResponse(), nil
				}
				if tc.blocked && tc.wantSave && len(tc.batchResults) == 0 {
					content := req.History[len(req.History)-1].Content
					if !strings.Contains(content, `"indexedSnippet":"Acme makes widgets."`) || strings.Contains(content, "scrapedExcerpt") {
						t.Errorf("expected the official snippet after a failed scrape, got %s", content)
					}
				}
				payload, err := json.Marshal(Result{ResearchResults: &company, IndexedEvidence: tc.evidence})
				return types.AIPIResponse{Content: string(payload)}, err
			}, activity.RegisterOptions{Name: "CallLLM"})
			env.RegisterActivityWithOptions(func(_ context.Context, input sqldb.SearchCompanyInput) ([]sqldb.CompanyMatch, error) {
				if !input.ExpiresAfter.Equal(now) {
					t.Errorf("unexpected search input: %+v", input)
				}
				if input.CompanyName == posting {
					return tc.matches, tc.lookupErr
				}
				matches, ok := tc.variantMatches[input.CompanyName]
				if !ok {
					t.Errorf("unexpected variant lookup: %q", input.CompanyName)
				}
				return matches, nil
			}, activity.RegisterOptions{Name: "SearchCompany"})
			env.RegisterActivityWithOptions(func(_ context.Context, input web.WebSearchInput) (web.WebSearchOutput, error) {
				searchCount++
				if strings.HasPrefix(input.Query, "site:acme.com ") {
					return web.WebSearchOutput{Organic: tc.followUp}, nil
				}
				if tc.indexed != nil {
					return web.WebSearchOutput{Organic: tc.indexed}, nil
				}
				return web.WebSearchOutput{Organic: []web.SerperOrganicResult{{Title: "About Acme", Link: tc.webSource}}}, tc.webErr
			}, activity.RegisterOptions{Name: "WebSearch"})
			env.RegisterActivityWithOptions(func(_ context.Context, input web.WebSearchBatchInput) (web.WebSearchBatchOutput, error) {
				batchCount++
				if !tc.wantBatch || len(input.Queries) != 3 || !strings.HasPrefix(input.Queries[0].Query, "site:acme.com ") {
					t.Errorf("unexpected targeted search: %+v", input)
				}
				results := tc.batchResults
				if results == nil {
					results = make([]web.WebSearchOutput, len(input.Queries))
				}
				return web.WebSearchBatchOutput{Results: results}, nil
			}, activity.RegisterOptions{Name: "WebSearchBatch"})
			env.RegisterActivityWithOptions(func(context.Context, types.JevRequest) (types.JevResponse, error) {
				return types.JevResponse{}, temporal.NewNonRetryableApplicationError("use search ordering", "TestRanking", nil)
			}, activity.RegisterOptions{Name: "CallDecisions"})
			env.RegisterActivityWithOptions(func(context.Context, web.ScrapeWebPageInput) (web.ScrapeWebPageOutput, error) {
				if tc.blocked {
					return web.ScrapeWebPageOutput{}, blockedPage
				}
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
			if tc.wantWeb {
				require.Equal(t, 1, variantCalls)
			} else {
				require.Zero(t, modelCalls)
			}
			wantSearches := 0
			if tc.wantWeb {
				wantSearches = 1
			}
			if tc.useAllRounds {
				wantSearches = webResearchRounds - 1
			}
			if len(tc.followUp) > 0 {
				wantSearches++
			}
			require.Equal(t, wantSearches, searchCount)
			require.Equal(t, tc.wantAssessment, assessmentCount == 1)
			require.Equal(t, tc.wantBatch, batchCount == 1)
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
			if tc.blocked && tc.wantSave {
				require.Equal(t, &IndexedEvidence{OfficialURL: officialSnippet.Link, IndependentURL: independentSnippet.Link}, result.IndexedEvidence)
			} else {
				require.Nil(t, result.IndexedEvidence)
			}
		})
	}
}

func TestResolveCompanyParallelVariants(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	company := sqldb.CompanyMatch{ID: 14, CompanyDetails: sqldb.CompanyDetails{
		CompanyName: "Amazon Web Services (AWS)", Domain: "aws.amazon.com", Description: "Provides cloud infrastructure.",
	}}
	otherLookupStarted := make(chan struct{})
	modelCalls := 0
	env.RegisterActivityWithOptions(func(_ context.Context, req types.AIPIRequest) (types.AIPIResponse, error) {
		modelCalls++
		if len(req.Tools) != 0 || req.ResponseSchema == nil {
			t.Error("expected a structured name proposal without tools")
		}
		return types.AIPIResponse{Content: `{"names":[" AWS ","Amazon Web Services"," amazon web services ","Amazon Web Services (AWS)"]}`}, nil
	}, activity.RegisterOptions{Name: "CallLLM"})
	env.RegisterActivityWithOptions(func(ctx context.Context, input sqldb.SearchCompanyInput) ([]sqldb.CompanyMatch, error) {
		switch input.CompanyName {
		case "AWS":
			return nil, nil
		case "Amazon Web Services":
			select {
			case <-otherLookupStarted:
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
				return nil, temporal.NewNonRetryableApplicationError("variant lookups did not run concurrently", "TestSequentialLookup", nil)
			}
		case "Amazon Web Services (AWS)":
			close(otherLookupStarted)
		default:
			t.Errorf("unexpected company lookup: %q", input.CompanyName)
			return nil, nil
		}
		return []sqldb.CompanyMatch{company}, nil
	}, activity.RegisterOptions{Name: "SearchCompany"})

	env.ExecuteWorkflow(ResolveCompanyWorkflow, ResolveInput{CompanyName: "AWS", JobDescription: "Cloud infrastructure."})
	require.NoError(t, env.GetWorkflowError())
	require.Equal(t, 1, modelCalls)
	var result Result
	require.NoError(t, env.GetWorkflowResult(&result))
	require.Equal(t, Result{CompanyID: company.ID, ResearchResults: &company.CompanyDetails}, result)
}

func webSearchResponse() types.AIPIResponse {
	return toolResponse(string(tools.WebSearch), `{"searchTerm":"Acme widget company","query":"official company website"}`)
}

func toolResponse(name, arguments string) types.AIPIResponse {
	return types.AIPIResponse{ToolCalls: []types.ToolCall{{ID: "test-tool-call", Name: name, Arguments: arguments}}}
}

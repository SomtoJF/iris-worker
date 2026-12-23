package jobdiscovery

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestDiscoveredJobArrayPreservesAllValidatedMatches(t *testing.T) {
	for _, count := range []int{6, 14} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			approved := make(map[string]sqldb.JobSearchPosting)
			selected := make([]sqldb.JobSearchPosting, 0, count)
			for i := range count {
				url := fmt.Sprintf("https://jobs.lever.co/iris/%d", i)
				approved[url] = sqldb.JobSearchPosting{URL: url, IndexedSnippet: "original excerpt", DatePosted: "2026-12-21", LocationUnverified: true}
				selected = append(selected, sqldb.JobSearchPosting{URL: url, Title: "Engineer", CompanyName: "Iris", IndexedSnippet: "model copy"})
			}
			selected = append(selected, selected[0], sqldb.JobSearchPosting{URL: "https://example.test/no-source"})
			data, err := json.Marshal(selected)
			if err != nil {
				t.Fatal(err)
			}
			jobs, err := readDiscoveredJobs(string(data), approved)
			if err != nil || len(jobs) != count {
				t.Fatalf("got %d jobs, err %v; want %d", len(jobs), err, count)
			}
			for _, job := range jobs {
				if job.IndexedSnippet != "original excerpt" || job.DatePosted != "2026-12-21" || !job.LocationUnverified {
					t.Fatalf("lost source evidence: %+v", job)
				}
			}
		})
	}
}

func TestJobQueryScopesAndCountry(t *testing.T) {
	tool := newSearchSession(JobDiscoveryWorkflowInput{Location: "NG", DateCutoff: "w"}, time.Time{})
	queries := tool.prepareQueries(nil, searchJobsArguments{Queries: []searchJobsQuery{
		{Source: jobSourceLever, Keywords: "software engineer", Market: "local", After: "2026-12-20"},
		{Source: jobSourceLever, Keywords: "software engineer", Market: "remote"},
		{Source: "disabled.example", Keywords: "software engineer", Market: "local"},
		{Source: jobSourceLever, Keywords: "site:disabled.example software engineer", Market: "local"},
	}})
	if len(queries) != 2 {
		t.Fatalf("got %d queries, want 2", len(queries))
	}
	if got := queries[0].input; got.Location != "NG" || got.DateCutoff != "w" ||
		!strings.Contains(got.Query, "Nigeria after:2026-12-20") {
		t.Fatalf("incorrect local query: %+v", got)
	}
	if got := queries[1].input.Query; !strings.Contains(got, "remote") || strings.Contains(got, "Nigeria") {
		t.Fatalf("global remote search narrowed by country keywords: %s", got)
	}
}

func TestJobLocationRecheckRejectsExplicitRestrictions(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	answers := []map[string]types.JevAnswer{
		{
			jobHitQuestionKey(0): {Type: "choice", Choice: locationEligible},
			jobHitQuestionKey(1): {Type: "choice", Choice: locationExcluded},
			jobHitQuestionKey(2): {Type: "choice", Choice: locationRemoteUnclear},
			jobHitQuestionKey(3): {Type: "choice", Choice: locationRemoteUnclear},
			jobHitQuestionKey(4): {Type: "choice", Choice: locationEligible},
		},
		{
			jobHitQuestionKey(0): {Type: "choice", Choice: locationExcluded},
			jobHitQuestionKey(1): {Type: "choice", Choice: locationRemoteUnclear},
			jobHitQuestionKey(2): {Type: "choice", Choice: locationExcluded},
		},
	}
	env.RegisterActivityWithOptions(func(_ context.Context, input types.JevRequest) (types.JevResponse, error) {
		if input.State.(map[string]any)["location"] != "Nigeria" {
			t.Errorf("eligibility request omitted Nigeria")
		}
		response := types.JevResponse{Answers: answers[0]}
		answers = answers[1:]
		return response, nil
	}, activity.RegisterOptions{Name: "CallDecisions"})
	env.RegisterActivityWithOptions(func(_ context.Context, input web.ScrapeWebPageInput) (web.ScrapeWebPageOutput, error) {
		if input.Url == "https://example.test/hidden-restriction" || strings.Contains(input.Url, "remotefront.com") {
			return web.ScrapeWebPageOutput{Data: "Remote. Candidates must reside in the United States."}, nil
		}
		return web.ScrapeWebPageOutput{Data: "Remote engineering role."}, nil
	}, activity.RegisterOptions{Name: "ScrapeWebPage"})

	env.ExecuteWorkflow(func(ctx workflow.Context) ([]sqldb.JobSearchPosting, error) {
		session := newSearchSession(JobDiscoveryWorkflowInput{Location: "NG", SearchQuery: "software engineer"}, workflow.Now(ctx))
		return session.checkLocations(withJobSearchActivities(ctx), []mergedSearchHit{
			{Link: "https://example.test/nigeria", Snippet: "Lagos, Nigeria"},
			{Link: "https://example.test/restricted", Snippet: "US only"},
			{Link: "https://example.test/hidden-restriction", Snippet: "Remote"},
			{Link: "https://example.test/unclear", Snippet: "Remote"},
			{Source: jobSourceRemotefront, Link: "https://www.remotefront.com/remote-jobs/restricted", Snippet: "The team has colleagues in Nigeria."},
		})
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var jobs []sqldb.JobSearchPosting
	if err := env.GetWorkflowResult(&jobs); err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].LocationUnverified || !jobs[1].LocationUnverified || !strings.HasSuffix(jobs[1].URL, "/unclear") {
		t.Fatalf("unexpected eligible and unverified results: %+v", jobs)
	}
}

func TestJobDateRespectsUserWindow(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	if matchesJobDate("2026-12-10", "", "w", now) ||
		matchesJobDate("2026-12-18", "2026-12-20", "w", now) ||
		matchesJobDate("2026-12-25", "", "", now) {
		t.Fatal("accepted a known posting date outside the requested window")
	}
	if !matchesJobDate("2026-12-21", "2026-12-20", "w", now) {
		t.Fatal("rejected a posting inside the requested window")
	}
}

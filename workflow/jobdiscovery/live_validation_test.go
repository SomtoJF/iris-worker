package jobdiscovery

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/SomtoJF/iris-worker/activity/llm"
	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/aipi/openrouter"
	"github.com/SomtoJF/iris-worker/workflow/companyresearch"
	"github.com/joho/godotenv"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestManualLiveJobLocation(t *testing.T) {
	if os.Getenv("IRIS_LIVE_JOB_SEARCH") != "1" {
		t.Skip("manual provider validation")
	}
	if err := godotenv.Load("../../.env"); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("OPENROUTER_API_KEY") == "" || os.Getenv("SERPER_API_KEY") == "" {
		t.Fatal("missing live provider configuration")
	}
	for _, tc := range []struct{ query, location string }{
		{"software engineer", "NG"}, {"Moniepoint software engineer", "NG"}, {"software engineer", "GB"},
	} {
		t.Run(tc.location+"/"+tc.query, func(t *testing.T) {
			t.Parallel()
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetTestTimeout(7 * time.Minute)
			search := web.NewActivity(nil)
			model := llm.NewActivity(openrouter.NewOpenRouterProvider(os.Getenv("OPENROUTER_API_KEY")))
			env.RegisterActivityWithOptions(func(ctx context.Context, req web.WebSearchBatchInput) (web.WebSearchBatchOutput, error) {
				for _, query := range req.Queries {
					t.Logf("search=%s | geo=%s", query.Query, query.Location)
				}
				return search.WebSearchBatch(ctx, req)
			}, activity.RegisterOptions{Name: "WebSearchBatch"})
			env.RegisterActivity(search.ScrapeWebPage)
			env.RegisterActivity(model.CallLLM)
			env.RegisterActivity(model.CallDecisions)
			env.RegisterWorkflow(companyresearch.ResolveCompanyWorkflow)
			env.RegisterActivityWithOptions(func(_ context.Context, in sqldb.SearchCompanyInput) ([]sqldb.CompanyMatch, error) {
				if strings.EqualFold(in.CompanyName, "Moniepoint") {
					return []sqldb.CompanyMatch{{ID: 1, CompanyDetails: sqldb.CompanyDetails{CompanyName: "Moniepoint", Domain: "moniepoint.com"}}}, nil
				}
				return nil, nil
			}, activity.RegisterOptions{Name: "SearchCompany"})
			env.ExecuteWorkflow(func(ctx workflow.Context, in JobDiscoveryWorkflowInput) ([]sqldb.JobSearchPosting, error) {
				return runSearchAgent(withJobSearchActivities(ctx), in, workflow.Now(ctx).UTC())
			}, JobDiscoveryWorkflowInput{SearchQuery: tc.query, Location: tc.location})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var results []sqldb.JobSearchPosting
			if err := env.GetWorkflowResult(&results); err != nil {
				t.Fatal(err)
			}
			for _, result := range results {
				t.Logf("posting=%s | remote unverified=%t | %s | %s", result.URL, result.LocationUnverified, result.Title, result.IndexedSnippet)
			}
			t.Logf("total=%d", len(results))
		})
	}
}

func TestManualReplayLiveListings(t *testing.T) {
	if os.Getenv("IRIS_LIVE_JOB_SEARCH") != "1" {
		t.Skip("manual provider validation")
	}
	if err := godotenv.Load("../../.env"); err != nil {
		t.Fatal(err)
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetTestTimeout(3 * time.Minute)
	search := web.NewActivity(nil)
	model := llm.NewActivity(openrouter.NewOpenRouterProvider(os.Getenv("OPENROUTER_API_KEY")))
	env.RegisterActivity(search.ScrapeWebPage)
	env.RegisterActivity(model.CallDecisions)

	env.ExecuteWorkflow(func(ctx workflow.Context) ([]sqldb.JobSearchPosting, error) {
		session := newSearchSession(JobDiscoveryWorkflowInput{SearchQuery: "software engineer", Location: "NG"}, workflow.Now(ctx))
		return session.checkLocations(withJobSearchActivities(ctx), []mergedSearchHit{
			{
				Source: jobSourceGreenhouse, Title: "Senior Software Engineer - MAAS", Link: "https://job-boards.greenhouse.io/canonical_managed_posts/jobs/8373085",
				Snippet: "Senior Software Engineer - MAAS. Lagos, Nigeria. Apply.",
			},
			{
				Source: jobSourceRemotefront, Title: "Software Engineer, Securities Finance", Link: "https://www.remotefront.com/remote-jobs/alpaca-software-engineer-securities-finance-8k8vs",
				Snippet: "Full Stack Developer micro1 · remote, part-time $65–120/hr GPU ・ $60–120/hr All paid AI work ・ spanning the USA, Canada, Japan, Hungary, Nigeria, Brazil, the ...",
			},
			{
				Source: jobSourceRemotefront, Title: "Full-Stack Software Engineer - Remote | U.S. Hours", Link: "https://www.remotefront.com/remote-jobs/pavago-full-stack-software-engineer-remote-u-s-hours-9yd68",
				Snippet: "Location: Egypt, Nigeria, India, Full-Stack Software Engineer to design, build, and maintain modern web applications across frontend and backend systems.",
			},
			{
				Source: jobSourceGreenhouse, Title: "Principal Mobile Engineer (POS Terminal)", Link: "https://job-boards.greenhouse.io/moniepoint/jobs/5009084101",
				Snippet: "As a Principal Mobile Engineer (POS-Terminal) at Moniepoint, you will be responsible for designing and leading the architecture of our POS terminal solutions.",
			},
		})
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var jobs []sqldb.JobSearchPosting
	if err := env.GetWorkflowResult(&jobs); err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		t.Logf("posting=%s remote unverified=%t", job.URL, job.LocationUnverified)
		if strings.Contains(job.URL, "alpaca") || strings.Contains(job.URL, "5009084101") {
			t.Fatalf("retained restricted or stale posting: %s", job.URL)
		}
	}
	if len(jobs) == 0 {
		t.Fatal("location gate removed every known eligible result")
	}
}

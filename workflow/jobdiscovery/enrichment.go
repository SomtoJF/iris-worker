package jobdiscovery

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/SomtoJF/iris-worker/activity/realtimeevent"
	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/workflow/companyresearch"
	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"
)

type EnrichJobSearchInput struct {
	RunID  uuid.UUID
	UserID uint
	Groups []JobEmployerGroup
}

type JobEmployerGroup struct {
	JobIDs         []uint
	CompanyName    string
	URL            string
	IndexedSnippet string
}

func groupUnresolvedJobs(jobs []sqldb.JobSearchPosting) []JobEmployerGroup {
	var groups []JobEmployerGroup
	index := make(map[string]int)
	for _, job := range jobs {
		if job.CompanyDomain != "" {
			continue
		}
		key := employerGroupKey(job)
		i, found := index[key]
		if found {
			groups[i].JobIDs = append(groups[i].JobIDs, job.ID)
			if len(job.IndexedSnippet) > len(groups[i].IndexedSnippet) {
				groups[i].IndexedSnippet, groups[i].URL = job.IndexedSnippet, job.URL
			}
			continue
		}
		index[key] = len(groups)
		groups = append(groups, JobEmployerGroup{
			JobIDs: []uint{job.ID}, CompanyName: job.CompanyName, URL: job.URL, IndexedSnippet: job.IndexedSnippet,
		})
	}
	return groups
}

func employerGroupKey(job sqldb.JobSearchPosting) string {
	page, err := url.Parse(job.URL)
	if err != nil {
		return job.URL
	}
	host := page.Hostname()
	name := strings.ToLower(strings.TrimSpace(job.CompanyName))
	switch host {
	case jobSourceGreenhouse, jobSourceGreenhouseEU, jobSourceAshby, jobSourceLever, jobSourceWorkable:
		parts := urlPathSegments(page.Path)
		if len(parts) > 0 {
			return host + "/" + parts[0] + "/" + name
		}
	case jobSourceWellfound, jobSourceRemotefront:
		return job.URL
	default:
		return host + "/" + name
	}
	return job.URL
}

func EnrichJobSearchWorkflow(ctx workflow.Context, input EnrichJobSearchInput) error {
	ctx = withJobSearchActivities(ctx)
	const concurrency = 4
	pending := workflow.NewSemaphore(ctx, concurrency)
	group := workflow.NewWaitGroup(ctx)
	for i, employer := range input.Groups {
		if err := pending.Acquire(ctx, 1); err != nil {
			return err
		}
		group.Add(1)
		workflow.Go(ctx, func(childCtx workflow.Context) {
			defer pending.Release(1)
			defer group.Done()
			if err := enrichJobEmployer(childCtx, input, i, employer); err != nil {
				workflow.GetLogger(childCtx).Warn("enrich job search employer", "company", employer.CompanyName, "error", err)
			}
		})
	}
	group.Wait(ctx)
	return nil
}

func enrichJobEmployer(ctx workflow.Context, input EnrichJobSearchInput, index int, employer JobEmployerGroup) error {
	child := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
		WorkflowID: fmt.Sprintf("job-search-company-%s-%d", input.RunID, index), WorkflowExecutionTimeout: 5 * time.Minute,
	})
	var company companyresearch.Result
	err := workflow.ExecuteChildWorkflow(child, companyresearch.ResolveCompanyWorkflow, companyresearch.ResolveInput{
		IdUser: input.UserID, CompanyName: employer.CompanyName, URL: employer.URL, JobDescription: employer.IndexedSnippet,
	}).Get(ctx, &company)
	if err != nil || company.CompanyID == 0 {
		return err
	}
	link := sqldb.LinkJobSearchCompanyInput{RunID: input.RunID, UserID: input.UserID, CompanyID: company.CompanyID, JobIDs: employer.JobIDs}
	if err := workflow.ExecuteActivity(ctx, "LinkJobSearchCompany", link).Get(ctx, nil); err != nil {
		return err
	}
	return workflow.ExecuteActivity(ctx, "PublishRedisEvent", input.UserID, string(realtimeevent.EventJobSearchCompanyUpdated),
		map[string]string{"runId": input.RunID.String()}).Get(ctx, nil)
}

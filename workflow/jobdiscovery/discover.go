package jobdiscovery

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"text/template"
	"time"

	"github.com/SomtoJF/iris-worker/activity/realtimeevent"
	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/agent"
	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

//go:embed prompt/search.go.tmpl
var searchPrompt string

var searchTemplate = template.Must(template.New("job search").Parse(searchPrompt))

func discoverAndSaveJobs(ctx workflow.Context, input JobDiscoveryWorkflowInput) (_ JobDiscoveryWorkflowOutput, runErr error) {
	runID, err := uuid.Parse(input.RunID)
	if err != nil {
		return JobDiscoveryWorkflowOutput{}, fmt.Errorf("invalid job search run ID: %w", err)
	}
	startedAt := workflow.Now(ctx).UTC()
	ctx = withJobSearchActivities(ctx)
	if input.TrackStatus {
		defer func() { finishJobSearch(ctx, runID, input.IdUser, runErr) }()
	}
	jobs, err := runSearchAgent(ctx, input, startedAt)
	if err != nil {
		return JobDiscoveryWorkflowOutput{}, err
	}
	var saved []sqldb.JobSearchPosting
	save := sqldb.SaveJobSearchInput{
		TrackStatus: input.TrackStatus, RunID: runID, UserID: input.IdUser, SearchText: input.SearchQuery,
		Location: input.Location, DateCutoff: input.DateCutoff, StartedAt: startedAt, Jobs: jobs,
	}
	if err := workflow.ExecuteActivity(ctx, "SaveJobSearch", save).Get(ctx, &saved); err != nil {
		return JobDiscoveryWorkflowOutput{}, fmt.Errorf("save job search: %w", err)
	}

	output := JobDiscoveryWorkflowOutput{RunID: input.RunID, Jobs: make([]DiscoveredJob, 0, len(saved))}
	for _, job := range saved {
		output.Jobs = append(output.Jobs, DiscoveredJob{
			Title: job.Title, Url: job.URL, CompanyName: job.CompanyName, DatePosted: job.DatePosted,
			CompanyDomain: job.CompanyDomain, LocationUnverified: job.LocationUnverified,
		})
	}
	startJobCompanyEnrichment(ctx, runID, input.IdUser, saved)
	return output, nil
}

func finishJobSearch(ctx workflow.Context, runID uuid.UUID, userID uint, runErr error) {
	ctx, cancel := workflow.NewDisconnectedContext(ctx)
	defer cancel()
	if runErr != nil {
		if err := workflow.ExecuteActivity(ctx, "FailJobSearch", runID, userID).Get(ctx, nil); err != nil {
			workflow.GetLogger(ctx).Error("mark job search failed", "error", err)
			return
		}
	}
	if err := workflow.ExecuteActivity(ctx, "PublishRedisEvent", userID, string(realtimeevent.EventJobSearchRunUpdated),
		map[string]string{"runId": runID.String()}).Get(ctx, nil); err != nil {
		workflow.GetLogger(ctx).Warn("publish search run update", "error", err)
	}
}

func runSearchAgent(ctx workflow.Context, input JobDiscoveryWorkflowInput, now time.Time) ([]sqldb.JobSearchPosting, error) {
	var system bytes.Buffer
	if err := searchTemplate.Execute(&system, jobSources); err != nil {
		return nil, err
	}
	search := newSearchSession(input, now)
	tool := search.tool()
	userPrompt, err := json.Marshal(map[string]string{
		"search_text": input.SearchQuery, "location": search.location,
		"date_cutoff": input.DateCutoff, "today": now.Format(time.DateOnly),
	})
	if err != nil {
		return nil, err
	}
	a, err := agent.NewAgent(agent.NewAgentInput{
		Context: ctx, SystemPrompt: system.String(), UserPrompt: string(userPrompt), IdUser: input.IdUser,
		Model: "deepseek/deepseek-v4-flash", ToolChoice: tool.Definition.Name, MaxRounds: 8,
		FinalRoundWithoutTools: true, OneToolPerRound: true, Tools: []agent.ToolItem{{Tool: &tool}},
		FinalResponseSchema: discoveredJobArraySchema(), ValidFinalResponse: isDiscoveredJobArray,
	})
	if err != nil {
		return nil, err
	}
	response, err := a.Run()
	if err != nil {
		return nil, err
	}
	if !search.completed {
		if search.searchFailure != nil {
			return nil, search.searchFailure
		}
		return nil, fmt.Errorf("job search finished without a successful search batch")
	}
	return readDiscoveredJobs(response.Content, search.approved)
}

func discoveredJobArraySchema() map[string]any {
	properties := make(map[string]any)
	fields := []string{"title", "url", "company_name", "indexed_snippet", "date_posted"}
	for _, field := range fields {
		properties[field] = map[string]string{"type": "string"}
	}
	return map[string]any{
		"type": "array", "items": map[string]any{
			"type": "object", "additionalProperties": false, "required": fields, "properties": properties,
		},
	}
}

func isDiscoveredJobArray(content string) bool {
	payload := stripLLMJSONFences(content)
	var jobs []sqldb.JobSearchPosting
	return strings.HasPrefix(payload, "[") && json.Unmarshal([]byte(payload), &jobs) == nil
}

func readDiscoveredJobs(content string, approved map[string]sqldb.JobSearchPosting) ([]sqldb.JobSearchPosting, error) {
	payload := stripLLMJSONFences(content)
	if !strings.HasPrefix(payload, "[") {
		return nil, fmt.Errorf("expected discovered job array")
	}
	var selected []sqldb.JobSearchPosting
	if err := json.Unmarshal([]byte(payload), &selected); err != nil {
		return nil, fmt.Errorf("decode discovered jobs: %w", err)
	}
	jobs := make([]sqldb.JobSearchPosting, 0, len(selected))
	seen := make(map[string]bool, len(selected))
	for _, selection := range selected {
		hit, ok := approved[selection.URL]
		title, employer := strings.TrimSpace(selection.Title), strings.TrimSpace(selection.CompanyName)
		if !ok || seen[hit.URL] || title == "" || employer == "" || strings.TrimSpace(selection.IndexedSnippet) == "" {
			continue
		}
		hit.Title, hit.CompanyName = title, employer
		jobs = append(jobs, hit)
		seen[hit.URL] = true
	}
	return jobs, nil
}

func withJobSearchActivities(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute, ScheduleToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 2},
	})
}

func startJobCompanyEnrichment(ctx workflow.Context, runID uuid.UUID, userID uint, jobs []sqldb.JobSearchPosting) {
	groups := groupUnresolvedJobs(jobs)
	if len(groups) == 0 {
		return
	}
	child := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
		WorkflowID: "job-search-companies-" + runID.String(), ParentClosePolicy: enumspb.PARENT_CLOSE_POLICY_ABANDON,
		WorkflowExecutionTimeout: 30 * time.Minute,
	})
	input := EnrichJobSearchInput{RunID: runID, UserID: userID, Groups: groups}
	if err := workflow.ExecuteChildWorkflow(child, EnrichJobSearchWorkflow, input).GetChildWorkflowExecution().Get(ctx, nil); err != nil {
		workflow.GetLogger(ctx).Error("start job search company enrichment", "error", err)
	}
}

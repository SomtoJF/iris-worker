package jobdiscovery

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"github.com/biter777/countries"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

var jobSources = []string{
	jobSourceGreenhouse,
	jobSourceGreenhouseEU,
	jobSourceAshby,
	jobSourceLever,
	jobSourceWellfound,
	jobSourceWorkable,
	jobSourceRemotefront,
}

type JobDiscoveryWorkflowInput struct {
	TrackStatus bool   `json:"track_status,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	IdUser      uint   `json:"id_user"`
	SearchQuery string `json:"search_query"`
	Location    string `json:"location"`
	DateCutoff  string `json:"date_cutoff"`
}

type DiscoveredJob struct {
	CompanyDomain      string `json:"company_domain,omitempty"`
	LocationUnverified bool   `json:"location_unverified,omitempty"`
	Title              string `json:"title"`
	Url                string `json:"url"`
	CompanyName        string `json:"company_name"`
	// DatePosted is the date the job was posted in YYYY-MM-DD format
	DatePosted string `json:"date_posted"`
}

type JobDiscoveryWorkflowOutput struct {
	RunID string          `json:"run_id,omitempty"`
	Jobs  []DiscoveredJob `json:"jobs"`
}

type mergedSearchHit struct {
	Title   string `json:"title"`
	Link    string `json:"link"`
	Snippet string `json:"snippet"`
	Source  string `json:"source_host_hint"`
	Date    string `json:"date"`
}

type extractedJob struct {
	HitIndex    int    `json:"hit_index"`
	Title       string `json:"title"`
	CompanyName string `json:"company_name"`
}

func JobDiscoveryWorkflow(ctx workflow.Context, input JobDiscoveryWorkflowInput) (JobDiscoveryWorkflowOutput, error) {
	if input.RunID == "" {
		return legacyJobDiscovery(ctx, input)
	}
	return discoverAndSaveJobs(ctx, input)
}

func legacyJobDiscovery(ctx workflow.Context, input JobDiscoveryWorkflowInput) (JobDiscoveryWorkflowOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("JobDiscoveryWorkflow started", "input", input)

	activityOptions := workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, activityOptions)

	legacySources := []string{jobSourceGreenhouse, jobSourceAshby, jobSourceLever, jobSourceWellfound, jobSourceWorkable, jobSourceRemotefront}
	queries := buildSearchQueries(input, legacySources)
	searchOutputs := runBatchWebSearch(ctx, queries, input.Location, input.DateCutoff)
	now := workflow.Now(ctx)
	merged := mergeCleanedResults(legacySources, searchOutputs, now)
	approvedHits, err := filterJobHitsWithJev(ctx, merged, input.IdUser)
	if err != nil {
		return JobDiscoveryWorkflowOutput{}, err
	}
	if len(approvedHits) == 0 {
		return JobDiscoveryWorkflowOutput{Jobs: []DiscoveredJob{}}, nil
	}

	systemPrompt, err := renderJobDiscoverySystemPrompt()
	if err != nil {
		return JobDiscoveryWorkflowOutput{}, fmt.Errorf("render job discovery system prompt: %w", err)
	}

	userPrompt, err := renderJobDiscoveryUserPrompt(UserPromptData{
		Hits: userPromptHitsFromMerged(approvedHits),
	})
	if err != nil {
		return JobDiscoveryWorkflowOutput{}, fmt.Errorf("render job discovery user prompt: %w", err)
	}

	llmCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 4 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	})

	llmRequest := types.AIPIRequest{
		SystemMessage:  systemPrompt,
		UserMessage:    userPrompt,
		Model:          "deepseek/deepseek-v4-flash",
		ResponseSchema: discoveredJobsResponseSchema(),
		IdUser:         input.IdUser,
	}

	var llmResponse types.AIPIResponse
	if err := workflow.ExecuteActivity(llmCtx, "CallLLM", llmRequest).Get(ctx, &llmResponse); err != nil {
		return JobDiscoveryWorkflowOutput{}, err
	}

	jsonPayload := stripLLMJSONFences(llmResponse.Content)
	var parsed struct {
		Jobs []extractedJob `json:"jobs"`
	}
	if err := json.Unmarshal([]byte(jsonPayload), &parsed); err != nil {
		return JobDiscoveryWorkflowOutput{}, fmt.Errorf("unmarshal extracted job fields: %w", err)
	}
	jobs := postFilterExtractedJobs(parsed.Jobs, approvedHits)

	return JobDiscoveryWorkflowOutput{Jobs: jobs}, nil
}

// stripLLMJSONFences removes markdown code fences (e.g. ```json ... ```) so the
// string can be passed to json.Unmarshal. If there are no fences, content is
// returned trimmed unchanged.
func stripLLMJSONFences(content string) string {
	s := strings.TrimSpace(content)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	s = strings.TrimSpace(strings.TrimPrefix(s, "```"))
	if len(s) >= 4 && strings.EqualFold(s[:4], "json") {
		s = strings.TrimSpace(s[4:])
	}
	if i := strings.LastIndex(s, "```"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// countryNameFromAlpha2 returns the full name of a country from its ISO 3166-1 alpha-2 code.
func countryNameFromAlpha2(location string) string {
	code := strings.ToUpper(strings.TrimSpace(location))
	if code == "" {
		return ""
	}

	c := countries.ByName(code)
	if c == countries.Unknown {
		return ""
	}

	return c.String()
}

func buildSearchQueries(input JobDiscoveryWorkflowInput, jobSources []string) []string {
	q := strings.TrimSpace(input.SearchQuery)
	out := make([]string, 0, len(jobSources))
	for _, host := range jobSources {
		out = append(out, strings.TrimSpace(fmt.Sprintf("site:%s %s", host, q)))
	}
	return out
}

func mergeCleanedResults(jobSources []string, outputs []web.WebSearchOutput, now time.Time) []mergedSearchHit {
	var out []mergedSearchHit
	for i := range jobSources {
		if i >= len(outputs) {
			break
		}
		cleaned := cleanResultsForJobSource(jobSources[i], outputs[i].Organic)
		for _, r := range cleaned {
			out = append(out, mergedSearchHit{
				Title:   r.Title,
				Link:    r.Link,
				Snippet: r.Snippet,
				Source:  jobSources[i],
				Date:    normalizeSerperDate(r.Date, now),
			})
		}
	}
	return out
}

func discoveredJobsResponseSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"jobs": map[string]interface{}{
				"type":        "array",
				"description": "Extracted fields associated with supplied hit indices.",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"hit_index": map[string]interface{}{
							"type":        "integer",
							"description": "Index of the supplied hit the extracted fields came from",
						},
						"title": map[string]interface{}{
							"type":        "string",
							"description": "Job title stated in the supplied hit",
						},
						"company_name": map[string]interface{}{
							"type":        "string",
							"description": "Hiring company name stated in or identifiable from the supplied hit; empty if unavailable",
						},
					},
					"required": []string{"hit_index", "title", "company_name"},
				},
			},
		},
		"required": []string{"jobs"},
	}
}

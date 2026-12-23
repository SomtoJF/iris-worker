package jobdiscovery

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/agent/tools"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"github.com/SomtoJF/iris-worker/workflow/companyresearch"
	"go.temporal.io/sdk/workflow"
)

type searchSession struct {
	input             JobDiscoveryWorkflowInput
	now               time.Time
	location          string
	queries           map[string]bool
	seen              map[string]bool
	approved          map[string]sqldb.JobSearchPosting
	completed         bool
	searchFailure     error
	officialAttempted bool
	officialDomain    string
	officialCompany   string
}

type searchJobsQuery struct {
	Source   string `json:"source"`
	Keywords string `json:"keywords"`
	Market   string `json:"market"`
	After    string `json:"after"`
}

type searchJobsArguments struct {
	Company string            `json:"company"`
	Queries []searchJobsQuery `json:"queries"`
}

type scopedJobQuery struct {
	source string
	after  string
	input  web.WebSearchInput
}

func newSearchSession(input JobDiscoveryWorkflowInput, now time.Time) *searchSession {
	location := countryNameFromAlpha2(input.Location)
	if location == "" {
		location = strings.TrimSpace(input.Location)
	}
	return &searchSession{
		input: input, now: now, location: location, queries: make(map[string]bool),
		seen: make(map[string]bool), approved: make(map[string]sqldb.JobSearchPosting),
	}
}

func (s *searchSession) tool() tools.Tool {
	return tools.Tool{
		Definition: types.ToolDefinition{
			Name: "SearchJobs", Description: "Run a batch of targeted queries and return concrete job postings with their indexed snippets and country eligibility.",
			Parameters: map[string]any{
				"type": "object", "additionalProperties": false, "required": []string{"company", "queries"},
				"properties": map[string]any{
					"company": map[string]string{"type": "string", "description": "Employer explicitly named in the user request, or an empty string for general job searches."},
					"queries": map[string]any{
						"type": "array", "minItems": 1, "maxItems": 6,
						"items": map[string]any{
							"type": "object", "additionalProperties": false, "required": []string{"source", "keywords", "market"},
							"properties": map[string]any{
								"source":   map[string]string{"type": "string", "description": "An enabled job board hostname or official for the named employer."},
								"keywords": map[string]string{"type": "string", "description": "Role and employer keywords. Supply site and date separately."},
								"market":   map[string]any{"type": "string", "enum": []string{"local", "remote"}},
								"after":    map[string]string{"type": "string", "description": "Optional YYYY-MM-DD lower bound."},
							},
						},
					},
				},
			},
		},
		Run: s.search,
	}
}

func (s *searchSession) search(ctx workflow.Context, input tools.Input) (string, error) {
	if s.searchFailure != nil {
		return "", s.searchFailure
	}
	var args searchJobsArguments
	if err := json.Unmarshal([]byte(input.Arguments), &args); err != nil || len(args.Queries) == 0 || len(args.Queries) > 6 {
		return "", fmt.Errorf("SearchJobs requires a batch of one to six queries")
	}
	queries := s.prepareQueries(ctx, args)
	if len(queries) == 0 {
		return "", fmt.Errorf("no new valid job queries; use an enabled source, a market and role keywords")
	}
	request := web.WebSearchBatchInput{Queries: make([]web.WebSearchInput, 0, len(queries))}
	for _, query := range queries {
		request.Queries = append(request.Queries, query.input)
	}
	var batch web.WebSearchBatchOutput
	if err := workflow.ExecuteActivity(ctx, "WebSearchBatch", request).Get(ctx, &batch); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not enough credits") {
			s.searchFailure = fmt.Errorf("job search provider has no credits")
			return "", s.searchFailure
		}
		return "", fmt.Errorf("search job boards: %w", err)
	}
	if len(batch.Results) != len(queries) {
		return "", fmt.Errorf("unexpected job search batch size")
	}
	hits := s.cleanBatch(queries, batch.Results)
	hits, err := filterJobHitsWithJev(ctx, hits, s.input.IdUser)
	if err != nil {
		return "", err
	}
	jobs, err := s.checkLocations(ctx, hits)
	if err != nil {
		return "", err
	}
	s.completed = true
	for _, query := range queries {
		s.queries[strings.ToLower(query.input.Query)] = true
	}
	for _, hit := range hits {
		s.seen[hit.Link] = true
	}
	for _, job := range jobs {
		s.approved[job.URL] = job
	}
	encoded, err := json.Marshal(jobs)
	return string(encoded), err
}

func (s *searchSession) prepareQueries(ctx workflow.Context, args searchJobsArguments) []scopedJobQuery {
	queries := make([]scopedJobQuery, 0, len(args.Queries))
	batchSeen := make(map[string]bool)
	for _, item := range args.Queries {
		keywords := strings.Join(strings.Fields(item.Keywords), " ")
		lower := strings.ToLower(keywords)
		if keywords == "" || len(keywords) > 350 || strings.Contains(lower, "site:") || strings.Contains(lower, "after:") {
			continue
		}
		if item.Market != "local" && item.Market != "remote" {
			continue
		}
		if item.After != "" {
			if _, err := time.Parse(time.DateOnly, item.After); err != nil {
				continue
			}
		}

		source := strings.ToLower(strings.TrimSpace(item.Source))
		host := source
		if source == "official" {
			host = s.resolveOfficialDomain(ctx, args.Company)
			if host == "" {
				continue
			}
		} else if !slices.Contains(jobSources, source) {
			continue
		}

		if item.Market == "local" && s.location != "" && !strings.Contains(lower, strings.ToLower(s.location)) {
			keywords += " " + s.location
		}
		if item.Market == "remote" && !strings.Contains(lower, "remote") {
			keywords += " remote"
		}
		query := "site:" + host + " " + keywords
		if item.After != "" {
			query += " after:" + item.After
		}
		key := strings.ToLower(query)
		if batchSeen[key] || s.queries[key] {
			continue
		}
		batchSeen[key] = true
		queries = append(queries, scopedJobQuery{source: source, after: item.After, input: web.WebSearchInput{
			Query: query, Location: s.input.Location, DateCutoff: s.input.DateCutoff,
		}})
	}
	return queries
}

func (s *searchSession) resolveOfficialDomain(ctx workflow.Context, company string) string {
	company = mentionedEmployer(s.input.SearchQuery, company)
	if company == "" {
		return ""
	}
	if s.officialAttempted {
		if strings.EqualFold(company, s.officialCompany) {
			return s.officialDomain
		}
		return ""
	}
	s.officialAttempted, s.officialCompany = true, company
	child := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{WorkflowExecutionTimeout: 30 * time.Second})
	var resolved companyresearch.Result
	err := workflow.ExecuteChildWorkflow(child, companyresearch.ResolveCompanyWorkflow, companyresearch.ResolveInput{
		IdUser: s.input.IdUser, CompanyName: company, JobDescription: s.input.SearchQuery,
	}).Get(ctx, &resolved)
	if err == nil && resolved.ResearchResults != nil {
		domain := resolved.ResearchResults.Domain
		if page, err := web.PublicHTTPSPageURL("https://" + domain); err == nil && page.Hostname() == domain {
			s.officialDomain = domain
		}
	}
	return s.officialDomain
}

func mentionedEmployer(searchText, company string) string {
	normalize := func(text string) []string {
		return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r)
		})
	}
	words := normalize(company)
	if len(words) > 1 && slices.Contains([]string{"inc", "limited", "ltd", "llc", "corp", "plc"}, words[len(words)-1]) {
		words = words[:len(words)-1]
	}
	if len(words) == 0 {
		return ""
	}
	needle := strings.Join(words, " ")
	if !strings.Contains(" "+strings.Join(normalize(searchText), " ")+" ", " "+needle+" ") {
		return ""
	}
	return needle
}

func (s *searchSession) cleanBatch(queries []scopedJobQuery, results []web.WebSearchOutput) []mergedSearchHit {
	var hits []mergedSearchHit
	batchSeen := make(map[string]bool)
	for i, query := range queries {
		items := cleanResultsForJobSource(query.source, results[i].Organic)
		for _, item := range items {
			link := s.postingURL(query.source, item.Link)
			date := normalizeSerperDate(item.Date, s.now)
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				date = ""
			}
			if !matchesJobDate(date, query.after, s.input.DateCutoff, s.now) || link == "" || len(link) > 2000 || batchSeen[link] || s.seen[link] || strings.TrimSpace(item.Snippet) == "" {
				continue
			}
			batchSeen[link] = true
			hits = append(hits, mergedSearchHit{
				Title: item.Title, Link: link, Snippet: item.Snippet, Source: query.source, Date: date,
			})
		}
	}
	return hits
}

func (s *searchSession) postingURL(source, raw string) string {
	page, err := web.PublicHTTPSPageURL(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	if source == "official" {
		host := page.Hostname()
		if s.officialDomain == "" || (host != s.officialDomain && !strings.HasSuffix(host, "."+s.officialDomain)) {
			return ""
		}
	} else if !isConcreteJobPostingURL(page.String()) {
		return ""
	}
	return canonicalSearchURL(page)
}

func canonicalSearchURL(page *url.URL) string {
	params := page.Query()
	for key := range params {
		switch lower := strings.ToLower(key); {
		case strings.HasPrefix(lower, "utm_"), lower == "gclid", lower == "fbclid":
			params.Del(key)
		}
	}
	page.RawQuery = params.Encode()
	return page.String()
}

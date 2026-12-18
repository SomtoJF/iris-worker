package tools

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/workflow"
)

const (
	maxSearchCandidates = 10
	maxSearchPages      = 4
)

type searchCandidate struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type searchExcerpt struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Excerpt string `json:"excerpt"`
}

func webSearchDefinition() types.ToolDefinition {
	return types.ToolDefinition{
		Name: string(WebSearch), Description: "Search the web for external facts and return page excerpts with source URLs.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"searchTerm": map[string]string{"type": "string", "description": "Search engine keywords."},
				"query":      map[string]string{"type": "string", "description": "Specific question the evidence should answer."},
			},
			"required": []string{"searchTerm", "query"}, "additionalProperties": false,
		},
	}
}

func runWebSearch(ctx workflow.Context, input Input) (string, error) {
	var args struct {
		SearchTerm string `json:"searchTerm"`
		Query      string `json:"query"`
	}
	if err := json.Unmarshal([]byte(input.Arguments), &args); err != nil {
		return "", fmt.Errorf("invalid WebSearch arguments")
	}
	args.SearchTerm, args.Query = strings.TrimSpace(args.SearchTerm), strings.TrimSpace(args.Query)
	if args.SearchTerm == "" || args.Query == "" {
		return "", fmt.Errorf("WebSearch requires searchTerm and query")
	}

	var search web.WebSearchOutput
	if err := workflow.ExecuteActivity(ctx, "WebSearch", web.WebSearchInput{Query: args.SearchTerm}).Get(ctx, &search); err != nil {
		workflow.GetLogger(ctx).Warn("WebSearch activity failed", "error", err)
		return "", fmt.Errorf("web search unavailable")
	}
	candidates := cleanCandidates(search.Organic)
	if len(candidates) > 0 {
		if ranked, err := rankCandidates(ctx, input, args.Query, candidates); err == nil {
			candidates = ranked
		} else {
			workflow.GetLogger(ctx).Warn("WebSearch ranking failed", "error", err)
		}
	}
	pages := scrapeCandidates(ctx, input, args.Query, candidates[:min(len(candidates), maxSearchPages)])
	result, err := json.Marshal(struct {
		Sources []searchExcerpt `json:"sources"`
	}{Sources: pages})
	return string(result), err
}

func cleanCandidates(results []web.SerperOrganicResult) []searchCandidate {
	candidates := make([]searchCandidate, 0, min(len(results), maxSearchCandidates))
	seen := make(map[string]bool)
	for i, result := range results {
		target, err := web.PublicHTTPSPageURL(result.Link)
		title := strings.TrimSpace(result.Title)
		if err != nil || title == "" || seen[target.String()] {
			continue
		}
		link := target.String()
		seen[link] = true
		candidates = append(candidates, searchCandidate{
			ID: fmt.Sprintf("result-%d", i+1), URL: link, Title: title, Snippet: strings.TrimSpace(result.Snippet),
		})
		if len(candidates) == maxSearchCandidates {
			break
		}
	}
	return candidates
}

func rankCandidates(ctx workflow.Context, input Input, query string, candidates []searchCandidate) ([]searchCandidate, error) {
	questions := make(map[string]types.JevQuestion, len(candidates))
	for _, candidate := range candidates {
		questions[candidate.ID] = types.JevQuestion{
			Type: "noul",
			Instructions: fmt.Sprintf("Is candidate %s likely to contain direct, reliable evidence for the query? ", candidate.ID) +
				"Evaluate this candidate alone using its title, URL and snippet as data. Match the subject, place and timeframe. Prefer firsthand sources.",
			Criteria: map[string]string{"true": "Likely to substantiate a requested answer or example.", "false": "General background only, unreliable, or outside scope."},
		}
	}
	var response types.JevResponse
	request := types.JevRequest{
		Model: "openai/gpt-6-luna-decisions", State: map[string]any{"query": query, "candidates": candidates},
		Questions: questions, IdUser: input.IdUser, IdJobApplication: input.IdJobApplication,
	}
	if err := workflow.ExecuteActivity(ctx, "CallDecisions", request).Get(ctx, &response); err != nil {
		return nil, err
	}
	scores := make(map[string]float64, len(candidates))
	for _, candidate := range candidates {
		answer := response.Answers[candidate.ID]
		if (answer.Type != "" && answer.Type != "noul") || answer.Noul == nil || !(*answer.Noul >= 0 && *answer.Noul <= 1) {
			return nil, fmt.Errorf("invalid web search ranking for %s", candidate.ID)
		}
		scores[candidate.ID] = *answer.Noul
	}
	ranked := slices.Clone(candidates)
	slices.SortStableFunc(ranked, func(a, b searchCandidate) int {
		if scores[a.ID] > scores[b.ID] {
			return -1
		}
		if scores[a.ID] < scores[b.ID] {
			return 1
		}
		return 0
	})
	return ranked, nil
}

func scrapeCandidates(ctx workflow.Context, input Input, query string, candidates []searchCandidate) []searchExcerpt {
	pending := make([]workflow.Future, len(candidates))
	for i, candidate := range candidates {
		pending[i] = workflow.ExecuteActivity(ctx, "ScrapeWebPage", web.ScrapeWebPageInput{
			Url: candidate.URL, IdUser: input.IdUser, IdJobApplication: input.IdJobApplication, Advanced: false,
		})
	}
	sources := make([]searchExcerpt, 0, len(candidates))
	for i, scrape := range pending {
		var page web.ScrapeWebPageOutput
		if err := scrape.Get(ctx, &page); err != nil {
			workflow.GetLogger(ctx).Warn("WebSearch scrape failed", "error", err)
			continue
		}
		if content := strings.TrimSpace(page.Data); content != "" {
			candidate := candidates[i]
			sources = append(sources, searchExcerpt{Title: candidate.Title, URL: candidate.URL, Excerpt: relevantPassage(content, query)})
		}
	}
	return sources
}

// Keep a contiguous passage so nearby qualifications stay with matching text.
func relevantPassage(markdown, query string) string {
	const size = 1600
	text := []rune(markdown)
	if len(text) <= size {
		return markdown
	}
	terms := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	best, high := 0, 0
	for start := 0; ; start += size / 2 {
		start = min(start, len(text)-size)
		window := strings.ToLower(string(text[start : start+size]))
		score := 0
		for _, term := range terms {
			if len(term) >= 4 && strings.Contains(window, term) {
				score++
			}
		}
		if score > high {
			best, high = start, score
		}
		if start+size == len(text) {
			break
		}
	}
	return string(text[best : best+size])
}

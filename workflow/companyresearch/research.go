package companyresearch

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"strings"
	"text/template"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/agent"
	"github.com/SomtoJF/iris-worker/agent/tools"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/workflow"
)

//go:embed prompts/*.go.tmpl
var promptFiles embed.FS

var prompts = template.Must(template.ParseFS(promptFiles, "prompts/*.go.tmpl"))

const (
	finalizeWebResearchVersion = "finalize-company-web-research"
	indexedEvidenceVersion     = "company-research-indexed-evidence"
	companyResearchModel       = "deepseek/deepseek-v4-flash"
	webResearchRounds          = 5
)

type promptData struct {
	Lookup               bool
	FinalizeWebResearch  bool
	IndexedEvidence      bool
	AgentIndexedEvidence bool
	RecoverIndexCitation bool
	CompanyName          string
	URL                  string
	JobDescription       string
}

func lookupCompanyLegacy(ctx workflow.Context, input ResolveInput, data promptData) (tools.SearchCompanyResult, error) {
	data.Lookup = true
	_, outcomes, err := runAgent(ctx, input, data, tools.SearchCompany, nil, 2)
	if err != nil {
		return tools.SearchCompanyResult{}, err
	}

	for _, outcome := range outcomes {
		var args tools.SearchCompanyArguments
		if outcome.Name != string(tools.SearchCompany) || json.Unmarshal([]byte(outcome.Arguments), &args) != nil ||
			!strings.EqualFold(strings.TrimSpace(args.CompanyName), data.CompanyName) {
			continue
		}
		if outcome.Err != nil {
			return tools.SearchCompanyResult{}, fmt.Errorf("search company database: %w", outcome.Err)
		}
		var lookup tools.SearchCompanyResult
		if err := json.Unmarshal([]byte(outcome.Content), &lookup); err != nil {
			return tools.SearchCompanyResult{}, fmt.Errorf("decode company lookup: %w", err)
		}
		return lookup, nil
	}
	return tools.SearchCompanyResult{}, fmt.Errorf("agent did not look up the application company")
}

func researchOnWeb(ctx workflow.Context, input ResolveInput, data promptData) (Result, error) {
	// Histories already in web research retain the original prompt and round behavior.
	data.FinalizeWebResearch = workflow.GetVersion(ctx, finalizeWebResearchVersion, workflow.DefaultVersion, 1) == 1
	indexedVersion := workflow.GetVersion(ctx, indexedEvidenceVersion, workflow.DefaultVersion, 4)
	data.IndexedEvidence = indexedVersion != workflow.DefaultVersion
	data.AgentIndexedEvidence = indexedVersion >= 3
	data.RecoverIndexCitation = indexedVersion >= 4
	response, outcomes, err := runAgent(ctx, input, data, tools.WebSearch, resultSchema(data.AgentIndexedEvidence), webResearchRounds)
	if err != nil {
		return Result{}, err
	}

	sources, err := searchSources(outcomes)
	if err != nil {
		return Result{}, err
	}
	var result Result
	if err := json.Unmarshal([]byte(response.Content), &result); err != nil {
		return Result{}, fmt.Errorf("decode company research: %w", err)
	}
	company := result.ResearchResults
	indexed := result.IndexedEvidence
	result = Result{Researched: true, ResearchResults: validateCompany(company, scrapedSourceHosts(sources))}
	if result.ResearchResults != nil || !data.IndexedEvidence || !hasCompanyDetails(company) {
		return result, nil
	}
	if data.AgentIndexedEvidence {
		if evidence := validateIndexedEvidence(company.Domain, indexed, sources); evidence != nil {
			result.ResearchResults = company
			result.IndexedEvidence = evidence
			return result, nil
		}
		if data.RecoverIndexCitation {
			result.ResearchResults, result.IndexedEvidence, err = recoverIndexedCompany(ctx, input, *company, sources)
			return result, err
		}
		return result, nil
	}

	result.ResearchResults, result.IndexedEvidence, err = verifyIndexedCompany(ctx, input, *company, indexedVersion >= 2)
	return result, err
}

func runAgent(ctx workflow.Context, input ResolveInput, data promptData, tool tools.ID, schema map[string]any, rounds int) (types.AIPIResponse, []agent.ToolResult, error) {
	var system, user bytes.Buffer
	if err := prompts.ExecuteTemplate(&system, "system.go.tmpl", data); err != nil {
		return types.AIPIResponse{}, nil, err
	}
	if err := prompts.ExecuteTemplate(&user, "user.go.tmpl", data); err != nil {
		return types.AIPIResponse{}, nil, err
	}

	var outcomes []agent.ToolResult
	toolID := tool
	if data.AgentIndexedEvidence {
		toolID = tools.WebSearchWithSnippets
	}
	a, err := agent.NewAgent(agent.NewAgentInput{
		Context: ctx, SystemPrompt: system.String(), UserPrompt: user.String(),
		Model: companyResearchModel, MaxRounds: rounds, ToolChoice: string(tool),
		FinalRoundWithoutTools: data.FinalizeWebResearch,
		Tools:                  []agent.ToolItem{{ID: toolID}}, ResponseSchema: schema,
		IdUser: input.IdUser, IdJobApplication: input.IdJobApplication,
		OnToolResult: func(outcome agent.ToolResult) { outcomes = append(outcomes, outcome) },
	})
	if err != nil {
		return types.AIPIResponse{}, nil, err
	}
	response, err := a.Run()
	return response, outcomes, err
}

func searchSources(outcomes []agent.ToolResult) ([]tools.WebSearchSource, error) {
	var sources []tools.WebSearchSource
	var completed bool
	var searchError error
	for _, outcome := range outcomes {
		if outcome.Name != string(tools.WebSearch) {
			continue
		}
		if outcome.Err != nil {
			searchError = outcome.Err
			continue
		}

		var result tools.WebSearchResult
		if err := json.Unmarshal([]byte(outcome.Content), &result); err != nil {
			return nil, fmt.Errorf("decode web search sources: %w", err)
		}
		completed = true
		sources = append(sources, result.Sources...)
	}
	if completed {
		return sources, nil
	}
	if searchError != nil {
		return nil, fmt.Errorf("research company on web: %w", searchError)
	}
	return nil, fmt.Errorf("agent did not execute web research")
}

func scrapedSourceHosts(sources []tools.WebSearchSource) []string {
	var hosts []string
	for _, source := range sources {
		if source.Excerpt == "" && source.ScrapedExcerpt == "" {
			continue
		}
		if page, err := web.PublicHTTPSPageURL(source.URL); err == nil {
			hosts = append(hosts, page.Hostname())
		}
	}
	return hosts
}

var companyDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?([.][a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

func validateCompany(company *sqldb.CompanyDetails, hosts []string) *sqldb.CompanyDetails {
	if company == nil {
		return nil
	}
	company.CompanyName = strings.TrimSpace(company.CompanyName)
	company.Description = strings.TrimSpace(company.Description)
	company.Domain = companyHostname(company.Domain)
	if !hasCompanyDetails(company) {
		return nil
	}

	for _, host := range hosts {
		if strings.TrimPrefix(host, "www.") == company.Domain {
			return company
		}
	}
	return nil
}

func companyHostname(host string) string {
	return strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), "."), "www.")
}

func hasCompanyDetails(company *sqldb.CompanyDetails) bool {
	return company != nil && company.CompanyName != "" && company.Description != "" &&
		len(company.Domain) <= 253 && companyDomain.MatchString(company.Domain) && net.ParseIP(company.Domain) == nil
}

func resultSchema(withIndexedEvidence bool) map[string]any {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"researched": map[string]string{"type": "boolean"},
			"researchResults": map[string]any{"anyOf": []map[string]any{
				{
					"type": "object",
					"properties": map[string]any{
						"companyName": map[string]string{"type": "string"},
						"domain":      map[string]string{"type": "string"},
						"description": map[string]string{"type": "string"},
					},
					"required": []string{"companyName", "domain", "description"}, "additionalProperties": false,
				},
				{"type": "null"},
			}},
		},
		"required": []string{"researched", "researchResults"}, "additionalProperties": false,
	}
	if withIndexedEvidence {
		properties := schema["properties"].(map[string]any)
		properties["indexedEvidence"] = map[string]any{"anyOf": []map[string]any{
			{
				"type": "object",
				"properties": map[string]any{
					"officialUrl":    map[string]string{"type": "string"},
					"independentUrl": map[string]string{"type": "string"},
				},
				"required": []string{"officialUrl", "independentUrl"}, "additionalProperties": false,
			},
			{"type": "null"},
		}}
		schema["required"] = []string{"researched", "researchResults", "indexedEvidence"}
	}
	return schema
}

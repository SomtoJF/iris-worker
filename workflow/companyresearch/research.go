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

const finalizeWebResearchVersion = "finalize-company-web-research"

type promptData struct {
	Lookup              bool
	FinalizeWebResearch bool
	CompanyName         string
	URL                 string
	JobDescription      string
}

func lookupCompany(ctx workflow.Context, input ResolveInput, data promptData) (tools.SearchCompanyResult, error) {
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
	response, outcomes, err := runAgent(ctx, input, data, tools.WebSearch, resultSchema(), 5)
	if err != nil {
		return Result{}, err
	}

	hosts, err := searchSourceHosts(outcomes)
	if err != nil {
		return Result{}, err
	}
	var result Result
	if err := json.Unmarshal([]byte(response.Content), &result); err != nil {
		return Result{}, fmt.Errorf("decode company research: %w", err)
	}
	result.Researched = true
	result.ResearchResults = validateCompany(result.ResearchResults, hosts)
	return result, nil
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
	a, err := agent.NewAgent(agent.NewAgentInput{
		Context: ctx, SystemPrompt: system.String(), UserPrompt: user.String(),
		Model: "deepseek/deepseek-v4-flash", MaxRounds: rounds, ToolChoice: string(tool),
		FinalRoundWithoutTools: data.FinalizeWebResearch,
		Tools:                  []agent.ToolItem{{ID: tool}}, ResponseSchema: schema,
		IdUser: input.IdUser, IdJobApplication: input.IdJobApplication,
		OnToolResult: func(outcome agent.ToolResult) { outcomes = append(outcomes, outcome) },
	})
	if err != nil {
		return types.AIPIResponse{}, nil, err
	}
	response, err := a.Run()
	return response, outcomes, err
}

func searchSourceHosts(outcomes []agent.ToolResult) ([]string, error) {
	var hosts []string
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

		var result struct {
			Sources []struct {
				URL string `json:"url"`
			} `json:"sources"`
		}
		if err := json.Unmarshal([]byte(outcome.Content), &result); err != nil {
			return nil, fmt.Errorf("decode web search sources: %w", err)
		}
		completed = true
		for _, source := range result.Sources {
			page, err := web.PublicHTTPSPageURL(source.URL)
			if err == nil {
				hosts = append(hosts, page.Hostname())
			}
		}
	}
	if completed {
		return hosts, nil
	}
	if searchError != nil {
		return nil, fmt.Errorf("research company on web: %w", searchError)
	}
	return nil, fmt.Errorf("agent did not execute web research")
}

var companyDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?([.][a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

func validateCompany(company *sqldb.CompanyDetails, hosts []string) *sqldb.CompanyDetails {
	if company == nil {
		return nil
	}
	company.CompanyName = strings.TrimSpace(company.CompanyName)
	company.Description = strings.TrimSpace(company.Description)
	company.Domain = strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(company.Domain)), "."), "www.")
	if company.CompanyName == "" || company.Description == "" || len(company.Domain) > 253 ||
		!companyDomain.MatchString(company.Domain) || net.ParseIP(company.Domain) != nil {
		return nil
	}

	for _, host := range hosts {
		if strings.TrimPrefix(host, "www.") == company.Domain {
			return company
		}
	}
	return nil
}

func resultSchema() map[string]any {
	return map[string]any{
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
}

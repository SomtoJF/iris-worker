package tools

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/workflow"
)

type SearchCompanyArguments struct {
	CompanyName string `json:"companyName"`
}

type SearchCompanyResult struct {
	ExpiresAfter time.Time            `json:"expiresAfter"`
	Matches      []sqldb.CompanyMatch `json:"matches"`
}

func searchCompanyDefinition() types.ToolDefinition {
	return types.ToolDefinition{
		Name: string(SearchCompany), Description: "Look up a fresh company by its canonical name or a verified alias.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"companyName": map[string]string{"type": "string", "description": "Employer name from the application."},
			},
			"required": []string{"companyName"}, "additionalProperties": false,
		},
	}
}

func runSearchCompany(ctx workflow.Context, input Input) (string, error) {
	var args SearchCompanyArguments
	if err := json.Unmarshal([]byte(input.Arguments), &args); err != nil || strings.TrimSpace(args.CompanyName) == "" {
		return "", fmt.Errorf("SearchCompany requires a company name")
	}
	result := SearchCompanyResult{ExpiresAfter: workflow.Now(ctx).UTC()}
	if err := workflow.ExecuteActivity(ctx, "SearchCompany", sqldb.SearchCompanyInput{
		CompanyName: strings.TrimSpace(args.CompanyName), ExpiresAfter: result.ExpiresAfter,
	}).Get(ctx, &result.Matches); err != nil {
		return "", err
	}
	content, err := json.Marshal(result)
	return string(content), err
}

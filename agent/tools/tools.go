package tools

import (
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/workflow"
)

type ID string

const (
	WebSearch             ID = "WebSearch"
	WebSearchWithSnippets ID = "WebSearchWithSnippets"
	SearchCompany         ID = "SearchCompany"
)

type Input struct {
	Arguments        string
	IdUser           uint
	IdJobApplication *uint
}

type Tool struct {
	Definition types.ToolDefinition
	Run        func(workflow.Context, Input) (string, error)
}

func Lookup(id ID) (Tool, bool) {
	switch id {
	case WebSearch:
		return Tool{Definition: webSearchDefinition(false), Run: runWebSearch}, true
	case WebSearchWithSnippets:
		return Tool{Definition: webSearchDefinition(true), Run: runWebSearchWithSnippets}, true
	case SearchCompany:
		return Tool{Definition: searchCompanyDefinition(), Run: runSearchCompany}, true
	default:
		return Tool{}, false
	}
}

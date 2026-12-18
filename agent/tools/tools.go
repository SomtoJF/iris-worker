package tools

import (
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/workflow"
)

type ID string

const WebSearch ID = "WebSearch"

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
		return Tool{Definition: webSearchDefinition(), Run: runWebSearch}, true
	default:
		return Tool{}, false
	}
}

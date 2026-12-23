package agent

import (
	"encoding/json"
	"fmt"

	"github.com/SomtoJF/iris-worker/agent/tools"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/workflow"
)

type NewAgentInput struct {
	Context                workflow.Context
	SystemPrompt           string
	UserPrompt             string
	Model                  string
	ToolChoice             string
	MaxRounds              int
	FinalRoundWithoutTools bool
	OneToolPerRound        bool
	Tools                  []ToolItem
	ResponseSchema         map[string]any
	FinalResponseSchema    map[string]any
	ValidFinalResponse     func(string) bool
	OnToolResult           func(ToolResult)
	IdUser                 uint
	IdJobApplication       *uint
}

type ToolResult struct {
	Name      string
	Arguments string
	Content   string
	Err       error
}

type ToolItem struct {
	ID      tools.ID
	Tool    *tools.Tool
	Context workflow.Context
}

type Agent struct {
	input       NewAgentInput
	definitions []types.ToolDefinition
	tools       map[string]configuredTool
}

type configuredTool struct {
	tool    tools.Tool
	context workflow.Context
}

func NewAgent(input NewAgentInput) (*Agent, error) {
	if input.Context == nil || input.Model == "" || input.MaxRounds <= 0 {
		return nil, fmt.Errorf("agent requires a context, model and positive max rounds")
	}

	a := &Agent{input: input, tools: make(map[string]configuredTool, len(input.Tools))}
	for _, item := range input.Tools {
		tool, ok := tools.Lookup(item.ID)
		if item.Tool != nil {
			tool, ok = *item.Tool, true
		}
		if !ok {
			return nil, fmt.Errorf("unknown agent tool %q", item.ID)
		}
		name := tool.Definition.Name
		if _, exists := a.tools[name]; exists {
			return nil, fmt.Errorf("duplicate agent tool %q", name)
		}
		a.definitions = append(a.definitions, tool.Definition)
		a.tools[name] = configuredTool{tool: tool, context: item.Context}
	}

	switch input.ToolChoice {
	case "", "none":
	case "auto", "required":
		if len(a.tools) == 0 {
			return nil, fmt.Errorf("tool choice %q requires tools", input.ToolChoice)
		}
	default:
		if _, ok := a.tools[input.ToolChoice]; !ok {
			return nil, fmt.Errorf("tool choice %q is unavailable", input.ToolChoice)
		}
	}
	return a, nil
}

// Run returns the final model response. Each invocation starts a fresh turn.
func (a *Agent) Run() (types.AIPIResponse, error) {
	ctx := a.input.Context
	req := types.AIPIRequest{
		SystemMessage: a.input.SystemPrompt, UserMessage: a.input.UserPrompt,
		Model: a.input.Model, Tools: a.definitions, ToolChoice: a.input.ToolChoice,
		IdUser: a.input.IdUser, IdJobApplication: a.input.IdJobApplication,
	}
	if a.input.ResponseSchema != nil {
		req.ResponseSchema = a.input.ResponseSchema
	}
	if len(req.Tools) > 0 {
		parallel := !a.input.OneToolPerRound
		req.ParallelToolCalls = &parallel
		if req.ToolChoice == "" {
			req.ToolChoice = "auto"
		}
	}

	for round := 0; round < a.input.MaxRounds; round++ {
		if a.input.FinalRoundWithoutTools && round+1 == a.input.MaxRounds {
			a.finalizeRequest(&req)
		}
		var response types.AIPIResponse
		if err := workflow.ExecuteActivity(ctx, "CallLLM", req).Get(ctx, &response); err != nil {
			return types.AIPIResponse{}, fmt.Errorf("agent model round %d: %w", round+1, err)
		}
		if len(response.ToolCalls) == 0 {
			if a.input.ValidFinalResponse == nil || a.input.ValidFinalResponse(response.Content) {
				return response, nil
			}
			if round+1 == a.input.MaxRounds {
				return types.AIPIResponse{}, fmt.Errorf("agent final response did not match the required format")
			}
			a.finalizeRequest(&req)
			continue
		}
		if req.ToolChoice == "none" {
			return types.AIPIResponse{}, fmt.Errorf("model called tools with tool choice none")
		}
		if round+1 == a.input.MaxRounds {
			break
		}
		req.History = append(req.History, types.ConversationMessage{
			Role: "assistant", Content: response.Content, ToolCalls: response.ToolCalls,
			Reasoning: response.Reasoning, ReasoningContent: response.ReasoningContent, ReasoningDetails: response.ReasoningDetails,
		})
		req.History = append(req.History, a.runTools(response.ToolCalls)...)
		req.ToolChoice = "auto"
	}
	return types.AIPIResponse{}, fmt.Errorf("agent exhausted %d model rounds before a final answer", a.input.MaxRounds)
}

func (a *Agent) finalizeRequest(req *types.AIPIRequest) {
	req.ToolChoice = "none"
	if a.input.FinalResponseSchema != nil {
		req.ResponseSchema = a.input.FinalResponseSchema
	}
}

func (a *Agent) runTools(calls []types.ToolCall) []types.ConversationMessage {
	ctx := a.input.Context
	results := make([]types.ConversationMessage, len(calls))
	outcomes := make([]ToolResult, len(calls))
	pending := workflow.NewWaitGroup(ctx)
	for i, call := range calls {
		if a.input.OneToolPerRound && i > 0 {
			err := fmt.Errorf("only one tool call per round is allowed")
			outcomes[i] = ToolResult{Name: call.Name, Arguments: call.Arguments, Err: err}
			results[i] = types.ConversationMessage{Role: "tool", ToolCallID: call.ID, Content: err.Error()}
			continue
		}
		configured := a.tools[call.Name]
		toolCtx := configured.context
		if toolCtx == nil {
			toolCtx = ctx
		}

		pending.Add(1)
		workflow.Go(toolCtx, func(coroutineCtx workflow.Context) {
			defer pending.Done()
			content, err := a.callTool(coroutineCtx, configured.tool, call)
			outcomes[i] = ToolResult{Name: call.Name, Arguments: call.Arguments, Content: content, Err: err}
			if err != nil {
				encoded, _ := json.Marshal(map[string]string{"error": err.Error()})
				content = string(encoded)
			}
			results[i] = types.ConversationMessage{Role: "tool", ToolCallID: call.ID, Content: content}
		})
	}
	pending.Wait(ctx)
	if a.input.OnToolResult != nil {
		for _, outcome := range outcomes {
			a.input.OnToolResult(outcome)
		}
	}
	return results
}

func (a *Agent) callTool(ctx workflow.Context, tool tools.Tool, call types.ToolCall) (string, error) {
	if tool.Run == nil {
		return "", fmt.Errorf("unknown tool %q", call.Name)
	}
	return tool.Run(ctx, tools.Input{
		Arguments: call.Arguments, IdUser: a.input.IdUser, IdJobApplication: a.input.IdJobApplication,
	})
}

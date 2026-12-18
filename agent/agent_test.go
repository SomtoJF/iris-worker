package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/agent"
	"github.com/SomtoJF/iris-worker/agent/tools"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestAgentConcurrentToolsAndOrderedResults(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	fast := make(chan struct{})
	var rankingAttempts atomic.Int32
	env.RegisterActivityWithOptions(func(_ context.Context, req types.AIPIRequest) (types.AIPIResponse, error) {
		if len(req.History) == 0 {
			if req.ToolChoice != string(tools.WebSearch) || len(req.Tools) != 1 {
				t.Errorf("initial tool choice/definitions = %q/%v", req.ToolChoice, req.Tools)
			}
			return types.AIPIResponse{ToolCalls: []types.ToolCall{
				{ID: "slow-id", Name: string(tools.WebSearch), Arguments: `{"searchTerm":"slow","query":"slow question"}`},
				{ID: "fast-id", Name: string(tools.WebSearch), Arguments: `{"searchTerm":"fast","query":"fast question"}`},
			}}, nil
		}
		if req.ToolChoice != "auto" || len(req.History) != 3 {
			return types.AIPIResponse{}, errors.New("expected auto and three history messages")
		}
		if req.History[0].Role != "assistant" || req.History[0].ToolCalls[0].ID != "slow-id" {
			t.Errorf("assistant tool calls = %+v", req.History[0])
		}
		for i, callID := range []string{"slow-id", "fast-id"} {
			message := req.History[i+1]
			if message.Role != "tool" || message.ToolCallID != callID {
				t.Errorf("result %d = %+v", i, message)
			}
			var output struct {
				Sources []struct{ URL, Excerpt string }
			}
			if err := json.Unmarshal([]byte(message.Content), &output); err != nil || len(output.Sources) != 1 ||
				output.Sources[0].URL != "https://example.org/"+strings.TrimSuffix(callID, "-id") ||
				len([]rune(output.Sources[0].Excerpt)) > 1600 {
				t.Errorf("tool sources = %+v, err = %v", output, err)
			}
		}
		return types.AIPIResponse{Content: "complete"}, nil
	}, activity.RegisterOptions{Name: "CallLLM"})
	env.RegisterActivityWithOptions(func(ctx context.Context, req web.WebSearchInput) (web.WebSearchOutput, error) {
		info := activity.GetInfo(ctx)
		if info.StartToCloseTimeout != 9*time.Second {
			t.Errorf("search timeout = %v", info.StartToCloseTimeout)
		}
		if req.Query == "slow" {
			select {
			case <-fast:
			case <-time.After(6 * time.Second):
				return web.WebSearchOutput{}, errors.New("second tool call did not run concurrently")
			}
		}
		return web.WebSearchOutput{Organic: []web.SerperOrganicResult{
			{Title: "private", Link: "https://127.0.0.1/"},
			{Title: "broken", Link: "https://example.org/broken"},
			{Title: "source", Link: "https://EXAMPLE.org:443/" + req.Query + "#fragment"},
			{Title: "duplicate", Link: "https://example.org/" + req.Query},
		}}, nil
	}, activity.RegisterOptions{Name: "WebSearch"})
	env.RegisterActivityWithOptions(func(ctx context.Context, req types.JevRequest) (types.JevResponse, error) {
		if len(req.Questions) != 2 || req.IdUser != 10 {
			t.Errorf("ranking request = %+v", req)
		}
		rankingAttempts.Add(1)
		if attempt := activity.GetInfo(ctx).Attempt; attempt > 2 {
			t.Errorf("ranking retry attempt = %d", attempt)
		}
		return types.JevResponse{}, errors.New("ranking unavailable")
	}, activity.RegisterOptions{Name: "CallDecisions"})
	env.RegisterActivityWithOptions(func(ctx context.Context, req web.ScrapeWebPageInput) (web.ScrapeWebPageOutput, error) {
		info := activity.GetInfo(ctx)
		if req.Advanced || info.StartToCloseTimeout != 9*time.Second {
			t.Errorf("scrape options = %+v, timeout %v", req, info.StartToCloseTimeout)
		}
		switch req.Url {
		case "https://example.org/broken":
			return web.ScrapeWebPageOutput{}, errors.New("scrape unavailable")
		case "https://example.org/fast":
			close(fast)
		}
		return web.ScrapeWebPageOutput{Data: strings.Repeat("evidence ", 210)}, nil
	}, activity.RegisterOptions{Name: "ScrapeWebPage"})

	env.ExecuteWorkflow(func(ctx workflow.Context) (types.AIPIResponse, error) {
		modelCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: time.Minute, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1},
		})
		toolCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 9 * time.Second, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 2},
		})
		a, err := agent.NewAgent(agent.NewAgentInput{
			Context: modelCtx, Model: "test", MaxRounds: 2, ToolChoice: string(tools.WebSearch),
			Tools: []agent.ToolItem{{ID: tools.WebSearch, Context: toolCtx}}, IdUser: 10,
		})
		if err != nil {
			return types.AIPIResponse{}, err
		}
		return a.Run()
	})
	var result types.AIPIResponse
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if err := env.GetWorkflowResult(&result); err != nil || result.Content != "complete" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if got := rankingAttempts.Load(); got != 4 {
		t.Errorf("ranking attempts = %d, want 4", got)
	}
}

func TestAgentRoundLimitAndToolChoice(t *testing.T) {
	for _, tc := range []struct{ choice, expected, wantError string }{
		{"", "auto", "exhausted 1 model rounds"},
		{"required", "required", "exhausted 1 model rounds"},
		{"none", "none", ""},
	} {
		t.Run(tc.expected, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			calls := 0
			env.RegisterActivityWithOptions(func(_ context.Context, req types.AIPIRequest) (types.AIPIResponse, error) {
				calls++
				if req.ToolChoice != tc.expected {
					t.Errorf("tool choice = %q, want %q", req.ToolChoice, tc.expected)
				}
				if tc.choice == "none" {
					return types.AIPIResponse{Content: "done"}, nil
				}
				return types.AIPIResponse{ToolCalls: []types.ToolCall{{ID: "unrun", Name: string(tools.WebSearch)}}}, nil
			}, activity.RegisterOptions{Name: "CallLLM"})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
				a, err := agent.NewAgent(agent.NewAgentInput{
					Context: ctx, Model: "test", MaxRounds: 1, ToolChoice: tc.choice, Tools: []agent.ToolItem{{ID: tools.WebSearch}},
				})
				if err != nil {
					return err
				}
				_, err = a.Run()
				return err
			})
			err := env.GetWorkflowError()
			if calls != 1 || (tc.wantError == "" && err != nil) || (tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError))) {
				t.Fatalf("calls = %d, err = %v, want %q", calls, err, tc.wantError)
			}
		})
	}
}

package openrouter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/SomtoJF/iris-worker/aipi/types"
	router "github.com/revrost/go-openrouter"
)

type completionHTTPFunc func(*http.Request) (*http.Response, error)

func (f completionHTTPFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

func TestNativeToolChoiceAndHistory(t *testing.T) {
	for _, choice := range []string{"auto", "none", "required", "WebSearch"} {
		t.Run(choice, func(t *testing.T) {
			config := router.DefaultConfig("test")
			config.HTTPClient = completionHTTPFunc(func(request *http.Request) (*http.Response, error) {
				var body struct {
					Choice   any `json:"tool_choice"`
					Messages []struct {
						Role       string
						ToolCallID string                `json:"tool_call_id"`
						ToolCalls  []struct{ ID string } `json:"tool_calls"`
					}
				}
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				var expected any = choice
				if choice == "WebSearch" {
					expected = map[string]any{"type": "function", "function": map[string]any{"name": choice}}
				}
				if !reflect.DeepEqual(body.Choice, expected) {
					t.Errorf("tool_choice = %#v, want %#v", body.Choice, expected)
				}
				if len(body.Messages) != 4 || len(body.Messages[2].ToolCalls) != 1 ||
					body.Messages[2].Role != "assistant" || body.Messages[2].ToolCalls[0].ID != "search-id" ||
					body.Messages[3].Role != "tool" || body.Messages[3].ToolCallID != "search-id" {
					t.Errorf("messages = %#v", body.Messages)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
					`{"choices":[{"message":{"role":"assistant","content":"answer"}}]}`,
				))}, nil
			})
			provider := OpenRouterProvider{client: router.NewClientWithConfig(*config)}
			response, err := provider.GetCompletion(context.Background(), types.AIPIRequest{
				Model: "test", SystemMessage: "system", UserMessage: "question", ToolChoice: choice,
				Tools: []types.ToolDefinition{{Name: "WebSearch", Parameters: map[string]any{"type": "object"}}},
				History: []types.ConversationMessage{
					{Role: "assistant", ToolCalls: []types.ToolCall{{ID: "search-id", Name: "WebSearch", Arguments: "{}"}}},
					{Role: "tool", ToolCallID: "search-id", Content: "evidence"},
				},
			})
			if err != nil || response.Content != "answer" {
				t.Fatalf("completion = %+v, err = %v", response, err)
			}
		})
	}
}

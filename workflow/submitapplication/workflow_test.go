package submitapplication

import (
	"testing"

	"github.com/SomtoJF/iris-worker/activity/browser"
)

func TestFilterNetworkEvents(t *testing.T) {
	events := []browser.NetworkEvent{
		{Kind: "request", URL: "https://capmonster.cloud/solve", ResourceType: "XHR"},
		{Kind: "request", URL: "chrome-extension://abc/background.js", ResourceType: "Script"},
		{Kind: "request", URL: "https://cdn.example/app.js", ResourceType: "Script"},
		{Kind: "request", URL: "https://analytics.example/collect", ResourceType: "XHR"},
		{Kind: "request", URL: "https://jobs.example/apply", Method: "POST", ResourceType: "XHR", RequestBody: "name=Ada"},
		{Kind: "response", URL: "https://jobs.example/apply", Status: 201, ResponseBody: `{"submitted":true}`},
	}

	filtered := filterNetworkEvents(events)
	if len(filtered) != 2 {
		t.Fatalf("filtered %d events, want 2: %+v", len(filtered), filtered)
	}
	if filtered[0].RequestBody != "name=Ada" || filtered[1].Status != 201 || filtered[1].ResponseBody == "" {
		t.Fatalf("relevant telemetry fields lost: %+v", filtered)
	}
}

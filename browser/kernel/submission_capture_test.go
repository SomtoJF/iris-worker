package kernel

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SomtoJF/iris-worker/browser/types"
	"github.com/SomtoJF/iris-worker/initializers/fs"
	kernelsdk "github.com/kernel/kernel-go-sdk"
)

func TestSubmissionCaptureWindowCorrelationInputsAndCleanup(t *testing.T) {
	client := newKernelBrowserClient(Config{SessionStore: &testSessionStore{}, TempFS: fs.NewTemporaryFilesystem()}, &testKernelAPI{})
	t.Cleanup(client.tempFS.Cleanup)
	id := types.ApplicationBrowserID("submission-1")
	client.telemetryMu.Lock()
	client.telemetryUp[id] = true
	client.telemetryMu.Unlock()
	client.armSubmissionCapture(id)
	started := time.Now().UTC()
	requestTimestamp := strconv.FormatInt(time.Now().UnixMicro(), 10)
	responseTimestamp := strconv.FormatInt(time.Now().Add(time.Millisecond).UnixMicro(), 10)
	for _, raw := range []string{
		`{"seq":1,"event":{"type":"network_request","category":"network","ts":1,"data":{"request_id":"old","url":"https://old.test","method":"POST"}}}`,
		`{"seq":2,"event":{"type":"network_request","category":"network","ts":` + requestTimestamp + `,"data":{"request_id":"req-1","url":"https://unrelated.test/submit","method":"POST","post_data":"password=secret&name=ok","resource_type":"XHR"}}}`,
		`{"seq":3,"event":{"type":"network_response","category":"network","ts":` + responseTimestamp + `,"data":{"request_id":"req-1","url":"https://unrelated.test/submit","method":"POST","status":201,"status_text":"Created","mime_type":"application/json","body":"{\"ok\":true}","resource_type":"XHR"}}}`,
	} {
		var event kernelsdk.BrowserTelemetryStreamResponse
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		client.applyTelemetryEvent(id, event)
	}
	events, available := client.finishSubmissionCapture(id)
	if !available || len(events) != 2 || events[0].RequestID != "req-1" || events[1].Status != 201 {
		t.Fatalf("unexpected capture: available=%t events=%+v started=%s", available, events, started)
	}
	if events[0].RequestBody == "" || strings.Contains(events[0].RequestBody, "secret") {
		t.Fatalf("request body was not redacted: %q", events[0].RequestBody)
	}
	client.telemetryMu.RLock()
	_, ok := client.captures[id]
	client.telemetryMu.RUnlock()
	if ok {
		t.Fatal("capture was not cleared")
	}
}

func TestSubmissionCaptureClearedOnContextFailure(t *testing.T) {
	client := newKernelBrowserClient(Config{SessionStore: &testSessionStore{}, TempFS: fs.NewTemporaryFilesystem()}, &testKernelAPI{})
	t.Cleanup(client.tempFS.Cleanup)
	id := types.ApplicationBrowserID("submission-2")
	client.armSubmissionCapture(id)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitForSubmissionCapture(ctx); err == nil {
		t.Fatal("expected canceled capture window")
	}
	client.clearSubmissionCapture(id)
	client.telemetryMu.RLock()
	_, ok := client.captures[id]
	client.telemetryMu.RUnlock()
	if ok {
		t.Fatal("capture was not cleared after failure")
	}
}

package kernel

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/SomtoJF/iris-worker/browser/types"
	kernelsdk "github.com/kernel/kernel-go-sdk"
)

const (
	submissionCaptureWindow = 5 * time.Second
	maxSubmissionEvidence   = 256 * 1024
	maxSubmissionBody       = 64 * 1024
)

type submissionCapture struct {
	active    bool
	startedAt time.Time
	events    []types.NetworkEvent
	size      int
}

func (c *KernelBrowserClient) armSubmissionCapture(id types.ApplicationBrowserID) {
	c.telemetryMu.Lock()
	defer c.telemetryMu.Unlock()
	c.captures[id] = &submissionCapture{active: true, startedAt: time.Now().UTC()}
}

func (c *KernelBrowserClient) finishSubmissionCapture(id types.ApplicationBrowserID) ([]types.NetworkEvent, bool) {
	c.telemetryMu.Lock()
	defer c.telemetryMu.Unlock()
	capture := c.captures[id]
	if capture == nil {
		return nil, c.telemetryUp[id]
	}
	capture.active = false
	events := append([]types.NetworkEvent(nil), capture.events...)
	available := c.telemetryUp[id]
	capture.events = nil
	delete(c.captures, id)
	return events, available
}

func (c *KernelBrowserClient) clearSubmissionCapture(id types.ApplicationBrowserID) {
	c.telemetryMu.Lock()
	defer c.telemetryMu.Unlock()
	if capture := c.captures[id]; capture != nil {
		capture.active = false
		capture.events = nil
	}
	delete(c.captures, id)
}

func (c *KernelBrowserClient) captureNetworkEvent(id types.ApplicationBrowserID, response kernelsdk.BrowserTelemetryStreamResponse) {
	c.telemetryMu.Lock()
	defer c.telemetryMu.Unlock()
	capture := c.captures[id]
	if capture == nil || !capture.active {
		return
	}
	event := response.Event
	var network types.NetworkEvent
	switch string(event.Type) {
	case "network_request":
		item := event.AsNetworkRequest()
		network = types.NetworkEvent{Kind: "request", RequestID: item.Data.RequestID, URL: redactURL(item.Data.URL), Method: item.Data.Method, ResourceType: item.Data.ResourceType, RequestBody: redactBody(item.Data.PostData), Truncated: item.Truncated}
	case "network_response":
		item := event.AsNetworkResponse()
		network = types.NetworkEvent{Kind: "response", RequestID: item.Data.RequestID, URL: redactURL(item.Data.URL), Method: item.Data.Method, ResourceType: item.Data.ResourceType, Status: int(item.Data.Status), StatusText: item.Data.StatusText, MIMEType: item.Data.MimeType, ResponseBody: redactBody(item.Data.Body), Truncated: item.Truncated}
	default:
		return
	}
	network.Sequence = response.Seq
	network.Timestamp = time.UnixMicro(event.Ts).UTC()
	if network.Timestamp.Before(capture.startedAt) {
		return
	}
	if network.RequestBody, network.Truncated = truncate(network.RequestBody, maxSubmissionBody); network.Truncated {
		// Keep the event and its truncation marker; total-size enforcement follows.
	}
	var networkResponseTruncated bool
	network.ResponseBody, networkResponseTruncated = truncate(network.ResponseBody, maxSubmissionBody)
	if networkResponseTruncated {
		network.Truncated = true
	}
	if capture.size >= maxSubmissionEvidence {
		return
	}
	remaining := maxSubmissionEvidence - capture.size
	if len(network.RequestBody)+len(network.ResponseBody) > remaining {
		if network.RequestBody != "" {
			network.RequestBody, network.Truncated = truncate(network.RequestBody, remaining)
			remaining -= len(network.RequestBody)
		}
		if network.ResponseBody != "" && remaining > 0 {
			network.ResponseBody, network.Truncated = truncate(network.ResponseBody, remaining)
		}
	}
	capture.size += len(network.RequestBody) + len(network.ResponseBody)
	capture.events = append(capture.events, network)
}

func waitForSubmissionCapture(ctx context.Context) error {
	timer := time.NewTimer(submissionCaptureWindow)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

var sensitiveBodyFields = regexp.MustCompile(`(?i)("?(?:authorization|cookie|set-cookie|csrf(?:token)?|xsrf(?:token)?|password|passcode|token|secret|api[_-]?key)"?\s*[:=]\s*)("?)[^&",}\s]+`)

func redactBody(body string) string {
	if body == "" {
		return ""
	}
	return sensitiveBodyFields.ReplaceAllString(body, `${1}${2}[REDACTED]`)
}

func redactURL(raw string) string {
	if raw == "" {
		return raw
	}
	parts := strings.SplitN(raw, "?", 2)
	if len(parts) == 1 {
		return raw
	}
	query := sensitiveBodyFields.ReplaceAllString(parts[1], `${1}${2}[REDACTED]`)
	return parts[0] + "?" + query
}

func truncate(value string, max int) (string, bool) {
	if max <= 0 {
		return "", true
	}
	if len(value) <= max {
		return value, false
	}
	return value[:max], true
}

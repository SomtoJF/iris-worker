package browser

import (
	"context"
	browserclient "github.com/SomtoJF/iris-worker/browser"
	browsertype "github.com/SomtoJF/iris-worker/browser/types"
)

func convertSubmissionAttempt(attempt browsertype.SubmissionAttempt) ClickSubmitOutput {
	out := ClickSubmitOutput{BeforeURL: attempt.BeforeURL, NewTabOpened: attempt.NewTabOpened, NetworkEvidenceAvailable: attempt.NetworkEvidenceAvailable, Requests: make([]CapturedRequest, len(attempt.Requests)), NetworkEvents: make([]NetworkEvent, len(attempt.NetworkEvents))}
	for i, request := range attempt.Requests {
		out.Requests[i] = CapturedRequest{URL: request.URL, Method: request.Method, ResourceType: request.ResourceType, StatusCode: request.StatusCode, ResponseBody: request.ResponseBody}
	}
	for i, event := range attempt.NetworkEvents {
		out.NetworkEvents[i] = NetworkEvent{Sequence: event.Sequence, Timestamp: event.Timestamp, Kind: event.Kind, RequestID: event.RequestID, URL: event.URL, Method: event.Method, ResourceType: event.ResourceType, RequestBody: event.RequestBody, Status: event.Status, StatusText: event.StatusText, MIMEType: event.MIMEType, ResponseBody: event.ResponseBody, Truncated: event.Truncated}
	}
	return out
}

func (a *Activity) ClickSubmitAndCapture(ctx context.Context, input ClickSubmitInput) (ClickSubmitOutput, error) {
	if input.Selector != "" {
		if client, ok := a.client.(browserclient.SelectorBrowserClient); ok {
			attempt, err := client.ClickSubmitSelector(ctx, applicationBrowserID(input.WorkflowID), input.Selector)
			if err != nil {
				return ClickSubmitOutput{}, err
			}
			return convertSubmissionAttempt(attempt), nil
		}
	}
	attempt, err := a.client.ClickSubmit(ctx, applicationBrowserID(input.WorkflowID), input.ElementIndex)
	if err != nil {
		return ClickSubmitOutput{}, err
	}
	out := ClickSubmitOutput{
		BeforeURL:                attempt.BeforeURL,
		NewTabOpened:             attempt.NewTabOpened,
		NetworkEvidenceAvailable: attempt.NetworkEvidenceAvailable,
		Requests:                 make([]CapturedRequest, len(attempt.Requests)),
		NetworkEvents:            make([]NetworkEvent, len(attempt.NetworkEvents)),
	}
	for i, request := range attempt.Requests {
		out.Requests[i] = CapturedRequest{
			URL: request.URL, Method: request.Method, ResourceType: request.ResourceType,
			StatusCode: request.StatusCode, ResponseBody: request.ResponseBody,
		}
	}
	for i, event := range attempt.NetworkEvents {
		out.NetworkEvents[i] = NetworkEvent{Sequence: event.Sequence, Timestamp: event.Timestamp, Kind: event.Kind, RequestID: event.RequestID, URL: event.URL, Method: event.Method, ResourceType: event.ResourceType, RequestBody: event.RequestBody, Status: event.Status, StatusText: event.StatusText, MIMEType: event.MIMEType, ResponseBody: event.ResponseBody, Truncated: event.Truncated}
	}
	return out, nil
}

func (a *Activity) VerifySubmissionState(ctx context.Context, input VerifySubmissionStateInput) (VerifySubmissionStateOutput, error) {
	state, err := a.client.VerifySubmission(ctx, applicationBrowserID(input.WorkflowID), input.BeforeURL)
	if err != nil {
		return VerifySubmissionStateOutput{}, err
	}
	return VerifySubmissionStateOutput{
		CurrentURL: state.CurrentURL, URLChanged: state.URLChanged, FormPresent: state.FormPresent,
		SuccessText: state.SuccessText, ValidationErrors: state.ValidationErrors, PageText: state.PageText,
	}, nil
}

func (a *Activity) ObserveSubmissionTelemetry(ctx context.Context, input ObserveSubmissionTelemetryInput) (ClickSubmitOutput, error) {
	observer, ok := a.client.(browserclient.SubmissionTelemetryObserver)
	if !ok {
		return ClickSubmitOutput{NetworkEvidenceAvailable: false}, nil
	}
	attempt, err := observer.ObserveSubmissionTelemetry(ctx, applicationBrowserID(input.WorkflowID))
	if err != nil {
		return ClickSubmitOutput{}, err
	}
	return convertSubmissionAttempt(attempt), nil
}

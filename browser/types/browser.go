package types

import "time"

type ApplicationBrowserID string

type MutationNotExecutedError struct {
	err error
}

func (e MutationNotExecutedError) Error() string {
	return e.err.Error()
}

func (e MutationNotExecutedError) Unwrap() error {
	return e.err
}

func MutationNotExecuted(err error) error {
	if err == nil {
		return nil
	}
	return MutationNotExecutedError{err: err}
}

type BrowserOptions struct {
	StartingURL string `json:"starting_url"`
}

type TaggedNode struct {
	Index       int     `json:"index"`
	Description string  `json:"description"`
	Name        string  `json:"name,omitempty"`
	Label       string  `json:"label,omitempty"`
	Selector    string  `json:"selector,omitempty"`
	Submit      bool    `json:"submit,omitempty"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	Width       float64 `json:"width"`
	Height      float64 `json:"height"`
	Role        string  `json:"role"`
	Value       *string `json:"value"`
	Required    *bool   `json:"required"`
	Checked     *string `json:"checked"`
}

type TaggedFileInput struct {
	Index    int     `json:"index"`
	HTML     string  `json:"html"`
	Name     string  `json:"name,omitempty"`
	Label    *string `json:"label"`
	Value    *string `json:"value"`
	Selector string  `json:"selector,omitempty"`
}

type Screenshot struct {
	Path                 string            `json:"path"`
	CurrentURL           string            `json:"current_url,omitempty"`
	HasVisibleAlerts     bool              `json:"has_visible_alerts"`
	TaggedNodes          []TaggedNode      `json:"tagged_nodes"`
	TaggedFileInputNodes []TaggedFileInput `json:"tagged_file_input_nodes"`
}

type FieldInput struct {
	ElementIndex int    `json:"element_index"`
	Selector     string `json:"selector,omitempty"`
	Text         string `json:"text"`
	Replace      bool   `json:"replace"`
}

type Captcha struct {
	Type        string            `json:"type"`
	Status      string            `json:"status,omitempty"`
	SiteKey     string            `json:"site_key"`
	PageURL     string            `json:"page_url"`
	Action      string            `json:"action"`
	Invisible   bool              `json:"invisible"`
	Extra       map[string]string `json:"extra"`
	TaskID      string            `json:"task_id,omitempty"`
	ChallengeID string            `json:"challenge_id,omitempty"`
	ErrorCode   string            `json:"error_code,omitempty"`
	Timestamp   time.Time         `json:"timestamp,omitempty"`
}

type CaptchaResult struct {
	CallbackFired bool `json:"callback_fired"`
}

type CapturedRequest struct {
	URL          string `json:"url"`
	Method       string `json:"method"`
	ResourceType string `json:"resource_type"`
	StatusCode   int    `json:"status_code"`
	ResponseBody string `json:"response_body"`
}

type NetworkEvent struct {
	Sequence     int64     `json:"sequence"`
	Timestamp    time.Time `json:"timestamp"`
	Kind         string    `json:"kind"`
	RequestID    string    `json:"request_id"`
	URL          string    `json:"url"`
	Method       string    `json:"method"`
	ResourceType string    `json:"resource_type"`
	RequestBody  string    `json:"request_body,omitempty"`
	Status       int       `json:"status,omitempty"`
	StatusText   string    `json:"status_text,omitempty"`
	MIMEType     string    `json:"mime_type,omitempty"`
	ResponseBody string    `json:"response_body,omitempty"`
	Truncated    bool      `json:"truncated,omitempty"`
}

type SubmissionAttempt struct {
	BeforeURL                string            `json:"before_url"`
	NewTabOpened             bool              `json:"new_tab_opened"`
	Requests                 []CapturedRequest `json:"requests"`
	NetworkEvents            []NetworkEvent    `json:"network_events"`
	NetworkEvidenceAvailable bool              `json:"network_evidence_available"`
}

type SubmissionState struct {
	CurrentURL       string   `json:"current_url"`
	URLChanged       bool     `json:"url_changed"`
	FormPresent      bool     `json:"form_present"`
	SuccessText      string   `json:"success_text"`
	ValidationErrors []string `json:"validation_errors"`
	PageText         string   `json:"page_text"`
}

const (
	BrowserProviderRod    = "rod"
	BrowserProviderKernel = "kernel"
)

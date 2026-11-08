package jobapplication

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/SomtoJF/iris-worker/activity/browser"
	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/aipi/types"
	jobapplicationprofile "github.com/SomtoJF/iris-worker/workflow/jobapplication/profile"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

type jevAction struct {
	Action       string
	TargetIndex  int
	ProfileField string
	Confidence   *float64
}

func runJevAction(s *agentLoopState, shot browser.TakeScreenshotOutput) (bool, error) {
	action, err := decideJevAction(s, shot)
	if err != nil {
		workflow.GetLogger(s.sessionCtx).Warn("JEV action unavailable, handing off to LLM", "error", err)
		return false, nil
	}
	if err := validateJevAction(action, shot, s.session.UserProfile); err != nil {
		workflow.GetLogger(s.sessionCtx).Warn("JEV action invalid, handing off to LLM", "error", err)
		return false, nil
	}
	if err := executeJevAction(s, action, shot); err != nil {
		return false, err
	}
	if err := sleepAfterJevAction(s.sessionCtx); err != nil {
		return false, err
	}
	return true, nil
}

func decideJevAction(s *agentLoopState, shot browser.TakeScreenshotOutput) (jevAction, error) {
	var screenshot string
	if err := workflow.ExecuteActivity(s.sessionCtx, "GetBase64Screenshot", browser.GetBase64ScreenshotInput{Path: shot.Path}).Get(s.sessionCtx, &screenshot); err != nil {
		return jevAction{}, fmt.Errorf("read JEV screenshot: %w", err)
	}
	state := map[string]interface{}{
		"current_url":  shot.CurrentURL,
		"tagged_nodes": shot.TaggedNodes,
		"file_inputs":  shot.TaggedFileInputNodes,
		"profile":      s.session.UserProfile,
	}
	stateJSON, err := json.Marshal(state)
	if err != nil {
		return jevAction{}, fmt.Errorf("marshal JEV state: %w", err)
	}

	var prompt bytes.Buffer
	if Templates.Decider == nil {
		return jevAction{}, fmt.Errorf("JEV decider prompt is not configured")
	}
	if err := Templates.Decider.Execute(&prompt, nil); err != nil {
		return jevAction{}, fmt.Errorf("render JEV decider prompt: %w", err)
	}
	request := types.JevRequest{
		Model:             "~perplexity/pplx-decider-latest",
		State:             json.RawMessage(stateJSON),
		ScreenshotDataURL: screenshot,
		Questions: map[string]types.JevQuestion{
			"action": {Type: "choice", Instructions: prompt.String(), Criteria: map[string]string{
				"type":        "type one trusted profile value into a plain text field",
				"click":       "click exactly one visible control, option, checkbox, radio, switch, select, menu item, tab, button, or continuation control",
				"scroll":      "scroll to reveal the next relevant controls",
				"none":        "take no action because the page needs another observation",
				"handoff_llm": "the action is open-ended, ambiguous, unsupported, or needs the LLM planner",
			}},
			"target_index":  {Type: "choice", Instructions: "Return the current tagged node index for the single target. Return -1 for scroll, none, or handoff_llm.", Criteria: targetIndexChoices(shot)},
			"profile_field": {Type: "choice", Instructions: "Return exactly one trusted profile field name for type, or none for every other action.", Criteria: profileFieldChoices()},
		},
		IdUser: s.input.IdUser, IdJobApplication: &s.input.IdJobApplication,
	}
	var response types.JevResponse
	jevCtx := workflow.WithActivityOptions(s.sessionCtx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 2},
	})
	if err := workflow.ExecuteActivity(jevCtx, "CallDecisions", request).Get(s.sessionCtx, &response); err != nil {
		return jevAction{}, fmt.Errorf("call JEV action decider: %w", err)
	}
	return parseJevAction(response)
}

func parseJevAction(response types.JevResponse) (jevAction, error) {
	readChoice := func(name string) (string, error) {
		answer, ok := response.Answers[name]
		if !ok || answer.Type != "choice" || strings.TrimSpace(answer.Choice) == "" {
			return "", fmt.Errorf("JEV answer %q missing", name)
		}
		return strings.TrimSpace(answer.Choice), nil
	}
	name, err := readChoice("action")
	if err != nil {
		return jevAction{}, err
	}
	indexText, err := readChoice("target_index")
	if err != nil {
		return jevAction{}, err
	}
	index, err := strconv.Atoi(indexText)
	if err != nil {
		return jevAction{}, fmt.Errorf("JEV target_index %q is not an integer", indexText)
	}
	profile, err := readChoice("profile_field")
	if err != nil {
		return jevAction{}, err
	}
	return jevAction{Action: name, TargetIndex: index, ProfileField: profile, Confidence: response.Answers["action"].Confidence}, nil
}

func validateJevAction(action jevAction, shot browser.TakeScreenshotOutput, profile jobapplicationprofile.UserProfile) error {
	validActions := map[string]bool{"type": true, "click": true, "scroll": true, "none": true, "handoff_llm": true}
	if !validActions[action.Action] {
		return fmt.Errorf("unsupported JEV action %q", action.Action)
	}
	if action.Confidence == nil || *action.Confidence < 0.75 {
		return fmt.Errorf("JEV confidence is missing or below threshold")
	}
	if action.Action == "handoff_llm" {
		return fmt.Errorf("JEV requested LLM handoff")
	}
	if action.Action == "none" {
		return nil
	}
	if action.Action == "scroll" {
		if action.TargetIndex != -1 {
			return fmt.Errorf("scroll target must be -1")
		}
		if action.ProfileField != "none" {
			return fmt.Errorf("scroll profile_field must be none")
		}
		return nil
	}
	var node *browser.SerializableTaggedNode
	for i := range shot.TaggedNodes {
		if shot.TaggedNodes[i].Index == action.TargetIndex {
			node = &shot.TaggedNodes[i]
			break
		}
	}
	if node == nil {
		return fmt.Errorf("JEV target index %d is not visible", action.TargetIndex)
	}
	if node.Submit {
		return fmt.Errorf("JEV cannot submit")
	}
	if action.Action == "click" {
		if action.ProfileField != "none" {
			return fmt.Errorf("click profile_field must be none")
		}
		if (node.Role == "checkbox" || node.Role == "radio" || node.Role == "switch") && node.Checked != nil && strings.EqualFold(*node.Checked, "true") {
			return fmt.Errorf("toggle already checked")
		}
		return nil
	}
	if action.ProfileField == "none" {
		return fmt.Errorf("type requires profile_field")
	}
	if node.Role != "textbox" && node.Role != "searchbox" && node.Role != "textarea" {
		return fmt.Errorf("target role %q is not plain text", node.Role)
	}
	if resolveJevProfileValue(action.ProfileField, profile) == "" {
		return fmt.Errorf("profile field %q has no trusted value", action.ProfileField)
	}
	return nil
}

func executeJevAction(s *agentLoopState, action jevAction, shot browser.TakeScreenshotOutput) error {
	id := s.workflowID
	target := jevTargetForIndex(shot, action.TargetIndex)
	switch action.Action {
	case "none":
		return nil
	case "scroll":
		return workflow.ExecuteActivity(s.sessionCtx, "Scroll", browser.ScrollInput{WorkflowID: id, Direction: "down", Ratio: 0.2}).Get(s.sessionCtx, nil)
	case "click":
		return workflow.ExecuteActivity(s.sessionCtx, "Click", browser.ClickInput{WorkflowID: id, ElementIndex: action.TargetIndex, Target: target}).Get(s.sessionCtx, nil)
	case "type":
		return workflow.ExecuteActivity(s.sessionCtx, "Type", browser.TypeInput{WorkflowID: id, ElementIndex: action.TargetIndex, Text: resolveJevProfileValue(action.ProfileField, s.session.UserProfile), Replace: true, Target: target}).Get(s.sessionCtx, nil)
	default:
		return fmt.Errorf("cannot execute JEV action %q", action.Action)
	}
}

func jevTargetForIndex(shot browser.TakeScreenshotOutput, index int) *sqldb.BrowserMutationTarget {
	for _, node := range shot.TaggedNodes {
		if node.Index == index {
			return mutationTargetForNode(node)
		}
	}
	return nil
}

func sleepAfterJevAction(ctx workflow.Context) error {
	delay, err := RandomRangeSideEffect(ctx, jevActionSleepMin, jevActionSleepMax)
	if err != nil {
		return err
	}
	workflow.Sleep(ctx, time.Duration(delay)*time.Second)
	return nil
}

func targetIndexChoices(shot browser.TakeScreenshotOutput) map[string]string {
	choices := map[string]string{
		"-1": "No target: scroll, none, or handoff_llm",
	}
	for _, node := range shot.TaggedNodes {
		description := strings.TrimSpace(node.Description)
		if description == "" {
			description = fmt.Sprintf("Visible %s control", node.Role)
		}
		choices[strconv.Itoa(node.Index)] = description
	}
	return choices
}

func profileFieldChoices() map[string]string {
	return map[string]string{
		"first_name":           "Candidate first name",
		"last_name":            "Candidate last name",
		"email":                "Candidate email",
		"phone":                "Candidate phone number",
		"address":              "Candidate address",
		"city":                 "Candidate city",
		"state":                "Candidate state or region",
		"zip":                  "Candidate postal code",
		"country_of_residence": "Candidate country of residence",
		"gender":               "Candidate gender",
		"date_of_birth":        "Candidate date of birth",
		"salary_min":           "Candidate minimum salary",
		"salary_max":           "Candidate maximum salary",
		"salary_currency":      "Candidate salary currency",
		"linkedin_url":         "Candidate LinkedIn URL",
		"portfolio_link":       "Candidate portfolio URL",
		"notice_period_days":   "Candidate notice period in days",
		"none":                 "No profile field",
	}
}

func resolveJevProfileValue(field string, profile jobapplicationprofile.UserProfile) string {
	switch field {
	case "first_name":
		return profile.FirstName
	case "last_name":
		return profile.LastName
	case "email":
		return profile.Email
	case "phone":
		return profile.Phone
	case "address":
		return profile.Address
	case "city":
		return profile.City
	case "state":
		return profile.State
	case "zip":
		return profile.Zip
	case "country_of_residence":
		return profile.CountryOfResidence
	case "gender":
		return profile.Gender
	case "date_of_birth":
		return profile.DateOfBirth
	case "salary_currency":
		return profile.SalaryCurrency
	case "linkedin_url":
		if profile.LinkedInUrl != nil {
			return *profile.LinkedInUrl
		}
	case "portfolio_link":
		if profile.PortfolioLink != nil {
			return *profile.PortfolioLink
		}
	case "salary_min":
		if profile.SalaryMin != nil {
			return strconv.FormatFloat(*profile.SalaryMin, 'f', -1, 64)
		}
	case "salary_max":
		if profile.SalaryMax != nil {
			return strconv.FormatFloat(*profile.SalaryMax, 'f', -1, 64)
		}
	case "notice_period_days":
		if profile.NoticePeriodDays != nil {
			return strconv.Itoa(*profile.NoticePeriodDays)
		}
	}
	return ""
}

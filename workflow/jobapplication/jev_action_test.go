package jobapplication

import (
	"testing"

	"github.com/SomtoJF/iris-worker/activity/browser"
	"github.com/SomtoJF/iris-worker/aipi/types"
	jobapplicationprofile "github.com/SomtoJF/iris-worker/workflow/jobapplication/profile"
)

func TestParseJevActionAllowsProfileFieldNone(t *testing.T) {
	confidence := 0.9
	action, err := parseJevAction(types.JevResponse{Answers: map[string]types.JevAnswer{
		"action":        {Type: "choice", Choice: "click", Confidence: &confidence},
		"target_index":  {Type: "choice", Choice: "4"},
		"profile_field": {Type: "choice", Choice: "none"},
	}})
	if err != nil || action.Action != "click" || action.TargetIndex != 4 || action.ProfileField != "none" {
		t.Fatalf("JEV action = %+v, err = %v", action, err)
	}
}

func TestValidateJevActionRejectsOpenEndedType(t *testing.T) {
	value := ""
	err := validateJevAction(jevAction{Action: "type", TargetIndex: 1, ProfileField: "email"}, browser.TakeScreenshotOutput{
		TaggedNodes: []browser.SerializableTaggedNode{{Index: 1, Role: "textbox", Value: &value}},
	}, jobapplicationprofile.UserProfile{})
	if err == nil {
		t.Fatal("open-ended JEV type unexpectedly validated")
	}
}

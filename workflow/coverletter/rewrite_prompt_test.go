package coverletter

import (
	"strings"
	"testing"

	"github.com/SomtoJF/iris-worker/helper"
)

func TestFullAnalysisPromptUsesRewriteInput(t *testing.T) {
	system, err := helper.LoadTemplate("workflow/coverletter/prompt/coverletter/system.go.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	user, err := helper.LoadTemplate("workflow/coverletter/prompt/coverletter/user.go.tmpl")
	if err != nil {
		t.Fatal(err)
	}

	data := coverLetterPromptData{
		EditInstructions:   "Shorten the introduction and make it more formal.",
		CurrentCoverLetter: "My current cover letter.",
	}
	userPrompt, err := executeTemplateToString(user, data)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{data.EditInstructions, data.CurrentCoverLetter} {
		if !strings.Contains(userPrompt, expected) {
			t.Errorf("rewrite user prompt missing %q", expected)
		}
	}
	systemPrompt, err := executeTemplateToString(system, data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(systemPrompt, "Apply the requested edits") || strings.Contains(systemPrompt, "exact 3-paragraph structure") {
		t.Error("system prompt should honor requested structure when rewriting")
	}

	systemPrompt, err = executeTemplateToString(system, coverLetterPromptData{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(systemPrompt, "exact 3-paragraph structure") {
		t.Error("new letters should retain the default structure")
	}
}

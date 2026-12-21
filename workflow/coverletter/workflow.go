package coverletter

import (
	"bytes"
	"fmt"
	"strings"
	"text/template"
	"time"

	sqldb "github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/helper"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

type TemplateSet struct {
	System     *template.Template
	User       *template.Template
	EditSystem *template.Template
	EditUser   *template.Template
}

var Templates TemplateSet

type CoverLetterWorkflowInput struct {
	IdCoverLetter    uint              `json:"id_cover_letter"`
	IdJobApplication *uint             `json:"id_job_application,omitempty"`
	IdUser           uint              `json:"id_user"`
	WorkflowID       *string           `json:"workflow_id,omitempty"`
	ElementIndex     *int              `json:"element_index,omitempty"`
	EditInstructions *EditInstructions `json:"edit_instructions,omitempty"`
	// UltraWrite only applies when EditInstructions is set: true runs the full
	// analysis write instead of the lightweight edit. Ignored when generating
	// from scratch (no EditInstructions), where the full analysis always runs.
	UltraWrite       bool `json:"ultra_write,omitempty"`
	ResumeAutoSelect bool `json:"resume_auto_select,omitempty"`
}

type EditInstructions struct {
	Instructions string `json:"instructions"`
}

type coverLetterPromptData struct {
	IdJobApplication   uint                     `json:"id_job_application"`
	IdUser             uint                     `json:"id_user"`
	CompanyName        string                   `json:"company_name"`
	JobTitle           string                   `json:"job_title"`
	JobDescription     string                   `json:"job_description"`
	CandidateResume    string                   `json:"candidate_resume"`
	CompanyPages       []sqldb.WebsiteCachePage `json:"company_pages"`
	CompanyProfile     *sqldb.CompanyDetails    `json:"company_profile,omitempty"`
	CurrentCoverLetter string                   `json:"current_cover_letter,omitempty"`
	EditInstructions   string                   `json:"edit_instructions,omitempty"`
}

type editCoverLetterPromptData struct {
	CompanyName        string `json:"company_name"`
	JobTitle           string `json:"job_title"`
	JobDescription     string `json:"job_description"`
	CandidateResume    string `json:"candidate_resume"`
	CurrentCoverLetter string `json:"current_cover_letter"`
	EditInstructions   string `json:"edit_instructions"`
}

type taskPriorities struct {
	MostImportant []string `json:"most_important"`
	LessImportant []string `json:"less_important"`
	Negotiable    []string `json:"negotiable"`
}

type qualificationMatch struct {
	Requirement   string `json:"requirement"`
	Qualification string `json:"qualification"`
	StoryTheme    string `json:"story_theme"`
	Connection    string `json:"connection"`
}

type coverLetterLLMResponse struct {
	TasksOrSkills        taskPriorities       `json:"tasks_or_skills"`
	QualificationMatches []qualificationMatch `json:"qualification_matches"`
	CompanyReasons       []string             `json:"company_reasons"`
	SummaryStatement     string               `json:"summary_statement"`
	Opener               string               `json:"opener"`
	CoverLetter          string               `json:"cover_letter"`
}

func SetTemplates() {
	var err error
	Templates.System, err = helper.LoadTemplate("workflow/coverletter/prompt/coverletter/system.go.tmpl")
	if err != nil {
		panic(err)
	}
	Templates.User, err = helper.LoadTemplate("workflow/coverletter/prompt/coverletter/user.go.tmpl")
	if err != nil {
		panic(err)
	}
	Templates.EditSystem, err = helper.LoadTemplate("workflow/coverletter/prompt/edit/system.go.tmpl")
	if err != nil {
		panic(err)
	}
	Templates.EditUser, err = helper.LoadTemplate("workflow/coverletter/prompt/edit/user.go.tmpl")
	if err != nil {
		panic(err)
	}
}

func CoverLetterWorkflow(ctx workflow.Context, input CoverLetterWorkflowInput) (map[string]interface{}, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CoverLetterWorkflow started", "input", input)

	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    15 * time.Second,
			MaximumAttempts:    3,
		},
	})

	isEditMode := input.EditInstructions != nil
	// UltraWrite only matters in edit mode. Full analysis runs when generating
	// from scratch, or when editing with UltraWrite explicitly requested.
	isFullAnalysis := !isEditMode || input.UltraWrite

	// fetch required data (preloads JobApplicationData only when editing)
	data, err := fetchCoverLetterData(ctx, input, isEditMode)
	if err != nil {
		return nil, err
	}

	out, err := generateCoverLetterForInput(ctx, input, data, isFullAnalysis)
	if err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"cover_letter": out.CoverLetter,
		"word_count":   len(strings.Fields(out.CoverLetter)),
	}, nil
}

func generateCoverLetterForInput(ctx workflow.Context, input CoverLetterWorkflowInput, data coverLetterFetchedData, isFullAnalysis bool) (coverLetterLLMResponse, error) {
	if isFullAnalysis {
		if workflow.GetVersion(ctx, "shared-company-profile", workflow.DefaultVersion, 1) == workflow.DefaultVersion {
			pages := gatherCompanyInfo(ctx, strings.TrimSpace(data.CompanyName), strings.TrimSpace(data.JobDescription),
				input.IdUser, input.IdJobApplication)
			return generateCoverLetterFromData(ctx, input, data, pages)
		}
		data.CompanyProfile = getCompanyProfile(ctx, input, data)
		return generateCoverLetterFromData(ctx, input, data, nil)
	}

	if data.CurrentCoverLetter == nil || strings.TrimSpace(*data.CurrentCoverLetter) == "" {
		return coverLetterLLMResponse{}, fmt.Errorf("cannot edit: no existing cover letter")
	}

	return generateEditedCoverLetter(ctx, input, data)
}

func generateEditedCoverLetter(ctx workflow.Context, input CoverLetterWorkflowInput, data coverLetterFetchedData) (coverLetterLLMResponse, error) {
	promptData := editCoverLetterPromptData{
		CompanyName:        strings.TrimSpace(data.CompanyName),
		JobTitle:           strings.TrimSpace(data.JobTitle),
		JobDescription:     strings.TrimSpace(data.JobDescription),
		CandidateResume:    strings.TrimSpace(data.Resume.Content),
		CurrentCoverLetter: strings.TrimSpace(*data.CurrentCoverLetter),
		EditInstructions:   strings.TrimSpace(input.EditInstructions.Instructions),
	}

	systemPrompt, err := executeTemplateToString(Templates.EditSystem, promptData)
	if err != nil {
		return coverLetterLLMResponse{}, fmt.Errorf("render edit system prompt: %w", err)
	}
	userPrompt, err := executeTemplateToString(Templates.EditUser, promptData)
	if err != nil {
		return coverLetterLLMResponse{}, fmt.Errorf("render edit user prompt: %w", err)
	}

	return editCoverLetter(ctx, systemPrompt, userPrompt, input.IdUser, input.IdJobApplication)
}

func generateCoverLetterFromData(ctx workflow.Context, input CoverLetterWorkflowInput, data coverLetterFetchedData, companyPages []sqldb.WebsiteCachePage) (coverLetterLLMResponse, error) {
	promptData := coverLetterPromptData{
		IdUser:           input.IdUser,
		IdJobApplication: derefUint(input.IdJobApplication),
		CompanyName:      strings.TrimSpace(data.CompanyName),
		JobTitle:         strings.TrimSpace(data.JobTitle),
		JobDescription:   strings.TrimSpace(data.JobDescription),
		CandidateResume:  strings.TrimSpace(data.Resume.Content),
		CompanyPages:     companyPages,
		CompanyProfile:   data.CompanyProfile,
	}
	if input.EditInstructions != nil {
		promptData.EditInstructions = strings.TrimSpace(input.EditInstructions.Instructions)
		if data.CurrentCoverLetter != nil {
			promptData.CurrentCoverLetter = strings.TrimSpace(*data.CurrentCoverLetter)
		}
	}

	systemPrompt, err := executeTemplateToString(Templates.System, promptData)
	if err != nil {
		return coverLetterLLMResponse{}, fmt.Errorf("render system prompt: %w", err)
	}
	userPrompt, err := executeTemplateToString(Templates.User, promptData)
	if err != nil {
		return coverLetterLLMResponse{}, fmt.Errorf("render user prompt: %w", err)
	}

	return generateCoverLetter(ctx, systemPrompt, userPrompt, input.IdUser, input.IdJobApplication)
}

func executeTemplateToString(t *template.Template, data any) (string, error) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

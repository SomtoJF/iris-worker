package companyresearch

import (
	"fmt"
	"strings"
	"time"

	"github.com/SomtoJF/iris-worker/activity/realtimeevent"
	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

type Input struct {
	IdJobApplication uint   `json:"id_job_application"`
	JobDescription   string `json:"job_description"`
}

type Result struct {
	Researched      bool                  `json:"researched"`
	ResearchResults *sqldb.CompanyDetails `json:"researchResults"`
	CompanyID       uint                  `json:"companyId,omitempty"`
	IndexedEvidence *IndexedEvidence      `json:"indexedEvidence,omitempty"`
}

type ResolveInput struct {
	IdUser           uint   `json:"id_user"`
	IdJobApplication *uint  `json:"id_job_application,omitempty"`
	CompanyName      string `json:"company_name"`
	URL              string `json:"url"`
	JobDescription   string `json:"job_description"`
}

const separateCompanyLinkVersion = "separate-company-link"

func CompanyResearchWorkflow(ctx workflow.Context, input Input) (Result, error) {
	ctx = withResearchActivityOptions(ctx)

	var application sqldb.JobApplication
	if err := workflow.ExecuteActivity(ctx, "GetJobApplication", sqldb.GetJobApplicationInput{
		IdJobApplication: input.IdJobApplication,
	}).Get(ctx, &application); err != nil {
		return Result{}, fmt.Errorf("get job application: %w", err)
	}
	name := strings.TrimSpace(application.CompanyName)
	if application.DeletedAt != nil || name == "" || strings.EqualFold(name, "Pending-Company-Name") {
		return Result{}, nil
	}

	resolveInput := ResolveInput{
		IdUser: application.UserId, IdJobApplication: &application.IdJobApplication,
		CompanyName: name, URL: application.Url, JobDescription: input.JobDescription,
	}
	if workflow.GetVersion(ctx, separateCompanyLinkVersion, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return researchAndLinkLegacy(ctx, application, resolveInput)
	}

	result, err := resolveCompany(ctx, resolveInput)
	if err != nil || result.CompanyID == 0 {
		return result, err
	}
	if err := workflow.ExecuteActivity(ctx, "SaveApplicationCompany", sqldb.SaveApplicationCompanyInput{
		IdJobApplication: application.IdJobApplication, IdUser: application.UserId,
		CachedCompanyID: result.CompanyID, LookupTime: workflow.Now(ctx).UTC(),
	}).Get(ctx, nil); err != nil {
		return Result{}, fmt.Errorf("link application company: %w", err)
	}
	publishApplicationCompanyUpdated(ctx, application)
	return result, nil
}

// ResolveCompanyWorkflow resolves the shared company profile without linking caller records.
func ResolveCompanyWorkflow(ctx workflow.Context, input ResolveInput) (Result, error) {
	input.CompanyName = strings.TrimSpace(input.CompanyName)
	if input.CompanyName == "" {
		return Result{}, nil
	}
	return resolveCompany(withResearchActivityOptions(ctx), input)
}

func withResearchActivityOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: time.Second, MaximumInterval: 15 * time.Second, MaximumAttempts: 3,
		},
	})
}

func resolveCompany(ctx workflow.Context, input ResolveInput) (Result, error) {
	candidate, lookupTime, err := findCompany(ctx, input)
	if err != nil || candidate.CompanyID != 0 || candidate.ResearchResults == nil {
		return candidate, err
	}

	var company sqldb.CompanyMatch
	if err := workflow.ExecuteActivity(ctx, "SaveResearchedCompany", sqldb.SaveResearchedCompanyInput{
		PostingCompanyName: input.CompanyName, Company: *candidate.ResearchResults,
		LookupTime: lookupTime, ResearchExpiry: workflow.Now(ctx).UTC().AddDate(0, 6, 0),
	}).Get(ctx, &company); err != nil {
		return Result{}, fmt.Errorf("save researched company: %w", err)
	}
	candidate.CompanyID = company.ID
	candidate.ResearchResults = &company.CompanyDetails
	return candidate, nil
}

func findCompany(ctx workflow.Context, input ResolveInput) (Result, time.Time, error) {
	data := promptData{CompanyName: input.CompanyName, URL: input.URL, JobDescription: input.JobDescription}
	lookup, err := lookupCompany(ctx, input, data)
	if err != nil {
		return Result{}, time.Time{}, err
	}
	if len(lookup.Matches) == 1 {
		match := lookup.Matches[0]
		return Result{CompanyID: match.ID, ResearchResults: &match.CompanyDetails}, lookup.ExpiresAfter, nil
	}
	result, err := researchOnWeb(ctx, input, data)
	return result, lookup.ExpiresAfter, err
}

func researchAndLinkLegacy(ctx workflow.Context, application sqldb.JobApplication, input ResolveInput) (Result, error) {
	result, lookupTime, err := findCompany(ctx, input)
	if err != nil {
		return Result{}, err
	}
	save := sqldb.SaveApplicationCompanyInput{
		IdJobApplication: application.IdJobApplication, IdUser: application.UserId,
		LookupTime: lookupTime, CachedCompanyID: result.CompanyID,
	}
	if result.CompanyID == 0 {
		if result.ResearchResults == nil {
			publishApplicationCompanyUpdated(ctx, application)
			return result, nil
		}
		save.Researched = result.ResearchResults
		save.ResearchExpiry = workflow.Now(ctx).UTC().AddDate(0, 6, 0)
	}

	var company sqldb.CompanyDetails
	if err := workflow.ExecuteActivity(ctx, "SaveApplicationCompany", save).Get(ctx, &company); err != nil {
		return Result{}, fmt.Errorf("save application company: %w", err)
	}
	publishApplicationCompanyUpdated(ctx, application)
	return Result{Researched: result.Researched, ResearchResults: &company, IndexedEvidence: result.IndexedEvidence}, nil
}

func publishApplicationCompanyUpdated(ctx workflow.Context, application sqldb.JobApplication) {
	if err := workflow.ExecuteActivity(ctx, "PublishRedisEvent", application.UserId,
		string(realtimeevent.EventApplicationCompanyUpdated), map[string]string{"id": application.IdExternal.String()},
	).Get(ctx, nil); err != nil {
		workflow.GetLogger(ctx).Error("Failed to publish company update", "id_job_application", application.IdJobApplication, "error", err)
	}
}

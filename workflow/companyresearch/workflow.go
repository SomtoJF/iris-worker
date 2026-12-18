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
}

func CompanyResearchWorkflow(ctx workflow.Context, input Input) (Result, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: time.Second, MaximumInterval: 15 * time.Second, MaximumAttempts: 3,
		},
	})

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

	result, err := researchCompany(ctx, application, input.JobDescription)
	if err != nil {
		return Result{}, err
	}
	if err := workflow.ExecuteActivity(ctx, "PublishRedisEvent", application.UserId,
		string(realtimeevent.EventApplicationCompanyUpdated), map[string]string{"id": application.IdExternal.String()},
	).Get(ctx, nil); err != nil {
		workflow.GetLogger(ctx).Error("Failed to publish company update", "id_job_application", application.IdJobApplication, "error", err)
	}
	return result, nil
}

func researchCompany(ctx workflow.Context, application sqldb.JobApplication, jobDescription string) (Result, error) {
	data := promptData{
		CompanyName: strings.TrimSpace(application.CompanyName), URL: application.Url, JobDescription: jobDescription,
	}
	lookup, err := lookupCompany(ctx, application, data)
	if err != nil {
		return Result{}, err
	}

	save := sqldb.SaveApplicationCompanyInput{
		IdJobApplication: application.IdJobApplication, IdUser: application.UserId, LookupTime: lookup.ExpiresAfter,
	}
	var result Result
	if len(lookup.Matches) == 1 {
		save.CachedCompanyID = lookup.Matches[0].ID
	} else {
		result, err = researchOnWeb(ctx, application, data)
		if err != nil || result.ResearchResults == nil {
			return result, err
		}
		save.Researched = result.ResearchResults
		save.ResearchExpiry = workflow.Now(ctx).UTC().AddDate(0, 6, 0)
	}

	var company sqldb.CompanyDetails
	if err := workflow.ExecuteActivity(ctx, "SaveApplicationCompany", save).Get(ctx, &company); err != nil {
		return Result{}, fmt.Errorf("save application company: %w", err)
	}
	result.ResearchResults = &company
	return result, nil
}

package coverletter

import (
	"time"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/workflow/companyresearch"
	"go.temporal.io/sdk/workflow"
)

const coverLetterResearchTimeout = 45 * time.Second

func getCompanyProfile(ctx workflow.Context, input CoverLetterWorkflowInput, data coverLetterFetchedData) *sqldb.CompanyDetails {
	logger := workflow.GetLogger(ctx)
	var linked *sqldb.CoverLetterCompany
	if err := workflow.ExecuteActivity(ctx, "GetCoverLetterCompany", sqldb.GetCoverLetterCompanyInput{
		IdUser: input.IdUser, IdCoverLetter: input.IdCoverLetter, IdJobApplication: data.IdJobApplication,
	}).Get(ctx, &linked); err != nil {
		logger.Warn("Failed to load linked company for cover letter", "error", err)
	}

	if data.IdJobApplication != nil {
		if linked != nil {
			return &linked.CompanyDetails
		}
		return nil
	}
	if linked != nil && linked.ResearchExpiry.After(workflow.Now(ctx)) {
		return &linked.CompanyDetails
	}

	childCtx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{WorkflowExecutionTimeout: coverLetterResearchTimeout})
	var company companyresearch.Result
	if err := workflow.ExecuteChildWorkflow(childCtx, companyresearch.ResolveCompanyWorkflow, companyresearch.ResolveInput{
		IdUser: input.IdUser, CompanyName: data.CompanyName, URL: data.JobURL, JobDescription: data.JobDescription,
	}).Get(ctx, &company); err != nil {
		logger.Warn("Company research unavailable for cover letter", "error", err)
		return nil
	}
	if company.CompanyID == 0 || company.ResearchResults == nil {
		return nil
	}
	if err := workflow.ExecuteActivity(ctx, "LinkCoverLetterCompany", sqldb.LinkCoverLetterCompanyInput{
		IdCoverLetter: input.IdCoverLetter, IdUser: input.IdUser, CompanyID: company.CompanyID,
		WorkflowID: workflow.GetInfo(ctx).WorkflowExecution.ID,
	}).Get(ctx, nil); err != nil {
		logger.Warn("Failed to link researched company to cover letter", "error", err)
	}
	return company.ResearchResults
}

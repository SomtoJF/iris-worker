package initiateapplication

import (
	"context"
	"errors"
	"testing"

	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/aipi/types"
	"github.com/SomtoJF/iris-worker/workflow/companyresearch"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
)

func TestInitiationStartsCompanyResearchWithoutWaitingForResult(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	env.RegisterActivityWithOptions(func(context.Context, sqldb.GetJobApplicationInput) (sqldb.JobApplication, error) {
		return sqldb.JobApplication{IdJobApplication: 14, UserId: 7, Url: "https://example.org/job"}, nil
	}, activity.RegisterOptions{Name: "GetJobApplication"})
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"data": "Acme makes widgets"}, nil
	}, activity.RegisterOptions{Name: "ScrapeWebPage"})
	env.RegisterActivityWithOptions(func(context.Context, types.JevRequest) (types.JevResponse, error) {
		yes := types.JevAnswer{Type: "noul", Noul: floatPointer(1)}
		return types.JevResponse{Answers: map[string]types.JevAnswer{"is_valid_job_posting": yes, "has_job_description": yes}}, nil
	}, activity.RegisterOptions{Name: "CallDecisions"})
	env.RegisterActivityWithOptions(func(context.Context, types.AIPIRequest) (types.AIPIResponse, error) {
		return types.AIPIResponse{Content: `{"job_title":"Engineer","company_name":"Acme","job_description":"Acme makes widgets","is_valid_job_posting":true}`}, nil
	}, activity.RegisterOptions{Name: "CallLLM"})
	env.RegisterActivityWithOptions(func(context.Context, sqldb.UpdateJobApplicationInput) error {
		return nil
	}, activity.RegisterOptions{Name: "UpdateJobApplication"})
	env.RegisterActivityWithOptions(func(context.Context, uint, string, interface{}) error {
		return nil
	}, activity.RegisterOptions{Name: "PublishRedisEvent"})

	env.OnWorkflow(companyresearch.CompanyResearchWorkflow, mock.Anything, companyresearch.Input{
		IdJobApplication: 14, JobDescription: "Acme makes widgets",
	}).Return(companyresearch.Result{}, errors.New("research unavailable")).Once()

	env.ExecuteWorkflow(InitiateApplicationWorkflow, InitiateApplicationWorkflowInput{IdJobApplication: 14})
	require.NoError(t, env.GetWorkflowError())
	env.AssertExpectations(t)
}

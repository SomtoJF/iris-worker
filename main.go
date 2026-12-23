package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/SomtoJF/iris-worker/activity/browser"
	"github.com/SomtoJF/iris-worker/activity/captcha"
	"github.com/SomtoJF/iris-worker/activity/llm"
	"github.com/SomtoJF/iris-worker/activity/realtimeevent"
	s3Activities "github.com/SomtoJF/iris-worker/activity/s3"
	sqldbActivity "github.com/SomtoJF/iris-worker/activity/sqldb"
	"github.com/SomtoJF/iris-worker/activity/web"
	"github.com/SomtoJF/iris-worker/common"
	"github.com/SomtoJF/iris-worker/initializers/env"
	"github.com/SomtoJF/iris-worker/workflow/autofill"
	"github.com/SomtoJF/iris-worker/workflow/browserpool"
	"github.com/SomtoJF/iris-worker/workflow/companyresearch"
	"github.com/SomtoJF/iris-worker/workflow/coverletter"
	"github.com/SomtoJF/iris-worker/workflow/handleuseraction"
	"github.com/SomtoJF/iris-worker/workflow/initiateapplication"
	"github.com/SomtoJF/iris-worker/workflow/jobapplication"
	"github.com/SomtoJF/iris-worker/workflow/jobdiscovery"
	"github.com/SomtoJF/iris-worker/workflow/processresume"
	"github.com/SomtoJF/iris-worker/workflow/submitapplication"
	"github.com/SomtoJF/iris-worker/workflow/summarizeissue"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
)

type TaskQueueName string

const (
	JobApplicationTaskQueueName TaskQueueName = "job-application"
)

func init() {
	err := env.LoadEnvVariables()
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	dependencies, err := common.MakeDependencies()
	if err != nil {
		log.Fatal(err)
	}
	defer dependencies.Cleanup()

	temporalClient := dependencies.GetTemporalClient()

	loadTemplates()

	w := worker.New(temporalClient, string(JobApplicationTaskQueueName), worker.Options{
		EnableSessionWorker: true,
	})

	registerJobApplicationWorkflows(w)
	registerJobApplicationActivities(w, dependencies)

	if err := startBrowserPoolWorkflow(temporalClient, os.Getenv("BROWSER_POOL_WORKFLOW_ID")); err != nil {
		log.Fatal(err)
	}

	// Start listening to the Task Queue.
	err = w.Run(worker.InterruptCh())
	if err != nil {
		log.Fatalln("worker failed: ", err)
	}
}

func registerJobApplicationWorkflows(w worker.Worker) {
	w.RegisterWorkflow(jobapplication.JobApplicationWorkflow)
	w.RegisterWorkflow(browserpool.BrowserPoolWorkflow)
	w.RegisterWorkflow(autofill.AutofillApplicationWorkflow)
	w.RegisterWorkflow(initiateapplication.InitiateApplicationWorkflow)
	w.RegisterWorkflow(companyresearch.CompanyResearchWorkflow)
	w.RegisterWorkflow(companyresearch.ResolveCompanyWorkflow)
	w.RegisterWorkflow(processresume.ProcessResumeWorkflow)
	w.RegisterWorkflow(coverletter.CoverLetterWorkflow)
	w.RegisterWorkflow(submitapplication.SubmitApplicationWorkflow)
	w.RegisterWorkflow(handleuseraction.HandleUserActionWorkflow)
	w.RegisterWorkflow(jobdiscovery.JobDiscoveryWorkflow)
	w.RegisterWorkflow(jobdiscovery.EnrichJobSearchWorkflow)
	w.RegisterWorkflow(summarizeissue.SummarizeIssueWorkflow)
}

func registerJobApplicationActivities(w worker.Worker, dependencies common.Dependencies) {
	db := dependencies.GetDB()
	s3Manager := dependencies.GetS3Manager()
	aipiClient := dependencies.GetAIPIClient()
	browserClient := dependencies.GetBrowserClient()

	sqldbActivities := sqldbActivity.NewActivitiesWithBrowserProvider(
		db,
		sqldbActivity.BrowserProvider(browserClient.GetBrowserProvider()),
	)
	w.RegisterActivity(sqldbActivities)

	llmActivities := llm.NewActivity(aipiClient)
	w.RegisterActivity(llmActivities)
	w.RegisterActivity(llm.NewResumeSelector(llmActivities, sqldbActivity.NewResumeSelectionStore(db)))

	browserActivities := browser.NewActivities(browserClient, sqldbActivity.NewBrowserStore(db))
	w.RegisterActivity(browserActivities)

	webActivities := web.NewActivity(db)
	w.RegisterActivity(webActivities)

	s3Activity := s3Activities.NewActivity(s3Manager)
	w.RegisterActivity(s3Activity)

	realtimeEventActivities := realtimeevent.NewActivities()
	w.RegisterActivity(realtimeEventActivities)

	captchaActivities := captcha.NewActivities()
	w.RegisterActivity(captchaActivities)
}

func loadTemplates() {
	jobapplication.SetTemplates()
	autofill.SetTemplates()
	coverletter.SetTemplates()
	handleuseraction.SetTemplates()
	if err := jobdiscovery.SetTemplates(); err != nil {
		log.Fatal(err)
	}
}

func startBrowserPoolWorkflow(temporalClient client.Client, workflowID string) error {
	if workflowID == "" {
		return fmt.Errorf("BROWSER_POOL_WORKFLOW_ID environment variable is not set")
	}

	_, err := temporalClient.ExecuteWorkflow(
		context.Background(),
		client.StartWorkflowOptions{
			ID:        workflowID,
			TaskQueue: string(JobApplicationTaskQueueName),
		},
		browserpool.BrowserPoolWorkflow,
		browserpool.BrowserPoolWorkflowInput{},
	)
	if temporal.IsWorkflowExecutionAlreadyStartedError(err) {
		log.Printf("Browser pool workflow %q is already running", workflowID)
		return nil
	}
	if err != nil {
		return fmt.Errorf("start browser pool workflow %q: %w", workflowID, err)
	}

	log.Printf("Started browser pool workflow %q", workflowID)
	return nil
}

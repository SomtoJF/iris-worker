package coverletter

import (
	"time"

	"github.com/SomtoJF/iris-worker/activity/llm"
	"github.com/SomtoJF/iris-worker/activity/sqldb"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

func selectCoverLetterResume(ctx workflow.Context, userID uint, letter sqldb.CoverLetter) (uint, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 35 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: time.Second,
			MaximumAttempts: 2,
		},
	})
	var resumeID uint
	err := workflow.ExecuteActivity(ctx, "SelectCoverLetterResume", llm.CoverLetterResumeSelectionInput{
		CoverLetterID: letter.IdCoverLetter, WorkflowID: workflow.GetInfo(ctx).WorkflowExecution.ID,
		UserID: userID, FallbackID: letter.ResumeId, JobDescription: letter.JobDescription,
	}).Get(ctx, &resumeID)
	return resumeID, err
}

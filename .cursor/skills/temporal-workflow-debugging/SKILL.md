---
name: temporal-workflow-debugging
description: >-
  Debug Temporal workflows by workflow ID with the Temporal CLI. Use when
  inspecting workflow history, activity inputs/outputs, retries, failures,
  pending activities, signals, timers, or replay behavior.
---

# Temporal Workflow Debugging

Use the user-provided workflow ID as the source of truth. Do not inspect a different run unless explicitly requested.

## Prerequisites

- Run commands from the Temporal service repository.
- Temporal server reachable at `localhost:7233`.
- `temporal` CLI installed.

## Inspect a workflow

Set the exact ID:

```bash
WF_ID='paste-exact-workflow-id'
```

Check status and pending work:

```bash
temporal workflow describe --address localhost:7233 --namespace default --workflow-id "$WF_ID"
```

Read detailed history:

```bash
temporal workflow show --address localhost:7233 --namespace default --workflow-id "$WF_ID" --detailed
```

For large histories, save once and search locally:

```bash
temporal workflow show --address localhost:7233 --namespace default --workflow-id "$WF_ID" --detailed > /tmp/temporal-workflow.txt
rg -n -C 8 'ActivityTaskFailed|ActivityTaskTimedOut|CallDecisions|LastFailure|failure|retryState|WorkflowExecution' /tmp/temporal-workflow.txt
```

## Diagnose activity failures

For each failing activity, capture:

1. `ActivityTaskScheduled`: activity type, input, retry policy, and timeouts.
2. `ActivityTaskStarted`: attempt and worker identity/build ID.
3. `ActivityTaskFailed` or timeout: root failure message, cause, source, and retry state.
4. Nearby successful activities: outputs and state immediately before failure.

Compare the serialized activity input with the activity/API contract. Treat HTTP 4xx schema errors as request-shape bugs, not retry problems.

## Debug workflow behavior

- Use event IDs to correlate scheduled, started, completed, failed, and retried activities.
- Check worker build ID when behavior differs between runs.
- Inspect timers, signals, cancellation requests, and child workflows around the failure.
- For browser workflows, correlate `TakeScreenshot` tagged-node indices with the following `Click`, `Type`, or `TypeMultiple` input. Use painted indices from the latest screenshot; never assume slice position equals index.
- For CAPTCHA issues, inspect `DetectCaptcha` activity results and provider-specific telemetry before changing gates.
- For LLM/JEV issues, inspect the exact serialized request and upstream HTTP error.

## Live monitoring

```bash
temporal workflow show --address localhost:7233 --namespace default --workflow-id "$WF_ID" --follow
```

Use `--follow` only after obtaining the exact workflow ID. If the workflow is stuck, inspect pending activities and their last failure before cancelling.

## Safe iteration

- Diagnose first; do not mutate or cancel unless requested or clearly required by the debugging loop.
- After a code fix, use a fresh workflow ID. Existing workflow history tests old code and browser sessions may be process-local.
- Keep the original workflow ID in every report.
- Report concise evidence: workflow ID, failing event/activity, exact error, likely cause, and next action.

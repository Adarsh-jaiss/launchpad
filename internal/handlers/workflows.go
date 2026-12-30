package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
)

type WorkflowsHandler struct{}

func NewWorkflowsHandler() *WorkflowsHandler {
	return &WorkflowsHandler{}
}

func (h *WorkflowsHandler) ListWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	owner := r.PathValue("owner")
	name := r.PathValue("name")
	client := gh.NewClient(r.Context(), user.OAuthToken)

	runs, err := gh.ListWorkflowRuns(r.Context(), client, owner, name, 20)
	if err != nil {
		slog.Error("list workflow runs", "repo", owner+"/"+name)
		renderer.Partial(w, "workflow_runs", map[string]any{
			"Error": "Failed to load workflow runs",
		})
		return
	}

	renderer.Partial(w, "workflow_runs", map[string]any{
		"Runs":  runs,
		"Owner": owner,
		"Name":  name,
	})
}

func (h *WorkflowsHandler) GetRunJobs(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	owner := r.PathValue("owner")
	name := r.PathValue("name")
	runIDStr := r.PathValue("runID")
	client := gh.NewClient(r.Context(), user.OAuthToken)

	runID, err := strconv.ParseInt(runIDStr, 10, 64)
	if err != nil || runID <= 0 {
		http.Error(w, "invalid run ID", http.StatusBadRequest)
		return
	}

	var attempt int64
	if value := r.URL.Query().Get("attempt"); value != "" {
		attempt, err = strconv.ParseInt(value, 10, 32)
		if err != nil || attempt <= 0 {
			http.Error(w, "invalid attempt", 400)
			return
		}
	}
	jobs, err := gh.ListWorkflowJobs(r.Context(), client, owner, name, runID, attempt)
	if err != nil {
		slog.Error("list workflow jobs", "runID", runID)
		renderer.Partial(w, "run_jobs", map[string]any{"Error": "Failed to load jobs"})
		return
	}

	inProgress := false
	for _, j := range jobs {
		if j.Status == "in_progress" || j.Status == "queued" {
			inProgress = true
			break
		}
	}

	renderer.Partial(w, "run_jobs", map[string]any{
		"Jobs":       jobs,
		"Owner":      owner,
		"Name":       name,
		"RunID":      runID,
		"Attempt":    attempt,
		"InProgress": inProgress,
	})
}

func (h *WorkflowsHandler) GetJobLog(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	owner := r.PathValue("owner")
	name := r.PathValue("name")
	jobIDStr := r.PathValue("jobID")
	client := gh.NewClient(r.Context(), user.OAuthToken)

	jobID, err := strconv.ParseInt(jobIDStr, 10, 64)
	if err != nil || jobID <= 0 {
		http.Error(w, "invalid job ID", http.StatusBadRequest)
		return
	}

	lines := 2000
	download := r.URL.Query().Get("download") == "1"
	if download {
		lines = 0
	}
	log, truncated, err := gh.GetWorkflowJobLog(r.Context(), client, owner, name, jobID, lines)
	if err != nil {
		message := "Could not load logs. Try again or open the run on GitHub."
		if errors.Is(err, gh.ErrLogUnavailable) {
			message = "Logs may still be processing or may have expired. Check the run on GitHub."
		}
		if errors.Is(err, gh.ErrLogTooLarge) {
			message = "This log exceeds 10 MiB. Open the run on GitHub to download it."
		}
		if download {
			http.Error(w, message, 502)
			return
		}
		renderer.Partial(w, "job_log", map[string]any{"Error": message})
		return
	}
	if download {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="job-`+strconv.FormatInt(jobID, 10)+`.log"`)
		w.Write([]byte(log))
		return
	}
	renderer.Partial(w, "job_log", map[string]any{"Log": log, "Truncated": truncated, "JobID": jobID, "Owner": owner, "Name": name})
}

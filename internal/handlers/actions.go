package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/control"
	"github.com/google/go-github/v60/github"
)

type Actions struct{ Service control.Service }

func (h Actions) Page(w http.ResponseWriter, r *http.Request) {
	ctx, stop := context.WithTimeout(r.Context(), 22*time.Second)
	defer stop()
	user, repo := auth.UserFromContext(ctx), auth.Repository(ctx)
	client := h.Service.Client(ctx, user.OAuthToken)
	data := map[string]any{"User": user, "Repo": repo, "ActivePage": "repos", "Admin": user.Role == "admin" && repo.Admin}
	if !r.URL.Query().Has("workflow") {
		var list []*github.Workflow
		for opts := (&github.ListOptions{Page: 1, PerPage: 100}); ; {
			page, res, err := client.Actions.ListWorkflows(ctx, repo.Owner, repo.Name, opts)
			if err != nil || res.NextPage != 0 && res.NextPage <= opts.Page {
				http.Error(w, "GitHub workflows unavailable", 503)
				return
			}
			list = append(list, page.Workflows...)
			if res.NextPage == 0 {
				break
			}
			opts.Page = res.NextPage
		}
		data["Workflows"] = list
		renderer.Page(w, "actions", data)
		return
	}
	id, err := strconv.ParseInt(r.URL.Query().Get("workflow"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid workflow", 422)
		return
	}
	d, p, err := h.Service.Review(ctx, client, repo, id)
	if p.Kind == "cloudflare" || d.Cloudflare {
		if !user.CloudflareEnabled() {
			http.Redirect(w, r, "/integrations?setup=cloudflare", 303)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/deployments?repo=%d", repo.ID), 303)
		return
	}
	data["Policy"], data["WorkflowID"] = p, id
	data["Endpoint"] = fmt.Sprintf("/api/v1/repos/%s/actions/%d", repo.FullName, id)
	if err != nil {
		data["Unavailable"] = true
	} else {
		data["Definition"] = d
		data["Approved"] = p.Matches(d)
		data["Allowed"] = p.Matches(d) && control.CanRun(user.Role, p.Kind, repo)
		runs, _, err := client.Actions.ListWorkflowRunsByID(ctx, repo.Owner, repo.Name, id, &github.ListWorkflowRunsOptions{ListOptions: github.ListOptions{PerPage: 20}})
		if err == nil {
			data["Runs"] = runs.WorkflowRuns
			if data["Allowed"] == true && p.Kind != "migration" {
				var ids []int64
				for _, run := range runs.WorkflowRuns {
					if run.GetEvent() == "workflow_dispatch" && d.CanTarget(run, repo.ID, "rerun") {
						ids = append(ids, run.GetID())
					}
				}
				known, e := h.Service.ManualRuns(ctx, repo.ID, p.ID, ids)
				if e != nil {
					http.Error(w, "run authorization unavailable", 503)
					return
				}
				data["ManualRuns"] = known
			}
		} else {
			data["RunError"] = true
		}
	}
	history, err := h.Service.History(ctx, repo.ID, id)
	if err != nil {
		http.Error(w, "request history unavailable", 503)
		return
	}
	data["History"] = history
	used := map[string]bool{}
	for _, q := range history {
		if q.Command.PlanID != "" {
			used[q.Command.PlanID] = true
		}
		switch q.State {
		case "queued", "sending", "accepted", "running":
			data["Pending"] = true
		}
		if q.Command.Action == "plan" && q.State == "succeeded" && q.Actor == user.ID && q.Command.Head == d.Head &&
			q.Command.PolicyID == p.ID && !used[q.ID] && time.Since(q.Created) < 30*time.Minute && data["Plan"] == nil {
			data["Plan"] = q
		}
	}
	renderer.Page(w, "actions", data)
}

func parseCommand(v url.Values) (control.Command, error) {
	c := control.Command{Action: v.Get("action"), PolicyID: v.Get("policy"), Head: v.Get("head"), Reason: strings.TrimSpace(v.Get("reason")),
		Expected: v.Get("expected"), Target: v.Get("target"), PlanID: v.Get("plan"), Confirm: v.Get("confirm"), Inputs: map[string]string{}}
	for k, values := range v {
		if len(values) != 1 {
			return c, control.ErrInvalid
		}
		switch k {
		case "action", "policy", "head", "reason", "expected", "target", "plan", "confirm":
		case "run":
			id, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil || id <= 0 {
				return c, control.ErrInvalid
			}
			c.RunID = id
		case "attempt":
			a, err := strconv.ParseInt(values[0], 10, 32)
			if err != nil || a <= 0 {
				return c, control.ErrInvalid
			}
			c.Attempt = int(a)
		default:
			if !strings.HasPrefix(k, "input.") {
				return c, control.ErrInvalid
			}
			c.Inputs[strings.TrimPrefix(k, "input.")] = values[0]
		}
	}
	return c, nil
}

func (h Actions) writeError(w http.ResponseWriter, r *http.Request, wf int64, action string, err error) {
	ctx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer stop()
	if auditErr := h.Service.AuditDenial(ctx, auth.UserFromContext(ctx).ID, auth.Repository(ctx).ID, wf, action); auditErr != nil {
		err = auditErr
	}
	status, code, msg := 503, "unavailable", "GitHub or database unavailable. Check request history before retrying."
	switch {
	case errors.Is(err, control.ErrDenied):
		status, code, msg = 403, "denied", err.Error()
	case errors.Is(err, control.ErrStale):
		status, code, msg = 409, "stale", err.Error()
	case errors.Is(err, control.ErrConflict), errors.Is(err, control.ErrSecretBusy):
		status, code, msg = 409, "conflict", err.Error()
	case errors.Is(err, control.ErrVariables), errors.Is(err, control.ErrEnvironment), errors.Is(err, control.ErrFileConflict),
		errors.Is(err, control.ErrBranch), errors.Is(err, control.ErrPublish), errors.Is(err, control.ErrIndexing), errors.Is(err, control.ErrQueue),
		errors.Is(err, control.ErrDockerfile), errors.Is(err, control.ErrAccount), errors.Is(err, control.ErrKit), errors.Is(err, control.ErrSecret), errors.Is(err, control.ErrProject):
		status, code, msg = 422, "connection", err.Error()
	case errors.Is(err, control.ErrInvalid):
		status, code, msg = 422, "invalid", err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code, "message": msg})
}

func (h Actions) Mutate(w http.ResponseWriter, r *http.Request) {
	ctx, stop := context.WithTimeout(r.Context(), 22*time.Second)
	defer stop()
	u, repo := auth.UserFromContext(ctx), auth.Repository(ctx)
	id, err := strconv.ParseInt(r.PathValue("workflow"), 10, 64)
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	isPolicy := strings.HasSuffix(r.URL.Path, "/policy")
	action := "actions.submit"
	if isPolicy {
		action = "workflow.policy"
	}
	if err != nil || id <= 0 || r.ParseForm() != nil || len(r.URL.Query()) != 0 {
		h.writeError(w, r, id, action, control.ErrInvalid)
		return
	}
	v := r.PostForm
	if isPolicy {
		err = h.Service.ChangePolicy(ctx, u, repo, id, v.Get("kind"), v.Get("head"), v.Get("blob"), v.Get("policy"))
		if err != nil {
			h.writeError(w, r, id, action, err)
			return
		}
		w.WriteHeader(204)
		return
	}
	cmd, err := parseCommand(v)
	if err != nil {
		h.writeError(w, r, id, action, err)
		return
	}
	q, err := h.Service.Submit(ctx, u, repo, id, cmd, r.Header.Get("Idempotency-Key"))
	if err != nil {
		h.writeError(w, r, id, action, err)
		return
	}
	location := fmt.Sprintf("/api/v1/repos/%s/requests/%s", repo.FullName, q.ID)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]string{"request_id": q.ID, "status_url": location, "state": q.State})
}

func (h Actions) Status(w http.ResponseWriter, r *http.Request) {
	q, err := h.Service.Status(r.Context(), auth.Repository(r.Context()).ID, r.PathValue("request"))
	if err != nil {
		if errors.Is(err, control.ErrInvalid) || errors.Is(err, control.ErrStale) {
			http.NotFound(w, r)
		} else {
			http.Error(w, "status unavailable", 503)
		}
		return
	}
	if q.Command.CloudAction() {
		user := auth.UserFromContext(r.Context())
		if !user.CloudflareEnabled() {
			http.NotFound(w, r)
			return
		}
		_, policy, project, err := h.Service.Project(r.Context(), q.RepoID)
		if err != nil || policy.ID != q.Command.PolicyID || project.Account != user.CloudflareAccount {
			http.NotFound(w, r)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"request_id": q.ID, "state": q.State, "action": q.Command.Action, "detail": q.Detail, "run_id": q.RunID, "attempt": q.Attempt})
}

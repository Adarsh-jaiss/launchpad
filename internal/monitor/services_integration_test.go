package monitor

import (
	"errors"
	"testing"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/control"
	gh "github.com/adarsh-jaiss/launchpad/internal/github"
)

func TestServiceRegistryAndGitHubHistory(t *testing.T) {
	ctx := t.Context()
	db := isolatedDB(t)
	store := Store{DB: db.Pool, OAuth: true, Org: "acme", OrgID: -7}
	if err := store.Bind(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := db.Pool.Exec(ctx, `INSERT INTO users(id,login,oauth_token) VALUES (7,'admin','fixture');
        INSERT INTO repositories(id,organization_id,name,default_branch,visibility,archived)
          VALUES(10,-7,'web','main','private',false),(11,-7,'other','main','private',false);
        INSERT INTO tracked_repos(user_id,repo_owner,repo_name,repo_full_name,github_repo_id)
          VALUES(7,'acme','web','acme/web',10);
        INSERT INTO workflows VALUES(10,42,'CI','ci.yml','active'),(10,43,'API','api.yml','active'),(11,44,'Other','other.yml','active');
        INSERT INTO workflow_runs VALUES (10,200,1,42,'CI',1,'Web','main','abc','user','user','push','completed','success',now(),now()),
        (10,201,1,43,'API',1,'API','main','abc','user','user','push','completed','failure',now(),now());`)
	if err != nil {
		t.Fatal(err)
	}
	u := &auth.ContextUser{ID: 7, Role: "admin", Connected: map[int64]bool{10: true}}
	repo := gh.Repo{ID: 10, Admin: true}
	web := exampleService()
	web.Slug, web.Name = "web", "Web"
	api := exampleService()
	api.WorkflowID = 43
	register := func(spec ServiceSpec, envs ...string) (int64, error) {
		return store.SaveService(ctx, u, repo, "register", 0, 0, spec, envs)
	}
	id, err := register(web, "web-staging", "web-production")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = register(api, "WEB-STAGING"); !errors.Is(err, ErrServiceConflict) {
		t.Fatalf("environment conflict %v", err)
	}
	invalid := api
	invalid.WorkflowID = 44
	if _, err = register(invalid); !errors.Is(err, ErrWorkflowUnavailable) {
		t.Fatal("cross-repo workflow linked", err)
	}
	apiID, err := register(api, "api-staging")
	if err != nil {
		t.Fatal(err)
	}
	if other, err := store.Services(ctx, []int64{11}, id); err != nil || len(other) != 0 {
		t.Fatal("service leaked", err)
	}
	summary, err := store.Overview(ctx, []int64{10}, 14)
	if err != nil || summary.Total != 2 || summary.Passed != 1 || len(summary.Recent) != 2 || len(summary.Services) != 2 {
		t.Fatalf("batched overview %+v %v", summary, err)
	}
	feed, err := store.PipelinePage(ctx, []int64{10}, Filter{}, 7, true)
	if err != nil || len(feed.Runs) != 2 || !feed.Stale || feed.Revision.IsZero() || len(feed.Services) != 2 {
		t.Fatalf("batched feed %+v %v", feed, err)
	}
	for serviceID, want := range map[int64]int64{id: 200, apiID: 201} {
		page, err := store.Runs(ctx, []int64{10}, Filter{ServiceID: serviceID})
		if err != nil || len(page.Runs) != 1 || page.Runs[0].ID != want {
			t.Fatalf("service isolation %+v %v", page, err)
		}
	}
	for range 2 {
		if _, err = db.Pool.Exec(ctx, `UPDATE service_environments SET next_sync_at=now()-interval '1 hour' WHERE name='web-staging'`); err != nil {
			t.Fatal(err)
		}
		if err := store.syncEnvironment(ctx, deploymentClient(t, "web-staging", "success", 200), 10, "web"); err != nil {
			t.Fatal("sync deployment snapshot", err)
		}
	}
	web.Team = "Design"
	if _, err = store.SaveService(ctx, u, repo, "update", id, 1, web, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = store.SaveService(ctx, u, repo, "archive", id, 1, ServiceSpec{}, nil); !errors.Is(err, ErrServiceConflict) {
		t.Fatal("stale edit allowed", err)
	}
	if _, err = store.SaveService(ctx, u, repo, "archive", id, 2, ServiceSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	all, err := store.Services(ctx, []int64{10}, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("registry %v %v", all, err)
	}
	for _, v := range all {
		if v.ID == id {
			if !v.Archived || v.Team != "Design" || len(v.Environments) != 2 || len(v.Environments[0].History) != 0 || len(v.Environments[1].History) != 1 || v.Environments[1].History[0].ID != 20 {
				t.Fatalf("invalid history %+v", v)
			}
		} else if len(v.Environments[0].History) != 0 {
			t.Fatal("history shared")
		}
	}
	if _, err = store.SaveService(ctx, u, repo, "reactivate", id, 3, ServiceSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	var events int
	if err = db.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action LIKE 'service.%' AND actor_id=7`).Scan(&events); err != nil || events != 5 {
		t.Fatal("audit", events, err)
	}
}

func TestCloudflareRestoreRecordsSourceRevision(t *testing.T) {
	ctx := t.Context()
	db := isolatedDB(t)
	_, err := db.Pool.Exec(ctx, `INSERT INTO users(id,login,oauth_token) VALUES(7,'dev','encrypted');
        INSERT INTO workflow_policies(id,repo_id,workflow_id,full_name,branch,path,blob,kind,approved_by,project,cloud_ready)
        VALUES ('00000000-0000-0000-0000-000000000001',10,42,'acme/web','main','wf.yml','blob','cloudflare',7,'{}',true);
        INSERT INTO action_requests(id,actor_id,connection_id,repo_id,workflow_id,policy_id,client_key,action,head_sha,command,state)
        VALUES ('00000000-0000-0000-0000-000000000002',7,1,10,42,'00000000-0000-0000-0000-000000000001','deploy','deploy','original','{}','succeeded'),
               ('00000000-0000-0000-0000-000000000003',7,1,10,42,'00000000-0000-0000-0000-000000000001','restore','restore','updated','{}','succeeded');
        INSERT INTO cloudflare_releases(request_id,policy_id,release_id,worker_version,observed_at)
        SELECT id,policy_id,'00000000-0000-0000-0000-000000000002','00000000-0000-0000-0000-000000000004',
        CASE WHEN action='deploy' THEN now()-interval '1 day' ELSE now() END FROM action_requests;`)
	if err != nil {
		t.Fatal(err)
	}
	const policy = "00000000-0000-0000-0000-000000000001"
	service := control.Service{DB: db.Pool}
	current, err := service.LatestRelease(ctx, policy)
	if err != nil || current.SHA != "original" {
		t.Fatal(current, err)
	}
	history, err := service.CloudHistory(ctx, 10, policy)
	if err != nil || len(history) != 2 {
		t.Fatal(history, err)
	}
	for _, item := range history {
		if item.Release.SHA != current.SHA || item.Release.Version != current.Version || item.Login != "dev" {
			t.Fatalf("wrong release metadata %+v", item)
		}
	}
	if other, err := service.CloudHistory(ctx, 11, policy); err != nil || len(other) != 0 {
		t.Fatal("out of scope history", err)
	}
}

package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/adarsh-jaiss/launchpad/internal/auth"
	"github.com/adarsh-jaiss/launchpad/internal/monitor"
)

func TestRegistryInput(t *testing.T) {
	v, envs, err := serviceInput(url.Values{"name": {" API "}, "team": {"Platform"}, "slug": {"api"}, "directory": {"."}, "workflow": {"55"}, "environments": {"test, production"}})
	if err != nil || len(envs) != 2 || envs[1] != "production" || v.Name != "API" || v.WorkflowID != 55 || v.Validate(envs) != nil {
		t.Fatal(v, envs, err)
	}
	for _, invalid := range []url.Values{{"service": {"1", "2"}}, {"revision": {"0"}}, {"token": {"abc"}}, {"workflow": {"-1"}}} {
		if _, _, err := serviceInput(invalid); err == nil {
			t.Fatal(invalid)
		}
	}
}
func TestServiceFilterRequiresScope(t *testing.T) {
	p := Pipelines{Store: monitor.Store{OAuth: true}}
	w := httptest.NewRecorder()
	auth.DevPreviewAuth(http.HandlerFunc(p.List)).ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/pipelines?service_id=1", nil))
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}
func TestOverviewExcludesArchivedServices(t *testing.T) {
	handler := auth.DevPreviewAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list, err := (Pipelines{}).services(r, 0)
		if err != nil {
			t.Fatal(err)
		}
		count, events := recentReports(list)
		if count != 4 || len(events) != 4 || events[0].Service != "Gateway" {
			t.Fatalf("%d services with %+v", count, events)
		}
		for _, event := range events {
			if strings.Contains(event.Service, "Legacy") {
				t.Error("archived service in summary")
			}
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/dashboard", nil))
}

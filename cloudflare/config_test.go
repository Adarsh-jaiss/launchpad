package cloudflare

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestProjectAndKit(t *testing.T) {
	form := url.Values{"project": {"web"}, "account": {strings.Repeat("a", 32)}, "directory": {".", "apps/api"}, "prefix": {"/", "/api"}, "port": {"8080", "3000"}, "health": {"/readyz", "/health"}, "storage": {"on"}}
	p, err := Parse(form, 8)
	if err != nil || p.Name != "lp-8-web" || len(p.Services) != 2 {
		t.Fatal(p, err)
	}
	for k, bad := range map[string]string{"directory": "../outside", "port": "65536", "health": "https://example.org", "prefix": "/assets"} {
		before := form[k][1]
		form[k][1] = bad
		if _, err := Parse(form, 8); err == nil {
			t.Fatalf("invalid %s allowed", k)
		}
		form[k][1] = before
	}
	var b bytes.Buffer
	if err = WriteKit(&b); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil || len(z.File) != 4 {
		t.Fatal("bad kit", err)
	}
	for _, file := range z.File {
		if file.Name != Workflow && Scripts()[file.Name] == "" {
			t.Fatal(file.Name)
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCloudflareAccountAndHealth(t *testing.T) {
	id := strings.Repeat("a", 32)
	body := `{"success":true,"result":{"subdomain":"example"}}`
	c := Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "api.cloudflare.com":
			if req.URL.Path != "/client/v4/accounts/"+id+"/workers/subdomain" || req.Header.Get("Authorization") != "Bearer fixture" {
				t.Fatal("bad account request")
			}
		case "lp-8-web.example.workers.dev":
			if req.Header.Get("Authorization") != "" || req.URL.Path != "/.well-known/launchpad" {
				t.Fatal("leaked token or wrong health route")
			}
		default:
			t.Fatal(req.URL.Host)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: req}, nil
	})}
	sub, err := c.Subdomain(t.Context(), id, "fixture")
	if err != nil || sub != "example" {
		t.Fatal(err)
	}
	p := Project{Name: "lp-8-web", Subdomain: sub, Services: []Service{{}, {}}}
	body = `{"release":"a","version":"v","checks":[true,true]}`
	if _, err = c.Observe(t.Context(), p, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Observe(t.Context(), p, "b"); err == nil {
		t.Fatal("wrong release")
	}
	body = `{"release":"a","version":"v","checks":[true,false]}`
	if _, err = c.Observe(t.Context(), p, "a"); err == nil {
		t.Fatal("unhealthy service")
	}
}

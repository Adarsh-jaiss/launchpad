package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/go-github/v60/github"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestInstallationReader(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	issued := 0
	suspended := false
	i := Installation{Key: key, Org: "acme", OrgID: 1, ID: 5, ClientID: "client"}
	i.Client = func(_ context.Context, credential string) *github.Client {
		return github.NewClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			_, err := jwt.Parse(credential, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithIssuer("client"), jwt.WithValidMethods([]string{"RS256"}))
			if err != nil {
				t.Fatal(err)
			}
			var body string
			switch r.URL.Path {
			case "/app/installations/5":
				body = `{"id":5,"target_type":"Organization","account":{"login":"acme","id":1}}`
				if suspended {
					body = strings.TrimSuffix(body, "}") + `,"suspended_at":"2026-01-01T00:00:00Z"}`
				}
			case "/app/installations/5/access_tokens":
				issued++
				body = fmt.Sprintf(`{"token":"reader","expires_at":"%s"}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
			default:
				t.Fatal("unexpected endpoint")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r, Header: http.Header{}}, nil
		})})
	}
	for range 2 {
		if _, err := i.Reader(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if issued != 1 {
		t.Fatal("token cache missed")
	}
	i.token.ExpiresAt = &github.Timestamp{Time: time.Now().Add(-time.Minute)}
	if _, err := i.Reader(t.Context()); err != nil || issued != 2 {
		t.Fatal("expired token not refreshed", err)
	}
	suspended = true
	i.Invalidate()
	if _, err := i.Reader(t.Context()); err == nil || issued != 2 {
		t.Fatal("suspended installation issued token")
	}
}

func TestReadLog(t *testing.T) {
	text, cut, err := readLog(strings.NewReader("before\n\x1b[31merror\x1b[0m\nlast\x07\n"), 2)
	if err != nil || !cut || text != "error\nlast" {
		t.Fatalf("unexpected preview %q, %v %v", text, cut, err)
	}
	if _, _, err := readLog(strings.NewReader(strings.Repeat("x", 10<<20+1)), 0); err != ErrLogTooLarge {
		t.Error("unbounded log")
	}
}

func TestLogDownloadHasNoGitHubCredentials(t *testing.T) {
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	var downloaded bool
	destination := "https://storage.blob.core.windows.net/object?sig=private"
	http.DefaultTransport = transportFunc(func(req *http.Request) (*http.Response, error) {
		resp := &http.Response{Header: make(http.Header), Request: req, Body: http.NoBody}
		switch req.URL.Host {
		case "api.github.com":
			if req.Header.Get("Authorization") != "Bearer github-token" {
				t.Fatal("missing API authorization")
			}
			resp.StatusCode = http.StatusFound
			resp.Header.Set("Location", destination)
		case "storage.blob.core.windows.net":
			downloaded = true
			if req.Header.Get("Authorization") != "" {
				t.Fatal("credentials left the API host")
			}
			resp.StatusCode = http.StatusOK
			resp.Body = io.NopCloser(strings.NewReader("safe"))
		default:
			t.Fatalf("unexpected download host %q", req.URL.Host)
		}
		return resp, nil
	})
	client := NewClient(t.Context(), "github-token")
	if text, _, err := GetWorkflowJobLog(t.Context(), client, "org", "repo", 3, 1); err != nil || text != "safe" || !downloaded {
		t.Fatal("expected safe download", err)
	}
	destination = "https://unrecognized.example/object?sig=private"
	if _, _, err := GetWorkflowJobLog(t.Context(), client, "org", "repo", 3, 1); err == nil || strings.Contains(err.Error(), "private") {
		t.Error("invalid host or leaked download URL")
	}
}

package cloudflare

import (
	"archive/zip"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

const Workflow = ".github/workflows/launchpad-cloudflare.yml"
const Environment = "launchpad-cloudflare"

//go:embed workflow.yml deploy.mjs worker.mjs proxy.mjs
var files embed.FS
var scripts = []string{"deploy.mjs", "worker.mjs", "proxy.mjs"}

func WorkflowSource() string {
	body, _ := files.ReadFile("workflow.yml")
	return string(body)
}

func Scripts() map[string]string {
	out := make(map[string]string)
	for _, name := range scripts {
		content, _ := files.ReadFile(name)
		out["cloudflare/"+name] = string(content)
	}
	return out
}

// WriteKit writes only fixed source files. No user or account data is included.
func WriteKit(w io.Writer) error {
	z := zip.NewWriter(w)
	all := Scripts()
	all[Workflow] = WorkflowSource()
	for name, body := range all {
		f, err := z.Create(name)
		if err != nil {
			return err
		}
		if _, err = io.WriteString(f, body); err != nil {
			return err
		}
	}
	return z.Close()
}

// Client deliberately limits credentialed requests to the Cloudflare API.
type Client struct{ Transport http.RoundTripper }

func (c Client) get(ctx context.Context, url, token string, result any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{Transport: c.Transport, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("Cloudflare unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(result) != nil {
		return errors.New("Cloudflare verification failed")
	}
	return nil
}

func (c Client) Subdomain(ctx context.Context, id, token string) (string, error) {
	var data struct {
		Success bool
		Result  struct{ Subdomain string }
	}
	if !account.MatchString(id) || token == "" || c.get(ctx, "https://api.cloudflare.com/client/v4/accounts/"+id+"/workers/subdomain", token, &data) != nil || !data.Success || !host.MatchString(data.Result.Subdomain) {
		return "", errors.New("verify account ID, API token and workers.dev subdomain")
	}
	return data.Result.Subdomain, nil
}

type Observation struct {
	Release string `json:"release"`
	Version string `json:"version"`
	Checks  []bool `json:"checks"`
}
type Restore struct {
	Expected        string `json:"expected"`
	ExpectedVersion string `json:"expected_version"`
	Target          string `json:"target"`
	Version         string `json:"version"`
}

func (c Client) Observe(ctx context.Context, p Project, release string) (Observation, error) {
	var o Observation
	invalid := errors.New("unverified staging version")
	if !host.MatchString(p.Name) || !host.MatchString(p.Subdomain) || len(p.Services) < 1 {
		return o, invalid
	}
	err := c.get(ctx, "https://"+p.Name+"."+p.Subdomain+".workers.dev/.well-known/launchpad", "", &o)
	if err != nil || o.Release != release || o.Version == "" || len(o.Checks) != len(p.Services) {
		return o, invalid
	}
	for _, healthy := range o.Checks {
		if !healthy {
			return o, invalid
		}
	}
	return o, nil
}

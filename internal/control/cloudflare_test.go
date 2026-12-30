package control

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	cf "github.com/adarsh-jaiss/launchpad/cloudflare"
	"github.com/google/go-github/v60/github"
	"golang.org/x/crypto/nacl/box"
)

func TestCloudflarePolicy(t *testing.T) {
	d, p, repo := fixture()
	d.Cloudflare = true
	d.Path = cf.Workflow
	p.Path = d.Path
	p.Kind = "cloudflare"
	if d.Allows("ci") || !d.Allows("cloudflare") || CanRun("developer", "cloudflare", repo) || !CanRun("admin", "cloudflare", repo) {
		t.Fatal("classification")
	}
	cmd := Command{Action: "deploy", PolicyID: p.ID, Reason: "build staging", Head: d.Head}
	if err := cmd.Validate(d, p); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"dispatch", "rerun", "plan", "apply", "failed", "restore", "cancel"} {
		cmd.Action = a
		if cmd.Validate(d, p) == nil {
			t.Fatal(a)
		}
	}
	cmd.Action = "restore"
	cmd.Expected = policyID
	cmd.Target = planID
	cmd.Confirm = "RESTORE lp-8-web"
	if cmd.Validate(d, p) != nil {
		t.Fatal("valid restore rejected")
	}
	cmd.Target = policyID
	if cmd.Validate(d, p) == nil {
		t.Fatal("no-op rollback allowed")
	}
}

func TestStoreEncryptedCloudflareSecret(t *testing.T) {
	public, private, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := "test-token-for-this-repository-only"
	calls := 0
	c := github.NewClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.github.com" || !strings.Contains(r.URL.Path, "/environments/launchpad-cloudflare/secrets/") {
			t.Fatal(r.URL)
		}
		if r.Method == "GET" {
			return response(r, 200, `{"key_id":"id","key":"`+base64.StdEncoding.EncodeToString(public[:])+`"}`)
		}
		if r.Method != "PUT" || !strings.HasSuffix(r.URL.Path, "/LAUNCHPAD_CF_TOKEN") {
			t.Fatal(r.Method, r.URL)
		}
		var packet github.EncryptedSecret
		if err := json.NewDecoder(r.Body).Decode(&packet); err != nil {
			t.Fatal(err)
		}
		cipher, err := base64.StdEncoding.DecodeString(packet.EncryptedValue)
		if err != nil || packet.KeyID != "id" {
			t.Fatal("invalid package")
		}
		decoded, ok := box.OpenAnonymous(nil, cipher, public, private)
		if !ok || string(decoded) != token {
			t.Fatal("GitHub secret format mismatch")
		}
		return response(r, 204, "")
	})})
	if err = saveSecret(t.Context(), c, 10, token); err != nil || calls != 2 {
		t.Fatal(calls, err)
	}
}

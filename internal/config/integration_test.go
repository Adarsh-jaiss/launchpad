package config

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationConfig(t *testing.T) {
	t.Setenv("GITHUB_AUTH_MODE", "app")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "app.pem")
	if err = os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0600); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"GITHUB_PRIVATE_KEY_FILE": file, "GITHUB_WEBHOOK_SECRET": strings.Repeat("w", 32),
		"GITHUB_ORG": "acme", "GITHUB_ORG_ID": "1", "GITHUB_INSTALLATION_ID": "4",
		"PRODUCTION": "true", "ENCRYPTION_KEY": "present", "SESSION_SECRET": "present", "BACKFILL_DAYS": "",
	} {
		t.Setenv(name, value)
	}
	c := Config{BaseURL: "https://deploy.example"}
	i, err := c.LoadIntegration()
	if err != nil || i.PrivateKey == nil || i.BackfillDays != 30 {
		t.Fatal("valid config rejected", err)
	}
	for name, bad := range map[string]string{"GITHUB_ORG": "a/b", "GITHUB_ORG_ID": "-1", "GITHUB_INSTALLATION_ID": "0", "GITHUB_WEBHOOK_SECRET": "short", "GITHUB_PRIVATE_KEY_FILE": "", "BACKFILL_DAYS": "181", "ENCRYPTION_KEY": ""} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, bad)
			if _, err := c.LoadIntegration(); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
	for _, origin := range []string{"http://localhost:8080", "https://deploy.example/subpath", "https://user@host", "file:///tmp"} {
		c.BaseURL = origin
		if _, err := c.LoadIntegration(); err == nil {
			t.Errorf("accepted %s", origin)
		}
	}
}

func TestOAuthWorkspaceConfig(t *testing.T) {
	t.Setenv("PRODUCTION", "false")
	t.Setenv("GITHUB_AUTH_MODE", "oauth")
	t.Setenv("GITHUB_OWNER_ID", "123")
	t.Setenv("GITHUB_PRIVATE_KEY_FILE", "")
	t.Setenv("GITHUB_WEBHOOK_SECRET", "")
	t.Setenv("GITHUB_ORG", "")
	t.Setenv("BACKFILL_DAYS", "")
	c := Config{BaseURL: "http://localhost:8080"}
	i, err := c.LoadIntegration()
	if err != nil || !i.OAuth || i.OrganizationID != -123 || i.InstallationID != 0 || i.PrivateKey != nil {
		t.Fatalf("oauth config %+v %v", i, err)
	}
	for _, v := range []string{"", "-1", "0", "username"} {
		t.Setenv("GITHUB_OWNER_ID", v)
		if _, err := c.LoadIntegration(); err == nil {
			t.Errorf("invalid owner %q accepted", v)
		}
	}
	t.Setenv("GITHUB_AUTH_MODE", "other")
	if _, err := c.LoadIntegration(); err == nil {
		t.Error("accepted unknown authentication mode")
	}
}

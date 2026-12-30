package config

import (
	"crypto/rsa"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

// Integration identifies the single OAuth workspace or GitHub App installation.
type Integration struct {
	OAuth                          bool
	Organization                   string
	OrganizationID, InstallationID int64
	PrivateKey                     *rsa.PrivateKey
	WebhookSecret                  []byte
	BackfillDays                   int
}

// LoadIntegration validates the live server's external configuration before connecting.
func (c *Config) LoadIntegration() (Integration, error) {
	var i Integration
	base, err := url.Parse(c.BaseURL)
	production := strings.EqualFold(os.Getenv("PRODUCTION"), "true")
	if err != nil || base.Hostname() == "" || base.User != nil || base.Path != "" || base.RawQuery != "" || base.Fragment != "" || base.ForceQuery || base.Scheme+"://"+base.Host != c.BaseURL ||
		(base.Scheme != "https" && (production || base.Scheme != "http" || (base.Hostname() != "localhost" && base.Hostname() != "127.0.0.1"))) {
		return i, errors.New("BASE_URL must be an HTTPS origin (HTTP allowed only on local development loopback)")
	}
	if production && (os.Getenv("ENCRYPTION_KEY") == "" || os.Getenv("SESSION_SECRET") == "") {
		return i, errors.New("production requires persistent ENCRYPTION_KEY and SESSION_SECRET")
	}
	i.BackfillDays, err = strconv.Atoi(getenv("BACKFILL_DAYS", "30"))
	if err != nil || i.BackfillDays < 1 || i.BackfillDays > 180 {
		return i, errors.New("BACKFILL_DAYS must be 1 to 180")
	}
	switch getenv("GITHUB_AUTH_MODE", "app") {
	case "oauth":
		owner, err := strconv.ParseInt(os.Getenv("GITHUB_OWNER_ID"), 10, 64)
		if err != nil || owner <= 0 {
			return i, errors.New("OAuth mode requires a positive numeric GITHUB_OWNER_ID")
		}
		// GitHub organization IDs are positive. Use a disjoint workspace key.
		i.OAuth, i.OrganizationID, i.Organization = true, -owner, "GitHub"
		return i, nil
	case "app":
	default:
		return i, errors.New("GITHUB_AUTH_MODE must be oauth or app")
	}
	i.Organization = os.Getenv("GITHUB_ORG")
	if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`).MatchString(i.Organization) {
		return i, errors.New("invalid GITHUB_ORG")
	}
	i.OrganizationID, err = strconv.ParseInt(os.Getenv("GITHUB_ORG_ID"), 10, 64)
	if err != nil || i.OrganizationID <= 0 {
		return i, errors.New("invalid GITHUB_ORG_ID")
	}
	i.InstallationID, err = strconv.ParseInt(os.Getenv("GITHUB_INSTALLATION_ID"), 10, 64)
	if err != nil || i.InstallationID <= 0 {
		return i, errors.New("invalid GITHUB_INSTALLATION_ID")
	}
	i.WebhookSecret = []byte(os.Getenv("GITHUB_WEBHOOK_SECRET"))
	if len(i.WebhookSecret) < 32 {
		return i, errors.New("GITHUB_WEBHOOK_SECRET must be at least 32 bytes")
	}
	key, err := os.ReadFile(os.Getenv("GITHUB_PRIVATE_KEY_FILE"))
	if err != nil {
		return i, errors.New("cannot read GITHUB_PRIVATE_KEY_FILE")
	}
	i.PrivateKey, err = jwt.ParseRSAPrivateKeyFromPEM(key)
	if err != nil {
		return i, errors.New("invalid GITHUB_PRIVATE_KEY_FILE")
	}
	return i, nil
}

package github

import (
	"context"
	"crypto/rsa"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/go-github/v60/github"
)

// NewClient keeps bearer tokens on the API host. Signed downloads use a separate client.
func NewClient(_ context.Context, token string) *github.Client {
	return github.NewClient(&http.Client{
		Timeout:       12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}).WithAuthToken(token)
}

// Installation supplies the background reader with short-lived installation credentials.
type Installation struct {
	ClientID, Org string
	ID, OrgID     int64
	Key           *rsa.PrivateKey
	Client        func(context.Context, string) *github.Client
	mu            sync.Mutex
	token         *github.InstallationToken
}

// Reader serializes refresh and never falls back to stale credentials.
func (i *Installation) Reader(ctx context.Context) (*github.Client, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	now := time.Now()
	if i.token != nil && now.Add(time.Minute).Before(i.token.GetExpiresAt().Time) {
		return i.Client(ctx, i.token.GetToken()), nil
	}
	i.token = nil
	claims := jwt.RegisteredClaims{
		Issuer:    i.ClientID,
		IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
		ExpiresAt: jwt.NewNumericDate(now.Add(8 * time.Minute)),
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(i.Key)
	if err != nil {
		return nil, err
	}
	app := i.Client(ctx, signed)
	install, _, err := app.Apps.GetInstallation(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	if install.GetID() != i.ID || install.GetAccount().GetID() != i.OrgID ||
		!strings.EqualFold(install.GetAccount().GetLogin(), i.Org) ||
		install.GetTargetType() != "Organization" || install.SuspendedAt != nil {
		return nil, errors.New("installation suspended or incorrect organization")
	}
	token, _, err := app.Apps.CreateInstallationToken(ctx, i.ID, &github.InstallationTokenOptions{
		Permissions: &github.InstallationPermissions{Actions: github.String("read"), Metadata: github.String("read")},
	})
	if err != nil {
		return nil, err
	}
	if token.GetToken() == "" || !token.GetExpiresAt().After(time.Now().Add(time.Minute)) {
		return nil, errors.New("invalid installation credential")
	}
	i.token = token
	return i.Client(ctx, token.GetToken()), nil
}

// Invalidate forces a fresh installation check after authorization failure.
func (i *Installation) Invalidate() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.token = nil
}

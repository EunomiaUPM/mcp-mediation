// Package auth provides the credentials presented to the ds-agent: none, a static token or OIDC.
package auth

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	"github.com/eunomia-upm/mcp-dsagent/internal/config"
)

// Source is satisfied by every mode; Expiry is nil when unknown.
type Source interface {
	Token(ctx context.Context) (string, error)
	Invalidate()
	Expiry() *time.Time
}

func New(cfg config.Auth, httpClient *http.Client) (Source, error) {
	switch cfg.Mode {
	case "none", "":
		return none{}, nil
	case "static":
		return static(cfg.Token), nil
	case "oidc":
		return newOIDC(cfg.OIDC, httpClient), nil
	}
	return nil, fmt.Errorf("unknown connector.auth.mode %q", cfg.Mode)
}

type none struct{}

func (none) Token(context.Context) (string, error) { return "", nil }
func (none) Invalidate()                           {}
func (none) Expiry() *time.Time                    { return nil }

type static string

func (s static) Token(context.Context) (string, error) { return string(s), nil }
func (static) Invalidate()                             {}
func (static) Expiry() *time.Time                      { return nil }

// oidc caches a token from Keycloak (client_credentials or password grant) and refreshes before expiry.
type oidc struct {
	cfg    config.OIDC
	client *http.Client

	mu  sync.Mutex
	tok *oauth2.Token
}

func newOIDC(cfg config.OIDC, c *http.Client) *oidc {
	if c == nil {
		c = &http.Client{Timeout: 10 * time.Second}
	}
	return &oidc{cfg: cfg, client: c}
}

func (o *oidc) Token(ctx context.Context) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.tok != nil && o.tok.AccessToken != "" && (o.tok.Expiry.IsZero() || time.Until(o.tok.Expiry) > o.cfg.RefreshSkew) {
		return o.tok.AccessToken, nil
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, o.client)
	var (
		t   *oauth2.Token
		err error
	)
	if o.cfg.Grant == "password" {
		conf := &oauth2.Config{ClientID: o.cfg.ClientID, ClientSecret: o.cfg.ClientSecret, Scopes: o.cfg.Scopes,
			Endpoint: oauth2.Endpoint{TokenURL: o.cfg.TokenURL, AuthStyle: oauth2.AuthStyleInParams}}
		if o.tok != nil && o.tok.RefreshToken != "" {
			t, err = conf.TokenSource(ctx, o.tok).Token()
		}
		if t == nil || err != nil {
			t, err = conf.PasswordCredentialsToken(ctx, o.cfg.Username, o.cfg.Password)
		}
	} else {
		conf := &clientcredentials.Config{ClientID: o.cfg.ClientID, ClientSecret: o.cfg.ClientSecret,
			TokenURL: o.cfg.TokenURL, Scopes: o.cfg.Scopes, AuthStyle: oauth2.AuthStyleInParams}
		t, err = conf.Token(ctx)
	}
	if err != nil {
		return "", fmt.Errorf("oidc token: %w", err)
	}
	o.tok = t
	return t.AccessToken, nil
}

func (o *oidc) Invalidate() {
	o.mu.Lock()
	if o.tok != nil {
		o.tok.AccessToken = ""
	}
	o.mu.Unlock()
}

func (o *oidc) Expiry() *time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.tok == nil || o.tok.Expiry.IsZero() {
		return nil
	}
	e := o.tok.Expiry
	return &e
}

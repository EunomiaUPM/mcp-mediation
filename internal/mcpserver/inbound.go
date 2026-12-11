package mcpserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"

	"github.com/eunomia-upm/mcp-dsagent/internal/config"
)

// inboundAuth protects the HTTP transport: static bearer tokens or JWTs validated against a JWKS.
type inboundAuth struct {
	mode   string
	tokens [][]byte
	jwks   keyfunc.Keyfunc
	opts   []jwt.ParserOption
}

func newInboundAuth(cfg config.ServerAuth, insecure bool) (*inboundAuth, error) {
	a := &inboundAuth{mode: cfg.Mode}
	switch cfg.Mode {
	case "bearer":
		for _, t := range cfg.Tokens {
			if t != "" {
				a.tokens = append(a.tokens, []byte(t))
			}
		}
		if len(a.tokens) == 0 && !insecure {
			return nil, errors.New("no inbound bearer tokens configured")
		}
		if len(a.tokens) == 0 {
			a.mode = "none"
		}
	case "jwt":
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		k, err := keyfunc.NewDefaultCtx(ctx, []string{cfg.JWKSURL})
		if err != nil {
			return nil, fmt.Errorf("jwks: %w", err)
		}
		a.jwks = k
		a.opts = []jwt.ParserOption{jwt.WithExpirationRequired(), jwt.WithLeeway(30 * time.Second)}
		if cfg.Issuer != "" {
			a.opts = append(a.opts, jwt.WithIssuer(cfg.Issuer))
		}
		if cfg.Audience != "" {
			a.opts = append(a.opts, jwt.WithAudience(cfg.Audience))
		}
	case "none":
	default:
		return nil, fmt.Errorf("unknown inbound auth mode %q", cfg.Mode)
	}
	return a, nil
}

func (a *inboundAuth) check(r *http.Request) error {
	if a.mode == "none" {
		return nil
	}
	h := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || tok == "" {
		return errors.New("missing bearer token")
	}
	switch a.mode {
	case "bearer":
		for _, t := range a.tokens {
			if subtle.ConstantTimeCompare(t, []byte(tok)) == 1 {
				return nil
			}
		}
		return errors.New("invalid token")
	case "jwt":
		_, err := jwt.Parse(tok, a.jwks.Keyfunc, a.opts...)
		return err
	}
	return errors.New("auth misconfigured")
}

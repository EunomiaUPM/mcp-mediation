package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eunomia-upm/mcp-dsagent/internal/config"
)

func TestT_RF_22_OIDCCachesAndRefreshes(t *testing.T) {
	var issued atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("client_id") != "cli" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n := issued.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"at-` + string(rune('0'+n)) + `","token_type":"Bearer","expires_in":300}`)) //nolint:errcheck
	}))
	defer srv.Close()
	src, err := New(config.Auth{Mode: "oidc", OIDC: config.OIDC{TokenURL: srv.URL, ClientID: "cli", ClientSecret: "s",
		Grant: "client_credentials", RefreshSkew: 30 * time.Second}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, _ := src.Token(ctx)
	b, _ := src.Token(ctx)
	if a != "at-1" || b != "at-1" || issued.Load() != 1 {
		t.Fatalf("cache: %s %s issued=%d", a, b, issued.Load())
	}
	if e := src.Expiry(); e == nil || time.Until(*e) < 4*time.Minute {
		t.Fatal("expiry not tracked")
	}
	src.Invalidate()
	c, _ := src.Token(ctx)
	if c != "at-2" {
		t.Fatalf("invalidate did not refresh: %s", c)
	}
}

func TestStaticAndNone(t *testing.T) {
	s, _ := New(config.Auth{Mode: "static", Token: "x"}, nil)
	if v, _ := s.Token(context.Background()); v != "x" {
		t.Fatal(v)
	}
	n, _ := New(config.Auth{Mode: "none"}, nil)
	if v, _ := n.Token(context.Background()); v != "" {
		t.Fatal(v)
	}
}

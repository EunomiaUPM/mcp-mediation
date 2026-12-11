// Command fake-dsagent serves internal/fakeagent: a simulated consumer ds-agent with a mock data service.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/eunomia-upm/mcp-dsagent/internal/fakeagent"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:1199", "listen address")
	token := flag.String("token", "", "bearer token required on API routes")
	agreeAfter := flag.Int("agree-after", 2, "negotiation reads before the provider decides")
	flag.Parse()
	a := fakeagent.New(fakeagent.Options{Token: *token, AgreeAfter: *agreeAfter})
	srv := &http.Server{Addr: *addr, Handler: a.Handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("fake ds-agent on http://%s (provider %s)", *addr, fakeagent.ProviderDID)
	log.Fatal(srv.ListenAndServe())
}

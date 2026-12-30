// Temporary: a stand-in for Tailscale's own server, from Tailscale's test tools, so nothing real is signed in to.
package control

import (
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
)

func TestServe(t *testing.T) {
	quiet := func(string, ...any) {}
	c := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, quiet, "127.0.0.1"), MagicDNSDomain: "tail0000.ts.net", DNSConfig: &tailcfg.DNSConfig{Proxied: true}, AllOnline: true, Logf: quiet}
	c.HTTPTestServer = httptest.NewUnstartedServer(c)
	c.HTTPTestServer.Start()
	os.WriteFile("url.txt", []byte(c.BaseURL()), 0o600)
	time.Sleep(4 * time.Minute)
}

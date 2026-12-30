// Temporary: a stand-in for Tailscale's own server, from Tailscale's test tools, so nothing real is signed in to.
package main

import (
	"fmt"
	"net/http/httptest"

	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration/testcontrol"
)

func main() {
	c := &testcontrol.Server{MagicDNSDomain: "tail0000.ts.net", DNSConfig: &tailcfg.DNSConfig{Proxied: true}, AllOnline: true, Logf: func(string, ...any) {}}
	c.HTTPTestServer = httptest.NewUnstartedServer(c)
	c.HTTPTestServer.Start()
	fmt.Println(c.BaseURL())
	select {}
}

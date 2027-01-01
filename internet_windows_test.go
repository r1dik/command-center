package main

import (
	"net/netip"
	"testing"
	"time"
)

func TestPingOnce(t *testing.T) {
	if e := pingOnce(netip.MustParseAddr("127.0.0.1"), 0, time.Second); !e.ok || e.from.String() != "127.0.0.1" || e.ms > 50 {
		t.Errorf("this PC: %+v", e)
	}
	if e := pingOnce(netip.MustParseAddr("192.0.2.1"), 0, 300*time.Millisecond); e.ok { // nobody's address
		t.Errorf("nobody: %+v", e)
	}
	r, ok := defaultRoute()
	t.Log("the router:", r, ok, pingOnce(r, 0, time.Second))
	if !ok || !r.IsValid() {
		t.Error("no way out")
	}
	t.Logf("one step: %+v", pingOnce(netOutside[0], 1, time.Second))
	t.Logf("outside: %+v, %+v", pingOnce(netOutside[0], 0, time.Second), findPath(pingOnce, r))
}

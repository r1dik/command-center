package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestZZOutside(t *testing.T) {
	if os.Getenv("OUTSIDE") == "" {
		t.Skip()
	}
	ip, unsure := lookupOutside(context.Background(), "github.com")
	t.Log("github.com:", ip, unsure)
	if ip == "" || unsure {
		t.Error("lookup")
	}
	if ip, unsure := lookupOutside(context.Background(), "no-such-pc.tail0000.ts.net"); ip != "" || unsure {
		t.Error("a name that doesn't exist:", ip, unsure)
	}
}

func TestZZReal(t *testing.T) {
	mode := os.Getenv("REALTS")
	if mode == "" {
		t.Skip()
	}
	a, _ := testApp(t)
	a.demo = false
	checkFor = 0
	err := a.remoteOn(context.Background())
	t.Log(mode, err)
	if mode == "out" {
		if err == nil || a.remoteView().State != "off" {
			t.Error("on while signed out")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	st, _ := serveStatus(context.Background())
	t.Log(pretty(st), pretty(a.remoteView()))
	if !st.ours(a.remote.saved.Host, 443, a.remote.saved.Target) || !st.AllowFunnel[a.remote.saved.Host+":443"] {
		t.Error("not open")
	}
	if err := a.remoteOff(context.Background()); err != nil {
		t.Error(err)
	}
	st, _ = serveStatus(context.Background())
	if st.uses(443) {
		t.Error("still there", pretty(st))
	}
}

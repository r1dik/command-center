package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// The helper runs on the server. It reports CPU, memory and Docker containers,
// and AMP game servers, restarts one when the dashboard asks, and sets up new game servers.

type AgentReport struct {
	Version     string       `json:"version"`
	CPU         float64      `json:"cpu"`
	RAMPct      float64      `json:"ramPct"`
	Containers  []Container  `json:"containers"`
	DockerError string       `json:"dockerError,omitempty"`
	Servers     []GameServer `json:"servers"`
	AMPError    string       `json:"ampError,omitempty"`
}

func bearerOK(r *http.Request, token string) bool {
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token != "" && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

func privateClient(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || tailnet.Contains(ip)
}

func docker(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	hideWindow(cmd)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	cmd.WaitDelay = time.Second // a program docker started could keep the answer open for good
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("docker command not found")
		}
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	return out, nil
}

func parseDocker(b []byte) []Container {
	out := []Container{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var r struct{ Names, State, Status, Image string }
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.Names != "" {
			out = append(out, Container{r.Names, r.State, r.Status, r.Image})
		}
	}
	return out
}

func listContainers(ctx context.Context) ([]Container, error) {
	b, err := docker(ctx, "ps", "-a", "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	return parseDocker(b), nil
}

func agentHandler(token string, src *source, amp *ampClient) http.Handler {
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("GET /report", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
		defer cancel()
		mu.Lock()
		m := map[string]float64{}
		src.read(m)
		mu.Unlock()
		rep := AgentReport{Version: version, CPU: m["cpu.usage"], RAMPct: m["ram.pct"]}
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := amp.servers(ctx)
			if err != nil {
				rep.AMPError = err.Error()
			}
			rep.Servers = list
		}()
		cs, err := listContainers(ctx)
		if err != nil {
			rep.DockerError = err.Error()
		}
		rep.Containers = cs
		wg.Wait()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(rep)
	})
	mux.HandleFunc("POST /restart/{name}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		name := r.PathValue("name")
		cs, err := listContainers(ctx)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		for _, c := range cs { // only names Docker itself just listed
			if c.Name == name {
				if _, err := docker(ctx, "restart", "--", name); err != nil {
					http.Error(w, err.Error(), 502)
					return
				}
				note("Restarted the container %s", name)
				w.Write([]byte("{}"))
				return
			}
		}
		http.Error(w, "no such container", 404)
	})
	mux.HandleFunc("POST /amp/{id}/restart", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		if err := amp.restart(ctx, r.PathValue("id")); err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		note("Restarted or started a game server")
		w.Write([]byte("{}"))
	})
	mux.HandleFunc("POST /amp/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		if err := amp.stop(ctx, r.PathValue("id")); err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		note("Stopped a game server")
		w.Write([]byte("{}"))
	})
	mux.HandleFunc("POST /update", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 150*time.Second)
		defer cancel()
		u := newUpdater()
		rel, err := u.latest(ctx)
		if err == nil && !newer(rel.version(), version) {
			w.Write([]byte("{}"))
			return
		}
		if err == nil {
			err = u.install(ctx, rel, helperAsset)
		}
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		w.Write([]byte("{}"))
		note("Updated to version %s", rel.version())
		time.AfterFunc(500*time.Millisecond, restartHelper)
	})
	amp.setupRoutes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !privateClient(r.RemoteAddr) {
			http.Error(w, "local network only", 403)
			return
		}
		if !bearerOK(r, token) {
			http.Error(w, "wrong key", 401)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

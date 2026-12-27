package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// GameServer is one AMP instance, as shown on the dashboard.
type GameServer struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Game       string `json:"game,omitempty"`
	State      string `json:"state"` // up, down, busy or failed
	Status     string `json:"status"`
	Players    int    `json:"players"`
	MaxPlayers int    `json:"maxPlayers"`
}

var (
	errAMPLogin = errors.New("AMP rejected the login. In the helper window, type amp to enter it again")
	errAMPNone  = errors.New("In the helper window on the server, type amp to add your AMP login")
)

type ampClient struct {
	mu         sync.Mutex
	url        string
	user, pass string
	session    string
	rejected   bool // stop after one bad login, so AMP doesn't lock the account
	http       *http.Client
}

func newAMP(u string) *ampClient {
	return &ampClient{url: strings.TrimRight(u, "/"), http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *ampClient) setLogin(user, pass string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.user, c.pass, c.session, c.rejected = user, pass, "", false
}

func (c *ampClient) post(ctx context.Context, base, method, session string, args obj) (json.RawMessage, error) {
	body := obj{"SESSIONID": session}
	for k, v := range args {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/API/"+method, bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("the AMP address isn't valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	r, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("AMP isn't answering")
	}
	defer r.Body.Close()
	out, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		return nil, errors.New("AMP isn't answering")
	}
	var fail struct{ Title, Message string }
	if json.Unmarshal(out, &fail) == nil && fail.Title != "" {
		if strings.Contains(fail.Title, "Unauthorized") {
			return nil, errUnauthorized
		}
		return nil, errors.New("AMP: " + fail.Title)
	}
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("AMP answered with error %d", r.StatusCode)
	}
	return out, nil
}

var errUnauthorized = errors.New("this AMP login isn't allowed to do that")

func (c *ampClient) login(ctx context.Context, base string) (string, error) {
	out, err := c.post(ctx, base, "Core/Login", "", obj{"username": c.user, "password": c.pass, "token": "", "rememberMe": false})
	if err != nil {
		return "", err
	}
	var r struct {
		Success   bool   `json:"success"`
		SessionID string `json:"sessionID"`
	}
	if json.Unmarshal(out, &r) != nil || !r.Success || r.SessionID == "" {
		return "", errAMPLogin
	}
	return r.SessionID, nil
}

// call runs an AMP method, logging in first when needed and once more if the session ran out.
func (c *ampClient) call(ctx context.Context, method string, args obj) (json.RawMessage, error) {
	if c.user == "" {
		return nil, errAMPNone
	}
	if c.rejected {
		return nil, errAMPLogin
	}
	for try := 0; ; try++ {
		fresh := c.session == ""
		if fresh {
			s, err := c.login(ctx, c.url)
			if err != nil {
				c.rejected = errors.Is(err, errAMPLogin)
				return nil, err
			}
			c.session = s
		}
		out, err := c.post(ctx, c.url, method, c.session, args)
		if errors.Is(err, errUnauthorized) && !fresh && try == 0 {
			c.session = ""
			continue
		}
		return out, err
	}
}

type ampInstance struct {
	InstanceID, InstanceName, FriendlyName string
	Module, ModuleDisplayName              string
	Running, Suspended                     bool
	AppState                               int
	Metrics                                map[string]struct{ RawValue, MaxValue float64 }
}

func parseInstances(b []byte) ([]ampInstance, error) {
	type target struct{ AvailableInstances []ampInstance }
	var ts []target
	if json.Unmarshal(b, &ts) != nil { // older AMP wraps the list
		var w struct {
			Result []target `json:"result"`
		}
		if err := json.Unmarshal(b, &w); err != nil {
			return nil, errors.New("AMP sent a server list I can't read")
		}
		ts = w.Result
	}
	var out []ampInstance
	for _, t := range ts {
		for _, i := range t.AvailableInstances {
			if i.Module != "ADS" { // AMP's own control panel
				out = append(out, i)
			}
		}
	}
	return out, nil
}

func (i ampInstance) server() GameServer {
	g := GameServer{ID: i.InstanceID, Name: i.FriendlyName, Game: i.ModuleDisplayName}
	if g.Name == "" {
		g.Name = i.InstanceName
	}
	if g.Game == "" {
		g.Game = i.Module
	}
	p := i.Metrics["Active Users"]
	g.Players, g.MaxPlayers = int(p.RawValue), int(p.MaxValue)
	switch {
	case i.Suspended || i.AppState == 200:
		g.State, g.Status = "down", "Suspended"
	case !i.Running:
		g.State, g.Status = "down", "Off"
	default:
		names := map[int][2]string{0: {"down", "Stopped"}, 5: {"busy", "Starting"}, 7: {"busy", "Setting up"}, 10: {"busy", "Starting"}, 20: {"up", "Running"},
			30: {"busy", "Restarting"}, 40: {"busy", "Stopping"}, 45: {"up", "Going to sleep"}, 50: {"up", "Asleep"}, 60: {"busy", "Waiting"}, 70: {"busy", "Installing"},
			75: {"busy", "Updating"}, 80: {"busy", "Needs input in AMP"}, 100: {"failed", "Failed"}, 250: {"down", "Maintenance"}}
		n, ok := names[i.AppState]
		if !ok {
			n = [2]string{"busy", "Unknown state"}
		}
		g.State, g.Status = n[0], n[1]
	}
	if i.AppState == 20 && g.State == "up" && g.MaxPlayers > 0 {
		g.Status = fmt.Sprintf("%d of %d players", g.Players, g.MaxPlayers)
	}
	return g
}

func (c *ampClient) instances(ctx context.Context) ([]ampInstance, error) {
	b, err := c.call(ctx, "ADSModule/GetInstances", nil)
	if err != nil {
		return nil, err
	}
	return parseInstances(b)
}

func (c *ampClient) servers(ctx context.Context) ([]GameServer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	is, err := c.instances(ctx)
	if err != nil {
		return nil, err
	}
	out := []GameServer{}
	for _, i := range is {
		out = append(out, i.server())
	}
	return out, nil
}

func checkAction(b []byte) error {
	var r struct {
		Status *bool
		Reason string
	}
	if json.Unmarshal(b, &r) == nil && r.Status != nil && !*r.Status {
		if r.Reason == "" {
			r.Reason = "AMP refused"
		}
		return errors.New("AMP: " + r.Reason)
	}
	return nil
}

// restart restarts a running game server, or starts one that is stopped.
func (c *ampClient) restart(ctx context.Context, id string) error { return c.power(ctx, id, false) }

// stop shuts a game server down the way its game does it, so the world is saved.
func (c *ampClient) stop(ctx context.Context, id string) error { return c.power(ctx, id, true) }

func (c *ampClient) power(ctx context.Context, id string, stop bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	is, err := c.instances(ctx)
	if err != nil {
		return err
	}
	for _, i := range is {
		if i.InstanceID != id {
			continue
		}
		if stop && i.server().State != "up" {
			return errors.New(i.server().Name + " isn't running")
		}
		if !i.Running {
			b, err := c.call(ctx, "ADSModule/StartInstance", obj{"InstanceName": i.InstanceName})
			if err != nil {
				return err
			}
			return checkAction(b)
		}
		base := c.url + "/API/ADSModule/Servers/" + url.PathEscape(id)
		s, err := c.login(ctx, base)
		if err != nil {
			return errors.New("AMP didn't let this login manage " + i.server().Name)
		}
		method := "Core/Restart"
		if stop {
			method = "Core/Stop"
		} else if i.AppState == 0 || i.AppState == 100 {
			method = "Core/Start"
		}
		b, err := c.post(ctx, base, method, s, nil)
		if err != nil {
			return err
		}
		return checkAction(b)
	}
	return errors.New("no such server")
}

// askForLogin lets the user add or change the AMP login by typing "amp" in the helper window.
func askForLogin(in *bufio.Reader, amp *ampClient, cfg *agentConfig, path string) {
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		if strings.ToLower(strings.TrimSpace(line)) != "amp" {
			continue
		}
		fmt.Print("AMP username: ")
		user, err := in.ReadString('\n')
		if err != nil {
			return
		}
		fmt.Print("AMP password (it won't show as you type): ")
		restore := hideTyping()
		pass, err := in.ReadString('\n')
		restore()
		fmt.Println()
		if err != nil {
			return
		}
		user, pass = strings.TrimSpace(user), strings.TrimRight(pass, "\r\n")
		amp.setLogin(user, pass)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		list, err := amp.servers(ctx)
		cancel()
		if err != nil {
			fmt.Println("That didn't work:", err)
			continue
		}
		secret, err := protect([]byte(pass))
		if err == nil {
			cfg.AMPUser, cfg.AMPPass = user, secret
			err = writeJSON(path, cfg)
		}
		if err != nil {
			fmt.Println("Connected, but the login couldn't be saved:", err)
			continue
		}
		fmt.Printf("Connected to AMP. Found %d server(s).\n", len(list))
	}
}

func helperConfigPath() string { return filepath.Join(dataDir(), "helper.json") }

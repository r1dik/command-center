package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Creating and setting up game servers. There is deliberately no way to delete a server,
// change AMP's own settings or users, accept a game's license, or choose what program runs.

type AppType struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type Setting struct {
	Node        string            `json:"node"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Value       any               `json:"value"`
	Options     map[string]string `json:"options,omitempty"`
}

func (c *ampClient) apps(ctx context.Context) ([]AppType, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.appsLocked(ctx)
}

func (c *ampClient) appsLocked(ctx context.Context) ([]AppType, error) {
	b, err := c.call(ctx, "ADSModule/GetSupportedAppSummaries", nil)
	if err != nil {
		return nil, err
	}
	type app struct {
		ID, FriendlyName, Description string
		IsServiceSpec                 bool
	}
	var list []app
	if json.Unmarshal(b, &list) != nil {
		var w struct {
			Result []app `json:"result"`
		}
		if json.Unmarshal(b, &w) != nil {
			return nil, errors.New("AMP sent a list of server types I can't read")
		}
		list = w.Result
	}
	out := []AppType{}
	for _, a := range list {
		if d := []rune(a.Description); len(d) > 160 {
			a.Description = string(d[:160])
		}
		if !a.IsServiceSpec {
			out = append(out, AppType{a.ID, a.FriendlyName, a.Description})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (c *ampClient) create(ctx context.Context, typeID, name string) error {
	if len(name) < 1 || len(name) > 60 || hasControl(name) {
		return errors.New("the server name must be 1-60 plain characters")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	apps, err := c.appsLocked(ctx)
	if err != nil {
		return err
	}
	known := false
	for _, a := range apps {
		known = known || a.ID == typeID
	}
	if !known {
		return errors.New("AMP has no server type with that id")
	}
	b, err := c.call(ctx, "ADSModule/GetInstances", nil)
	if err != nil {
		return err
	}
	is, err := parseInstances(b)
	if err != nil {
		return err
	}
	for _, i := range is {
		if strings.EqualFold(i.FriendlyName, name) {
			return errors.New("there is already a server with that name")
		}
	}
	type target struct {
		InstanceID          string
		CanCreate, Disabled bool
	}
	var ts []target
	if json.Unmarshal(b, &ts) != nil {
		var w struct {
			Result []target `json:"result"`
		}
		json.Unmarshal(b, &w)
		ts = w.Result
	}
	for _, t := range ts {
		if t.CanCreate && !t.Disabled && t.InstanceID != "" {
			b, err := c.call(ctx, "ADSModule/CreateInstanceFromSpec", obj{"SpecId": typeID, "TargetADSInstance": t.InstanceID, "FriendlyName": name, "PostCreate": 0, "StartOnBoot": false})
			if err != nil {
				return err
			}
			return checkAction(b)
		}
	}
	return errors.New("AMP says no more servers can be created here. Check the license limit and this login's permissions")
}

// inside logs in to one server and runs a method there.
func (c *ampClient) inside(ctx context.Context, id, method string, args obj) (json.RawMessage, error) {
	is, err := c.instances(ctx)
	if err != nil {
		return nil, err
	}
	for _, i := range is {
		if i.InstanceID == id {
			if !i.Running {
				return nil, errors.New("that server's AMP instance is off. Start it first")
			}
			base := c.url + "/API/ADSModule/Servers/" + url.PathEscape(id)
			s, err := c.login(ctx, base)
			if err != nil {
				return nil, errors.New("AMP didn't let this login manage that server")
			}
			return c.post(ctx, base, method, s, args)
		}
	}
	return nil, errors.New("no such server")
}

func settingAllowed(node string) bool {
	low := strings.ToLower(node)
	for _, bad := range []string{"eula", "password", "token", "secret", "apikey", "commandline", "custom", "executable", "args", "opts", "url", "path"} {
		if strings.Contains(low, bad) {
			return false
		}
	}
	return strings.HasPrefix(node, "MinecraftModule.Minecraft.") || node == "MinecraftModule.Java.MaxHeapSizeMB" || strings.HasPrefix(node, "Meta.GenericModule.")
}

func (c *ampClient) settings(ctx context.Context, id, find string) ([]Setting, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := c.inside(ctx, id, "Core/GetSettingsSpec", nil)
	if err != nil {
		return nil, err
	}
	type spec struct {
		Node, Name, Description string
		CurrentValue            any
		ReadOnly                bool
		EnumValues              map[string]string
	}
	var groups map[string][]spec
	if json.Unmarshal(b, &groups) != nil {
		var w struct {
			Result map[string][]spec `json:"result"`
		}
		if json.Unmarshal(b, &w) != nil {
			return nil, errors.New("AMP sent settings I can't read")
		}
		groups = w.Result
	}
	find = strings.ToLower(find)
	out := []Setting{}
	for _, g := range groups {
		for _, s := range g {
			if s.ReadOnly || !settingAllowed(s.Node) || !strings.Contains(strings.ToLower(s.Node+" "+s.Name+" "+s.Description), find) {
				continue
			}
			if len(s.EnumValues) > 200 {
				s.EnumValues = map[string]string{"": fmt.Sprintf("%d options, too many to list", len(s.EnumValues))}
			}
			out = append(out, Setting{s.Node, s.Name, s.Description, s.CurrentValue, s.EnumValues})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Node < out[j].Node })
	if len(out) > 80 {
		out = out[:80]
	}
	return out, nil
}

func (c *ampClient) setSetting(ctx context.Context, id, node, value string) error {
	if !settingAllowed(node) {
		return errors.New("that setting can only be changed in AMP itself")
	}
	if len(value) > 1000 || hasControl(value) {
		return errors.New("that value isn't plain text")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := c.inside(ctx, id, "Core/SetConfig", obj{"node": node, "value": value})
	if err != nil {
		return err
	}
	return checkAction(b)
}

func (c *ampClient) install(ctx context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := c.inside(ctx, id, "Core/UpdateApplication", nil)
	if err != nil {
		return err
	}
	return checkAction(b)
}

// start only ever starts; a server with people on it is left alone.
func (c *ampClient) start(ctx context.Context, id string) error {
	list, err := c.servers(ctx)
	if err != nil {
		return err
	}
	for _, s := range list {
		if s.ID == id && s.State != "down" && s.State != "failed" {
			return errors.New("that server isn't stopped")
		}
	}
	return c.restart(ctx, id)
}

func (c *ampClient) setupRoutes(mux *http.ServeMux) {
	route := func(pattern string, fn func(context.Context, *http.Request, map[string]string) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
			defer cancel()
			in := map[string]string{}
			if r.Method == "POST" {
				json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in)
			}
			res, err := fn(ctx, r, in)
			if err != nil {
				http.Error(w, err.Error(), 502)
				return
			}
			if res == nil {
				res = obj{}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(res)
		})
	}
	log := func(s string) { fmt.Println(time.Now().Format("15:04:05"), s) }
	route("GET /amp/types", func(ctx context.Context, _ *http.Request, _ map[string]string) (any, error) { return c.apps(ctx) })
	route("POST /amp/create", func(ctx context.Context, _ *http.Request, in map[string]string) (any, error) {
		err := c.create(ctx, in["type"], in["name"])
		if err == nil {
			log("created a game server: " + in["name"])
		}
		return nil, err
	})
	route("GET /amp/{id}/settings", func(ctx context.Context, r *http.Request, _ map[string]string) (any, error) {
		return c.settings(ctx, r.PathValue("id"), r.URL.Query().Get("find"))
	})
	route("POST /amp/{id}/settings", func(ctx context.Context, r *http.Request, in map[string]string) (any, error) {
		return nil, c.setSetting(ctx, r.PathValue("id"), in["node"], in["value"])
	})
	route("POST /amp/{id}/install", func(ctx context.Context, r *http.Request, _ map[string]string) (any, error) {
		return nil, c.install(ctx, r.PathValue("id"))
	})
	route("POST /amp/{id}/start", func(ctx context.Context, r *http.Request, _ map[string]string) (any, error) {
		return nil, c.start(ctx, r.PathValue("id"))
	})
}

func (a *App) ampTool(name string, args json.RawMessage) (string, error) {
	var in struct{ ID, Type, Name, Find, Node, Value string }
	if json.Unmarshal(args, &in) != nil {
		return "", errors.New("bad arguments")
	}
	cfg := a.config()
	if cfg.AgentURL == "" {
		return "", errors.New("the server helper isn't set up")
	}
	method, path, body, done := "POST", "/amp/"+url.PathEscape(in.ID), obj(nil), "Done."
	switch name {
	case "list_server_types":
		method, path = "GET", "/amp/types"
	case "create_server":
		path, body = "/amp/create", obj{"type": in.Type, "name": in.Name}
		done = "Created. It appears in get_status within about 15 seconds."
	case "get_server_settings":
		method, path = "GET", path+"/settings?find="+url.QueryEscape(in.Find)
	case "set_server_setting":
		path, body = path+"/settings", obj{"node": in.Node, "value": in.Value}
	case "install_server":
		path, done = path+"/install", "AMP is downloading and installing the server. Progress shows in AMP."
	case "start_server":
		path, done = path+"/start", "Starting."
	}
	if in.ID == "" && name != "list_server_types" && name != "create_server" {
		return "", errors.New("id is needed; get it from servers in get_status")
	}
	var out json.RawMessage
	if err := agentCall(&http.Client{Timeout: 40 * time.Second}, cfg, method, path, body, &out); err != nil {
		return "", err
	}
	if method == "GET" {
		var v any
		if json.Unmarshal(out, &v) == nil && name == "list_server_types" && in.Find != "" {
			var all, some []AppType
			json.Unmarshal(out, &all)
			for _, t := range all {
				if strings.Contains(strings.ToLower(t.Name), strings.ToLower(in.Find)) {
					some = append(some, t)
				}
			}
			v = some
		}
		return pretty(v), nil
	}
	return done, nil
}

func ampTools(ro, rw obj) []obj {
	id := str("Server id, from servers in get_status")
	return []obj{
		{"name": "list_server_types", "annotations": ro, "description": "Kinds of game server AMP can create.", "inputSchema": schema(obj{"find": str("Only names containing this, e.g. minecraft")})},
		{"name": "create_server", "annotations": rw, "description": "Create a new game server in AMP. Only when the user asks for one; agree on the game and name first. It isn't installed or started yet. Then: start_server to turn its AMP instance on, get_server_settings and set_server_setting to set it up, install_server to download it, and start_server again. The user accepts any license, such as the Minecraft EULA, in AMP. Deleting is only possible in AMP.",
			"inputSchema": schema(obj{"type": str("Id from list_server_types"), "name": str("Name for the server")}, "type", "name")},
		{"name": "get_server_settings", "annotations": ro, "description": "A server's game settings with their current values and options (at most 80; use find to narrow it down).", "inputSchema": schema(obj{"id": id, "find": str("Only settings mentioning this, e.g. version")}, "id")},
		{"name": "set_server_setting", "annotations": rw, "description": "Change one game setting. Licenses, passwords and AMP's own settings are left to the user.", "inputSchema": schema(obj{"id": id, "node": str("node from get_server_settings"), "value": str("New value; for options, the key")}, "id", "node", "value")},
		{"name": "install_server", "annotations": rw, "description": "Download and install the server files for the chosen game and version. Don't run it on a server people are using.", "inputSchema": schema(obj{"id": id}, "id")},
		{"name": "start_server", "annotations": rw, "description": "Start a stopped server. It never restarts a running one.", "inputSchema": schema(obj{"id": id}, "id")},
	}
}

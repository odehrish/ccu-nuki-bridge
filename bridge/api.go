package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// JSON-Schnittstelle fuer die Oberflaeche (nur lokal; die Zentrale reicht sie per CGI weiter)

type apiDevice struct {
	ID         string                 `json:"id"`
	Address    string                 `json:"address"`
	Name       string                 `json:"name"`
	Model      string                 `json:"model"`
	HMType     string                 `json:"hmType"`
	Type       int                    `json:"type"`
	Opener     bool                   `json:"opener"`
	Source     string                 `json:"source"`
	BridgeID   string                 `json:"bridgeId,omitempty"`
	MatterNode int64                  `json:"matterNode,omitempty"`
	Online     bool                   `json:"online"`
	LastSeen   int64                  `json:"lastSeen"`
	Error      string                 `json:"error,omitempty"`
	FW         string                 `json:"fw,omitempty"`
	DoorSensor bool                   `json:"doorSensor"`
	Keypad     bool                   `json:"keypad"`
	Channels   map[int]map[string]any `json:"channels"`
}

func orEmpty[T any](x []T) []T {
	if x == nil {
		return []T{}
	}
	return x
}

func (a *App) apiState() map[string]any {
	var devs []apiDevice
	for _, d := range a.cfg.List() {
		l := a.L(d.ID)
		online, lerr, last := l.state()
		l.mu.Lock()
		fw := l.fw
		l.mu.Unlock()
		model := d.Model
		if model == "" {
			model = typeName(d.Type)
		}
		ad := apiDevice{ID: d.ID, Address: d.Address(), Name: d.Name, Model: model, HMType: d.HMType(), Type: d.Type, Opener: d.IsOpener(),
			Source: d.Source, BridgeID: d.BridgeID, MatterNode: d.MatterNode, Online: online, Error: lerr, FW: fw,
			DoorSensor: d.DoorSensor, Keypad: d.Keypad, Channels: map[int]map[string]any{}}
		if !last.IsZero() {
			ad.LastSeen = last.Unix()
		}
		a.hm.mu.Lock()
		for _, i := range d.ChannelIndexes() {
			vals := map[string]any{}
			for k, v := range a.hm.values[fmt.Sprintf("%s:%d", d.Address(), i)] {
				if k != "PRESS_SHORT" && k != "PRESS_LONG" {
					vals[k] = v
				}
			}
			ad.Channels[i] = vals
		}
		a.hm.mu.Unlock()
		devs = append(devs, ad)
	}
	sort.Slice(devs, func(i, j int) bool { return strings.ToLower(devs[i].Name) < strings.ToLower(devs[j].Name) })

	var found []map[string]any
	found = append(found, a.bridge.Found()...)
	found = append(found, a.web.Found()...)
	found = append(found, a.mqtt.Found()...)
	found = append(found, a.matter.Found()...)
	set := a.cfg.Get()
	return map[string]any{
		"version": version, "devices": orEmpty(devs), "found": orEmpty(found), "ccu": len(a.hm.targets()) > 0,
		"bridges": a.bridge.Status(), "web": a.web.Status(), "mqtt": a.mqtt.Status(), "matter": a.matter.Status(),
		"settings": map[string]any{"bridgePollSec": set.BridgePoll, "webPollSec": set.WebPollSec, "callbackPort": set.CallbackPort},
		"firewall": a.firewallStatus(),
	}
}

func (a *App) ServeAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path := q.Get("path")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	reply := func(code int, v any) {
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	ok := func() { reply(200, map[string]any{"ok": true}) }
	fail := func(code int, err error) { reply(code, map[string]any{"error": err.Error()}) }

	if !sessions.Valid(q.Get("sid")) {
		fail(401, errors.New("Nicht angemeldet oder keine Administratorrechte"))
		return
	}
	var body map[string]any
	if r.Method == "POST" {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		json.Unmarshal(raw, &body)
	}
	if body == nil {
		body = map[string]any{}
	}
	str := func(k string) string { return strings.TrimSpace(asString(body[k])) }
	num := func(k string) int { return int(asFloat(body[k])) }

	switch path {
	case "/state":
		reply(200, a.apiState())

	// ---- Nuki Bridge
	case "/bridge/discover":
		list, err := a.bridge.Discover()
		if err != nil {
			fail(502, err)
			return
		}
		reply(200, map[string]any{"bridges": orEmpty(list)})
	case "/bridge/add":
		host := strings.TrimSuffix(strings.TrimPrefix(str("host"), "http://"), "/")
		port := num("port")
		if h, p, found := strings.Cut(host, ":"); found {
			host = h
			port, _ = strconv.Atoi(p)
		}
		if host == "" {
			fail(400, errors.New("Bitte IP-Adresse der Bridge angeben"))
			return
		}
		if port == 0 {
			port = 8080
		}
		token := str("token")
		if token == "" {
			t, err := a.bridge.Auth(host, port)
			if err != nil {
				fail(400, err)
				return
			}
			token = t
		}
		nb, err := a.bridge.AddBridge(str("id"), host, port, token)
		if err != nil {
			fail(400, err)
			return
		}
		reply(200, map[string]any{"ok": true, "id": nb.ID})
	case "/bridge/remove":
		a.bridge.RemoveBridge(str("id"))
		ok()

	// ---- Nuki Web
	case "/web":
		token := str("token")
		old := a.cfg.Get().WebToken
		if token == "" && body["keepToken"] == true {
			token = old
		}
		a.cfg.Update(func(c *Config) {
			c.WebToken = token
			if v := num("pollSec"); v >= 10 && v <= 3600 {
				c.WebPollSec = v
			}
		})
		if token != "" {
			if err := a.web.Check(); err != nil {
				a.cfg.Update(func(c *Config) { c.WebToken = old })
				fail(400, err)
				return
			}
		}
		a.web.Poll()
		ok()

	// ---- MQTT
	case "/mqtt":
		a.cfg.Update(func(c *Config) {
			m := &c.MQTT
			if body["enabled"] != nil {
				m.Enabled = asBool(body["enabled"])
			}
			if v := num("port"); v > 0 && v < 65536 {
				m.Port = v
			}
			if body["user"] != nil && str("user") != "" && len(str("user")) <= 32 {
				m.User = str("user")
			}
			if body["newPass"] == true {
				m.Pass = randomPassword(12)
			} else if p := str("pass"); p != "" && len(p) <= 32 {
				m.Pass = p
			}
			if body["external"] != nil {
				m.External = asBool(body["external"])
			}
			if body["extHost"] != nil {
				m.ExtHost = str("extHost")
			}
			if body["extUser"] != nil {
				m.ExtUser = str("extUser")
			}
			if p := str("extPass"); p != "" || body["keepExtPass"] == false {
				m.ExtPass = p
			}
		})
		a.mqtt.Restart()
		ok()

	// ---- Matter
	case "/matter":
		u := str("url")
		if u != "" {
			if _, _, err := splitWS(u); err != nil {
				fail(400, fmt.Errorf("Adresse des Matter-Servers: %v", err))
				return
			}
		}
		a.cfg.Update(func(c *Config) { c.MatterURL = u })
		a.matter.Restart()
		ok()

	// ---- Geraete
	case "/add":
		d, err := a.addFound(str("source"), str("id"))
		if err != nil {
			fail(400, err)
			return
		}
		reply(200, map[string]any{"ok": true, "id": d.ID})
	case "/remove":
		a.RemoveDevice(str("id"), true)
		ok()
	case "/action":
		d := a.cfg.Find(str("id"))
		if d == nil {
			fail(404, errors.New("Geraet nicht gefunden"))
			return
		}
		if err := a.Action(d, num("action")); err != nil {
			fail(400, err)
			return
		}
		ok()
	case "/control":
		if err := a.Control(str("address"), str("key"), body["value"]); err != nil {
			fail(400, err)
			return
		}
		ok()
	case "/refresh":
		for _, d := range a.cfg.List() {
			a.Refresh(d)
		}
		ok()
	case "/resync":
		for _, d := range a.cfg.List() {
			a.hm.AnnounceDevice(d)
		}
		go a.nameDevices()
		ok()
	case "/settings":
		a.cfg.Update(func(c *Config) {
			if v := num("bridgePollSec"); v >= 10 && v <= 3600 {
				c.BridgePoll = v
			}
			if v := num("webPollSec"); v >= 10 && v <= 3600 {
				c.WebPollSec = v
			}
		})
		ok()
	case "/firewall/open":
		if err := a.openFirewall(); err != nil {
			fail(500, err)
			return
		}
		ok()
	default:
		fail(404, errors.New("unbekannter Aufruf"))
	}
}

// Gefundenes Geraet aus einer Anbindung uebernehmen
func (a *App) addFound(source, id string) (*Device, error) {
	var list []map[string]any
	switch source {
	case "bridge":
		list = a.bridge.Found()
	case "web":
		list = a.web.Found()
	case "mqtt":
		list = a.mqtt.Found()
	case "matter":
		list = a.matter.Found()
	default:
		return nil, errors.New("unbekannte Anbindung")
	}
	var f map[string]any
	for _, x := range list {
		if strings.EqualFold(asString(x["id"]), id) {
			f = x
		}
	}
	if f == nil {
		return nil, errors.New("Geraet wurde in dieser Anbindung nicht gefunden")
	}
	d := &Device{ID: asString(f["id"]), Source: source, Type: int(asFloat(f["type"])), Name: asString(f["name"])}
	if old := a.cfg.Find(d.ID); old != nil {
		cp := *old
		cp.Source, cp.Type = d.Source, d.Type
		if cp.Name == "" {
			cp.Name = d.Name
		}
		d = &cp
	}
	d.BridgeID, d.WebID, d.MatterNode, d.MatterEP = "", 0, 0, 0
	switch source {
	case "bridge":
		d.BridgeID = asString(f["bridgeId"])
	case "web":
		d.WebID = int64(asFloat(f["webId"]))
	case "matter":
		d.MatterNode = int64(asFloat(f["node"]))
		d.MatterEP = int(asFloat(f["endpoint"]))
		d.Model = strings.TrimSpace(asString(f["vendor"]) + " " + asString(f["product"]))
	}
	if d.Name == "" {
		d.Name = typeName(d.Type) + " " + d.ID
	}
	if source != "matter" {
		d.Model = typeName(d.Type)
	}
	a.setOnline(d, false, "")
	a.AddDevice(d)
	return d, nil
}

// ---------------------------------------------------------------- Firewall der Zentrale

var firewallConf = "/etc/config/firewall.conf"

func (a *App) neededPorts() []int {
	set := a.cfg.Get()
	ports := []int{}
	if len(a.cfg.BridgeList()) > 0 {
		ports = append(ports, set.CallbackPort)
	}
	if set.MQTT.Enabled && !set.MQTT.External {
		ports = append(ports, set.MQTT.Port)
	}
	return ports
}

func (a *App) firewallStatus() map[string]any {
	raw, err := os.ReadFile(firewallConf)
	mode, user := "", map[int]bool{}
	if err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			k, v, found := strings.Cut(line, "=")
			if !found {
				continue
			}
			switch strings.TrimSpace(k) {
			case "MODE":
				mode = strings.TrimSpace(v)
			case "USERPORTS":
				for _, p := range strings.Fields(v) {
					n, _ := strconv.Atoi(p)
					user[n] = true
				}
			}
		}
	}
	var missing []int
	if mode != "MOST_OPEN" && err == nil {
		for _, p := range a.neededPorts() {
			if !user[p] {
				missing = append(missing, p)
			}
		}
	}
	return map[string]any{"known": err == nil, "mode": mode, "needed": a.neededPorts(), "missing": orEmpty(missing)}
}

func (a *App) openFirewall() error {
	ports := a.neededPorts()
	if len(ports) == 0 {
		return nil
	}
	script := filepath.Join(filepath.Dir(a.cfg.path), "firewall.tcl")
	args := []string{script, "add"}
	for _, p := range ports {
		args = append(args, strconv.Itoa(p))
	}
	out, err := exec.Command("/bin/tclsh", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("Firewall konnte nicht angepasst werden: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

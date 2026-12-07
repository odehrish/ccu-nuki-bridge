package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Matter ueber einen vorhandenen Matter-Server (python-matter-server, z. B. aus Home Assistant).
// Die Schloesser werden dort in Betrieb genommen; die Bridge liest den Zustand mit und steuert ueber device_command.

const (
	clDoorLock    = 257
	clPowerSource = 47
	clBasicInfo   = 40
)

type matterNode struct {
	id        int64
	available bool
	attrs     map[string]any // "ep/cluster/attr" -> Wert
}

type MatterClient struct {
	a       *App
	mu      sync.Mutex
	conn    *wsConn
	nodes   map[int64]*matterNode
	pending map[string]chan map[string]any
	msgID   int
	err     string
	ok      bool
	info    map[string]any
	restart chan struct{}
}

func newMatterClient(a *App) *MatterClient {
	return &MatterClient{a: a, nodes: map[int64]*matterNode{}, pending: map[string]chan map[string]any{}, restart: make(chan struct{}, 1)}
}

func (mc *MatterClient) Start() { go mc.loop() }

// Neu verbinden (nach Aenderung der Adresse)
func (mc *MatterClient) Restart() {
	mc.mu.Lock()
	if mc.conn != nil {
		mc.conn.Close()
	}
	mc.mu.Unlock()
	select {
	case mc.restart <- struct{}{}:
	default:
	}
}

func splitWS(raw string) (string, string, error) {
	if raw == "" {
		return "", "", errors.New("keine Adresse")
	}
	if !strings.Contains(raw, "://") {
		raw = "ws://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "", errors.New("ungueltige Adresse")
	}
	if u.Scheme != "ws" {
		return "", "", errors.New("nur ws:// wird unterstuetzt")
	}
	host := u.Host
	if u.Port() == "" {
		host += ":5580"
	}
	path := u.Path
	if path == "" || path == "/" {
		path = "/ws"
	}
	return host, path, nil
}

func (mc *MatterClient) loop() {
	for {
		addr := mc.a.cfg.Get().MatterURL
		if addr != "" {
			err := mc.session(addr)
			mc.mu.Lock()
			mc.ok = false
			mc.conn = nil
			if err != nil {
				mc.err = err.Error()
			}
			for _, ch := range mc.pending {
				close(ch)
			}
			mc.pending = map[string]chan map[string]any{}
			mc.mu.Unlock()
			if err != nil {
				log.Printf("Matter: %v", err)
			}
			for _, d := range mc.a.cfg.List() {
				if d.Source == "matter" {
					mc.a.setOnline(d, false, "Matter-Server nicht verbunden")
				}
			}
		} else {
			mc.mu.Lock()
			mc.err, mc.ok = "", false
			mc.nodes = map[int64]*matterNode{}
			mc.mu.Unlock()
		}
		select {
		case <-mc.restart:
		case <-time.After(20 * time.Second):
		}
	}
}

func (mc *MatterClient) session(addr string) error {
	host, path, err := splitWS(addr)
	if err != nil {
		return err
	}
	c, err := wsDial(host, path, 10*time.Second)
	if err != nil {
		return fmt.Errorf("Matter-Server %s nicht erreichbar (%v)", host, err)
	}
	defer c.Close()
	first, err := c.ReadMessage(15 * time.Second)
	if err != nil {
		return errors.New("Matter-Server antwortet nicht")
	}
	var info map[string]any
	json.Unmarshal(first, &info)
	mc.mu.Lock()
	mc.conn = c
	mc.info = info
	mc.mu.Unlock()
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				c.Ping()
			}
		}
	}()
	// Abonnieren in eigener Goroutine, damit die Antwort im Lesevorgang ankommt
	go func() {
		r, err := mc.call("start_listening", nil, 60*time.Second)
		if err != nil {
			mc.mu.Lock()
			mc.err = "start_listening: " + err.Error()
			mc.mu.Unlock()
			c.Close()
			return
		}
		nodes, _ := r.([]any)
		mc.mu.Lock()
		mc.nodes = map[int64]*matterNode{}
		for _, n := range nodes {
			if mn := parseNode(m(n)); mn != nil {
				mc.nodes[mn.id] = mn
			}
		}
		mc.ok, mc.err = true, ""
		mc.mu.Unlock()
		log.Printf("Matter-Server verbunden, %d Knoten", len(nodes))
		for _, d := range mc.a.cfg.List() {
			if d.Source == "matter" {
				mc.Replay(d)
			}
		}
	}()
	for {
		raw, err := c.ReadMessage(120 * time.Second)
		if err != nil {
			return errors.New("Verbindung zum Matter-Server getrennt")
		}
		var msg map[string]any
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		if id := asString(msg["message_id"]); id != "" {
			mc.mu.Lock()
			ch := mc.pending[id]
			delete(mc.pending, id)
			mc.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
			continue
		}
		mc.event(asString(msg["event"]), msg["data"])
	}
}

func (mc *MatterClient) call(cmd string, args map[string]any, timeout time.Duration) (any, error) {
	mc.mu.Lock()
	c := mc.conn
	if c == nil {
		mc.mu.Unlock()
		return nil, errors.New("Matter-Server nicht verbunden")
	}
	mc.msgID++
	id := strconv.Itoa(mc.msgID)
	ch := make(chan map[string]any, 1)
	mc.pending[id] = ch
	mc.mu.Unlock()
	req := map[string]any{"message_id": id, "command": cmd}
	if args != nil {
		req["args"] = args
	}
	b, _ := json.Marshal(req)
	if err := c.WriteText(b); err != nil {
		return nil, err
	}
	select {
	case r, ok := <-ch:
		if !ok {
			return nil, errors.New("Verbindung getrennt")
		}
		if ec, has := r["error_code"]; has {
			det := asString(r["details"])
			if det == "" {
				det = fmt.Sprint(ec)
			}
			return nil, errors.New(det)
		}
		return r["result"], nil
	case <-time.After(timeout):
		mc.mu.Lock()
		delete(mc.pending, id)
		mc.mu.Unlock()
		return nil, errors.New("keine Antwort vom Matter-Server")
	}
}

func parseNode(n map[string]any) *matterNode {
	if _, ok := n["node_id"]; !ok {
		return nil
	}
	mn := &matterNode{id: int64(asFloat(n["node_id"])), available: n["available"] != false, attrs: map[string]any{}}
	for k, v := range m(n["attributes"]) {
		mn.attrs[k] = v
	}
	return mn
}

// Endpunkt mit Tuerschloss-Cluster
func (n *matterNode) lockEndpoint() int {
	best := -1
	for k := range n.attrs {
		p := strings.Split(k, "/")
		if len(p) == 3 && p[1] == strconv.Itoa(clDoorLock) {
			ep, _ := strconv.Atoi(p[0])
			if best < 0 || ep < best {
				best = ep
			}
		}
	}
	return best
}

func (n *matterNode) attr(ep, cl, at int) (any, bool) {
	v, ok := n.attrs[fmt.Sprintf("%d/%d/%d", ep, cl, at)]
	return v, ok
}

// Batterie-Attribute koennen auf einem anderen Endpunkt liegen
func (n *matterNode) anyAttr(cl, at int) (any, bool) {
	suffix := fmt.Sprintf("/%d/%d", cl, at)
	var keys []string
	for k := range n.attrs {
		if strings.HasSuffix(k, suffix) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil, false
	}
	sort.Strings(keys)
	return n.attrs[keys[0]], true
}

func (n *matterNode) label() string {
	for _, at := range []int{5, 3} {
		if v, ok := n.attr(0, clBasicInfo, at); ok && asString(v) != "" {
			return asString(v)
		}
	}
	return fmt.Sprintf("Matter-Schloss %d", n.id)
}

func (mc *MatterClient) event(ev string, data any) {
	switch ev {
	case "attribute_updated":
		a := arr(data)
		if len(a) < 3 {
			return
		}
		id := int64(asFloat(a[0]))
		mc.mu.Lock()
		n := mc.nodes[id]
		if n != nil {
			n.attrs[asString(a[1])] = a[2]
		}
		mc.mu.Unlock()
		if n != nil {
			mc.push(id)
		}
	case "node_added", "node_updated":
		if mn := parseNode(m(data)); mn != nil {
			mc.mu.Lock()
			mc.nodes[mn.id] = mn
			mc.mu.Unlock()
			mc.push(mn.id)
		}
	case "node_removed":
		id := int64(asFloat(data))
		mc.mu.Lock()
		delete(mc.nodes, id)
		mc.mu.Unlock()
		if d := mc.a.cfg.Find(matterDevID(id)); d != nil {
			mc.a.setOnline(d, false, "Knoten wurde aus dem Matter-Server entfernt")
		}
	case "server_shutdown":
		mc.mu.Lock()
		if mc.conn != nil {
			mc.conn.Close()
		}
		mc.mu.Unlock()
	}
}

func matterDevID(node int64) string { return "M" + strconv.FormatInt(node, 10) }

func (mc *MatterClient) push(node int64) {
	if d := mc.a.cfg.Find(matterDevID(node)); d != nil && d.Source == "matter" {
		mc.Replay(d)
	}
}

func (mc *MatterClient) Replay(d *Device) {
	mc.mu.Lock()
	n := mc.nodes[d.MatterNode]
	var cp *matterNode
	if n != nil {
		cp = &matterNode{id: n.id, available: n.available, attrs: map[string]any{}}
		for k, v := range n.attrs {
			cp.attrs[k] = v
		}
	}
	mc.mu.Unlock()
	if cp == nil {
		return
	}
	if !cp.available {
		mc.a.setOnline(d, false, "Matter: Schloss nicht erreichbar")
		return
	}
	ep := d.MatterEP
	if ep <= 0 {
		ep = cp.lockEndpoint()
	}
	if v, ok := cp.attr(0, clBasicInfo, 10); ok {
		mc.a.setFW(d, asString(v))
	}
	mc.a.Apply(d, matterState(cp, ep))
}

// Matter-Werte in Nuki-Zustaende uebersetzen
func matterState(n *matterNode, ep int) NukiState {
	var st NukiState
	if v, ok := n.attr(ep, clDoorLock, 0); ok {
		if v == nil {
			st.State = iptr(255)
		} else {
			switch int(asFloat(v)) {
			case 1:
				st.State = iptr(1)
			case 2:
				st.State = iptr(3)
			case 3:
				st.State = iptr(5)
			default:
				st.State = iptr(255)
			}
		}
	}
	if v, ok := n.attr(ep, clDoorLock, 3); ok && v != nil {
		ds := 4
		switch int(asFloat(v)) {
		case 0, 3, 5:
			ds = 3
		case 1:
			ds = 2
		}
		st.DoorState = iptr(ds)
	}
	if v, ok := n.anyAttr(clPowerSource, 12); ok && v != nil {
		st.BatteryCharge = iptr(int(asFloat(v)) / 2)
	}
	if v, ok := n.anyAttr(clPowerSource, 14); ok && v != nil {
		st.BatteryCritical = bptr(int(asFloat(v)) >= 2)
	}
	return st
}

func (mc *MatterClient) Action(d *Device, act int) error {
	mc.mu.Lock()
	n := mc.nodes[d.MatterNode]
	var feat int
	ep := d.MatterEP
	if n != nil {
		if ep <= 0 {
			ep = n.lockEndpoint()
		}
		if v, ok := n.attr(ep, clDoorLock, 65532); ok {
			feat = int(asFloat(v))
		}
	}
	mc.mu.Unlock()
	if n == nil {
		return errors.New("Schloss ist im Matter-Server nicht (mehr) vorhanden")
	}
	unbolt := feat&(1<<12) != 0
	cmd := ""
	switch act {
	case 2, 6:
		cmd = "LockDoor"
	case 1:
		cmd = "UnlockDoor"
		if unbolt {
			cmd = "UnboltDoor"
		}
	case 3:
		cmd = "UnlockDoor"
	default:
		return errors.New("Lock 'n' Go ist ueber Matter nicht verfuegbar")
	}
	_, err := mc.call("device_command", map[string]any{"node_id": d.MatterNode, "endpoint_id": ep, "cluster_id": clDoorLock,
		"command_name": cmd, "payload": map[string]any{}, "timed_request_timeout_ms": 10000}, 30*time.Second)
	if err != nil {
		return fmt.Errorf("Matter: %v", err)
	}
	return nil
}

func (mc *MatterClient) Found() []map[string]any {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	out := []map[string]any{}
	for _, n := range mc.nodes {
		ep := n.lockEndpoint()
		if ep < 0 {
			continue
		}
		vendor := ""
		if v, ok := n.attr(0, clBasicInfo, 1); ok {
			vendor = asString(v)
		}
		product := ""
		if v, ok := n.attr(0, clBasicInfo, 3); ok {
			product = asString(v)
		}
		d := mc.a.cfg.Find(matterDevID(n.id))
		out = append(out, map[string]any{"source": "matter", "id": matterDevID(n.id), "node": n.id, "endpoint": ep, "name": n.label(),
			"vendor": vendor, "product": product, "available": n.available, "type": -1, "added": d != nil, "addedSource": sourceOf(d)})
	}
	sort.Slice(out, func(i, j int) bool { return asFloat(out[i]["node"]) < asFloat(out[j]["node"]) })
	return out
}

func (mc *MatterClient) Status() map[string]any {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	s := map[string]any{"url": mc.a.cfg.Get().MatterURL, "connected": mc.ok, "error": mc.err, "nodes": len(mc.nodes)}
	if mc.info != nil {
		s["sdkVersion"] = asString(mc.info["sdk_version"])
	}
	return s
}

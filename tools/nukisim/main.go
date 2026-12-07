// Nuki-Simulator fuer Tests ohne echte Geraete:
// Bridge-HTTP-API mit Rueckmeldungen, Bridge-Suche, Nuki Web, MQTT-Schloss und Matter-Server (WebSocket).
package main

import (
	"bufio"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type lock struct {
	ID         uint32
	Type       int
	Name       string
	State      int
	Mode       int
	BatCrit    bool
	Charge     int
	Charging   bool
	Door       int // 0 = kein Tuersensor
	Keypad     bool
	KeypadCrit bool
	RingTS     string
	Ring       bool
	FW         string
	LastAction int
	Trigger    int
}

type world struct {
	mu        sync.Mutex
	bridge    []*lock
	web       []*lock
	mqttLocks []*lock
	callbacks []string
	token     string
	webToken  string
	bridgeIP  string
	notify    func(l *lock, src string)
}

var w = &world{token: "simtoken", webToken: "webtoken"}

func stateName(l *lock) string {
	if l.Type == 2 {
		return map[int]string{0: "untrained", 1: "online", 3: "rto active", 5: "open", 7: "opening"}[l.State]
	}
	return map[int]string{1: "locked", 2: "unlocking", 3: "unlocked", 4: "locking", 5: "unlatched", 6: "unlocked (lock 'n' go)", 7: "unlatching", 254: "motor blocked"}[l.State]
}

func bridgeState(l *lock) map[string]any {
	s := map[string]any{"mode": l.Mode, "state": l.State, "stateName": stateName(l), "batteryCritical": l.BatCrit,
		"timestamp": time.Now().UTC().Format("2006-01-02T15:04:05+00:00")}
	if l.Type != 2 {
		s["batteryCharging"] = l.Charging
		s["batteryChargeState"] = l.Charge
		if l.Keypad {
			s["keypadBatteryCritical"] = l.KeypadCrit
		}
		if l.Door > 0 {
			s["doorsensorState"] = l.Door
			s["doorsensorStateName"] = map[int]string{2: "door closed", 3: "door opened"}[l.Door]
		}
	} else {
		s["ringactionTimestamp"] = l.RingTS
		s["ringactionState"] = l.Ring
	}
	return s
}

// ---------------------------------------------------------------- Zustandswechsel

func (w *world) changed(l *lock, src string) {
	if w.notify != nil {
		w.notify(l, src)
	}
}

func (w *world) act(l *lock, act int, src string, trigger int) {
	step := func(d time.Duration, f func()) {
		time.Sleep(d)
		w.mu.Lock()
		f()
		w.mu.Unlock()
		w.changed(l, src)
	}
	w.mu.Lock()
	l.LastAction, l.Trigger = act, trigger
	w.mu.Unlock()
	go func() {
		if l.Type == 2 {
			switch act {
			case 1:
				step(300*time.Millisecond, func() { l.State = 3 })
			case 2:
				step(300*time.Millisecond, func() { l.State = 1 })
			case 3:
				prev := l.State
				step(300*time.Millisecond, func() { l.State = 7 })
				step(time.Second, func() { l.State = 5 })
				step(2*time.Second, func() { l.State = prev })
			case 4:
				step(300*time.Millisecond, func() { l.Mode = 3 })
			case 5:
				step(300*time.Millisecond, func() { l.Mode = 2 })
			}
			return
		}
		switch act {
		case 1:
			step(300*time.Millisecond, func() { l.State = 2 })
			step(time.Second, func() { l.State = 3 })
		case 2, 6:
			step(300*time.Millisecond, func() { l.State = 4 })
			step(time.Second, func() { l.State = 1 })
		case 3:
			step(300*time.Millisecond, func() { l.State = 7 })
			step(time.Second, func() { l.State = 5 })
			step(2*time.Second, func() { l.State = 3 })
		case 4:
			step(300*time.Millisecond, func() { l.State = 6 })
			step(3*time.Second, func() { l.State = 4 })
			step(time.Second, func() { l.State = 1 })
		case 5:
			step(300*time.Millisecond, func() { l.State = 7 })
			step(time.Second, func() { l.State = 5 })
			step(3*time.Second, func() { l.State = 4 })
			step(time.Second, func() { l.State = 1 })
		}
	}()
}

func find(list []*lock, id uint32) *lock {
	for _, l := range list {
		if l.ID == id {
			return l
		}
	}
	return nil
}

// ---------------------------------------------------------------- Bridge-HTTP-API

func tokenOK(q map[string][]string) bool {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	if get("token") == w.token {
		return true
	}
	ts, rnr, h := get("ts"), get("rnr"), get("hash")
	if ts == "" || h == "" {
		return false
	}
	t, err := time.Parse("2006-01-02T15:04:05Z", ts)
	if err != nil || time.Since(t) > time.Minute || time.Until(t) > time.Minute {
		return false
	}
	sum := sha256.Sum256([]byte(ts + "," + rnr + "," + w.token))
	return hex.EncodeToString(sum[:]) == h
}

func jsonReply(rw http.ResponseWriter, code int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(code)
	json.NewEncoder(rw).Encode(v)
}

func bridgeHandler(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	log.Printf("Bridge: %s", r.URL.Path)
	switch r.URL.Path {
	case "/auth":
		time.Sleep(500 * time.Millisecond) // Knopfdruck
		jsonReply(rw, 200, map[string]any{"token": w.token, "success": true})
		return
	case "/ring", "/door", "/battery": // nur Simulator
		id, _ := strconv.ParseUint(q.Get("id"), 16, 32)
		w.mu.Lock()
		l := find(w.bridge, uint32(id))
		src := "bridge"
		if l == nil {
			l = find(w.mqttLocks, uint32(id))
			src = "mqtt"
		}
		if l == nil {
			l = find(w.web, uint32(id))
			src = "web"
		}
		if l == nil {
			w.mu.Unlock()
			jsonReply(rw, 404, map[string]any{"error": "unbekannt"})
			return
		}
		switch r.URL.Path {
		case "/ring":
			l.RingTS = time.Now().UTC().Format("2006-01-02T15:04:05+00:00")
			l.Ring = true
		case "/door":
			l.Door, _ = strconv.Atoi(q.Get("state"))
		case "/battery":
			l.BatCrit = q.Get("critical") == "1"
		}
		w.mu.Unlock()
		w.changed(l, src)
		jsonReply(rw, 200, map[string]any{"ok": true})
		return
	}
	if !tokenOK(q) {
		rw.WriteHeader(401)
		return
	}
	switch r.URL.Path {
	case "/info":
		jsonReply(rw, 200, map[string]any{"bridgeType": 1, "ids": map[string]any{"hardwareId": 11223344, "serverId": 987654},
			"versions": map[string]any{"firmwareVersion": "2.16.1", "wifiFirmwareVersion": "2.4.0"}, "uptime": 1234,
			"currentTime": time.Now().UTC().Format(time.RFC3339), "serverConnected": true})
	case "/list":
		w.mu.Lock()
		out := []any{}
		for _, l := range w.bridge {
			out = append(out, map[string]any{"nukiId": l.ID, "deviceType": l.Type, "name": l.Name, "firmwareVersion": l.FW, "lastKnownState": bridgeState(l)})
		}
		w.mu.Unlock()
		jsonReply(rw, 200, out)
	case "/lockState":
		id, _ := strconv.ParseUint(q.Get("nukiId"), 10, 32)
		w.mu.Lock()
		l := find(w.bridge, uint32(id))
		var s map[string]any
		if l != nil {
			s = bridgeState(l)
			s["success"] = true
		}
		w.mu.Unlock()
		if l == nil {
			rw.WriteHeader(404)
			return
		}
		jsonReply(rw, 200, s)
	case "/lockAction":
		id, _ := strconv.ParseUint(q.Get("nukiId"), 10, 32)
		act, _ := strconv.Atoi(q.Get("action"))
		w.mu.Lock()
		l := find(w.bridge, uint32(id))
		w.mu.Unlock()
		if l == nil {
			rw.WriteHeader(404)
			return
		}
		if act < 1 || act > 5 {
			rw.WriteHeader(400)
			return
		}
		log.Printf("Bridge: Aktion %d fuer %s", act, l.Name)
		w.act(l, act, "bridge", 0)
		jsonReply(rw, 200, map[string]any{"success": true, "batteryCritical": false})
	case "/callback/add":
		u := q.Get("url")
		w.mu.Lock()
		if len(w.callbacks) >= 3 {
			w.mu.Unlock()
			jsonReply(rw, 200, map[string]any{"success": false, "message": "too many callback urls"})
			return
		}
		w.callbacks = append(w.callbacks, u)
		w.mu.Unlock()
		log.Printf("Bridge: Callback %s", u)
		jsonReply(rw, 200, map[string]any{"success": true})
	case "/callback/list":
		w.mu.Lock()
		out := []any{}
		for i, u := range w.callbacks {
			out = append(out, map[string]any{"id": i, "url": u})
		}
		w.mu.Unlock()
		jsonReply(rw, 200, map[string]any{"callbacks": out})
	case "/callback/remove":
		i, _ := strconv.Atoi(q.Get("id"))
		w.mu.Lock()
		if i >= 0 && i < len(w.callbacks) {
			w.callbacks = append(w.callbacks[:i], w.callbacks[i+1:]...)
		}
		w.mu.Unlock()
		jsonReply(rw, 200, map[string]any{"success": true})
	default:
		rw.WriteHeader(404)
	}
}

func sendCallbacks(l *lock) {
	w.mu.Lock()
	body := bridgeState(l)
	body["nukiId"] = l.ID
	body["deviceType"] = l.Type
	urls := append([]string(nil), w.callbacks...)
	w.mu.Unlock()
	b, _ := json.Marshal(body)
	for _, u := range urls {
		go func(u string) {
			cl := &http.Client{Timeout: 5 * time.Second}
			resp, err := cl.Post(u, "application/json", strings.NewReader(string(b)))
			if err != nil {
				log.Printf("Callback %s: %v", u, err)
				return
			}
			resp.Body.Close()
		}(u)
	}
}

// ---------------------------------------------------------------- Nuki Web

func webState(l *lock) map[string]any {
	s := map[string]any{"mode": l.Mode, "state": l.State, "trigger": l.Trigger, "lastAction": l.LastAction,
		"batteryCritical": l.BatCrit, "batteryCharging": l.Charging, "batteryCharge": l.Charge, "keypadBatteryCritical": l.KeypadCrit,
		"doorState": l.Door, "ringToOpenTimer": 0, "nightMode": false}
	if l.Door == 0 {
		s["doorState"] = 0
	}
	return s
}

func webHandler(rw http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+w.webToken {
		jsonReply(rw, 401, map[string]any{"detailMessage": "Your access token is not authorized"})
		return
	}
	log.Printf("Web: %s %s", r.Method, r.URL.Path)
	if r.URL.Path == "/smartlock" && r.Method == "GET" {
		w.mu.Lock()
		out := []any{}
		for _, l := range w.web {
			sid := int64(l.Type)<<32 | int64(l.ID)
			out = append(out, map[string]any{"smartlockId": sid, "accountId": 1, "type": l.Type, "lmType": 0, "authId": 5, "name": l.Name,
				"favorite": false, "firmwareVersion": 3<<16 | 8<<8 | 2, "hardwareVersion": 1, "serverState": 0, "adminPinState": 0,
				"virtualDevice": false, "state": webState(l), "config": map[string]any{"name": l.Name, "keypadPaired": l.Keypad, "keypad2Paired": false}})
		}
		w.mu.Unlock()
		jsonReply(rw, 200, out)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/smartlock/") && strings.HasSuffix(r.URL.Path, "/action") && r.Method == "POST" {
		sid, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/smartlock/"), "/action"), 10, 64)
		var body struct {
			Action int `json:"action"`
			Option int `json:"option"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		w.mu.Lock()
		l := find(w.web, uint32(sid&0xFFFFFFFF))
		w.mu.Unlock()
		if l == nil {
			rw.WriteHeader(404)
			return
		}
		log.Printf("Web: Aktion %d (Option %d) fuer %s", body.Action, body.Option, l.Name)
		w.act(l, body.Action, "web", 4)
		rw.WriteHeader(204)
		return
	}
	rw.WriteHeader(404)
}

// ---------------------------------------------------------------- MQTT-Schloss (Client)

func mqStr(s string) []byte {
	b := make([]byte, 2+len(s))
	binary.BigEndian.PutUint16(b, uint16(len(s)))
	copy(b[2:], s)
	return b
}

func varint(n int) []byte {
	var out []byte
	for {
		b := byte(n % 128)
		n /= 128
		if n > 0 {
			b |= 0x80
		}
		out = append(out, b)
		if n == 0 {
			return out
		}
	}
}

func packet(typ, flags byte, body []byte) []byte {
	return append(append([]byte{typ<<4 | flags}, varint(len(body))...), body...)
}

func readPacket(r *bufio.Reader) (byte, byte, []byte, error) {
	h, err := r.ReadByte()
	if err != nil {
		return 0, 0, nil, err
	}
	n, mul := 0, 1
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, 0, nil, err
		}
		n += int(b&0x7f) * mul
		if b&0x80 == 0 {
			break
		}
		mul *= 128
	}
	body := make([]byte, n)
	_, err = io.ReadFull(r, body)
	return h >> 4, h & 15, body, err
}

type mqttLock struct {
	l    *lock
	conn net.Conn
	mu   sync.Mutex
	pid  uint16
	v5   bool
}

func (m *mqttLock) pub(topic, payload string, retain bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn == nil {
		return
	}
	var f byte
	if retain {
		f = 1
	}
	body := mqStr(topic)
	if m.v5 {
		body = append(body, 0)
	}
	m.conn.Write(packet(3, f, append(body, payload...)))
}

func (m *mqttLock) publishAll() {
	w.mu.Lock()
	l := *m.l
	w.mu.Unlock()
	p := fmt.Sprintf("nuki/%X/", l.ID)
	m.pub(p+"deviceType", strconv.Itoa(l.Type), true)
	m.pub(p+"name", l.Name, true)
	m.pub(p+"firmware", l.FW, true)
	m.pub(p+"connected", "true", true)
	m.publishState()
}

func (m *mqttLock) publishState() {
	w.mu.Lock()
	l := *m.l
	w.mu.Unlock()
	p := fmt.Sprintf("nuki/%X/", l.ID)
	m.pub(p+"mode", strconv.Itoa(l.Mode), true)
	m.pub(p+"state", strconv.Itoa(l.State), true)
	m.pub(p+"batteryCritical", strconv.FormatBool(l.BatCrit), true)
	m.pub(p+"batteryChargeState", strconv.Itoa(l.Charge), true)
	m.pub(p+"batteryCharging", strconv.FormatBool(l.Charging), true)
	if l.Keypad {
		m.pub(p+"keypadBatteryCritical", strconv.FormatBool(l.KeypadCrit), true)
	}
	if l.Door > 0 {
		m.pub(p+"doorsensorState", strconv.Itoa(l.Door), true)
		m.pub(p+"doorsensorBatteryCritical", "false", true)
	}
	m.pub(p+"timestamp", time.Now().UTC().Format(time.RFC3339), true)
}

func (m *mqttLock) run(addr, user, pass string, v5 bool) {
	m.v5 = v5
	for {
		err := m.session(addr, user, pass)
		log.Printf("MQTT-Schloss %X: %v", m.l.ID, err)
		time.Sleep(5 * time.Second)
	}
}

func (m *mqttLock) session(addr, user, pass string) error {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	id := fmt.Sprintf("Nuki_%X", m.l.ID)
	level := byte(4)
	if m.v5 {
		level = 5
	}
	body := append(mqStr("MQTT"), level, 0xE6, 0, 30) // Benutzer, Passwort, Will (retain, QoS0), clean
	if m.v5 {
		body = append(body, 0)
	}
	body = append(body, mqStr(id)...)
	if m.v5 {
		body = append(body, 0)
	}
	body = append(body, mqStr(fmt.Sprintf("nuki/%X/connected", m.l.ID))...)
	body = append(body, mqStr("false")...)
	body = append(body, mqStr(user)...)
	body = append(body, mqStr(pass)...)
	c.Write(packet(1, 0, body))
	r := bufio.NewReader(c)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	t, _, b, err := readPacket(r)
	if err != nil || t != 2 {
		return fmt.Errorf("kein CONNACK (%v)", err)
	}
	if b[1] != 0 {
		return fmt.Errorf("Anmeldung abgelehnt (Code %d)", b[1])
	}
	m.mu.Lock()
	m.conn = c
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.conn = nil
		m.mu.Unlock()
	}()
	sub := append([]byte{0, 1}, func() []byte {
		if m.v5 {
			return []byte{0}
		}
		return nil
	}()...)
	sub = append(sub, mqStr(fmt.Sprintf("nuki/%X/lockAction", m.l.ID))...)
	sub = append(sub, 2)
	m.mu.Lock()
	c.Write(packet(8, 2, sub))
	m.mu.Unlock()
	log.Printf("MQTT-Schloss %X verbunden (MQTT %d)", m.l.ID, level)
	m.publishAll()
	go func() {
		for {
			time.Sleep(10 * time.Second)
			m.mu.Lock()
			if m.conn != c {
				m.mu.Unlock()
				return
			}
			c.Write([]byte{12 << 4, 0})
			m.mu.Unlock()
		}
	}()
	for {
		c.SetReadDeadline(time.Now().Add(60 * time.Second))
		t, f, b, err := readPacket(r)
		if err != nil {
			return err
		}
		switch t {
		case 3:
			qos := (f >> 1) & 3
			tl := int(binary.BigEndian.Uint16(b))
			topic := string(b[2 : 2+tl])
			rest := b[2+tl:]
			var pid uint16
			if qos > 0 {
				pid = binary.BigEndian.Uint16(rest)
				rest = rest[2:]
			}
			if m.v5 {
				n := int(rest[0]) // Laenge der Eigenschaften (< 128)
				rest = rest[1+n:]
			}
			if qos == 1 {
				m.mu.Lock()
				c.Write(packet(4, 0, []byte{byte(pid >> 8), byte(pid)}))
				m.mu.Unlock()
			} else if qos == 2 {
				m.mu.Lock()
				c.Write(packet(5, 0, []byte{byte(pid >> 8), byte(pid)}))
				m.mu.Unlock()
			}
			if strings.HasSuffix(topic, "/lockAction") {
				act, _ := strconv.Atoi(string(rest))
				log.Printf("MQTT-Schloss %X: Aktion %d (QoS %d)", m.l.ID, act, qos)
				p := fmt.Sprintf("nuki/%X/", m.l.ID)
				m.pub(p+"commandResponse", "0", false)
				w.act(m.l, act, "mqtt", 172)
				m.pub(p+"lockActionEvent", fmt.Sprintf("%d,172,0,0,0", act), false)
			}
		case 6: // PUBREL
			m.mu.Lock()
			c.Write(packet(7, 0, b[:2]))
			m.mu.Unlock()
		}
	}
}

// ---------------------------------------------------------------- Matter-Server (WebSocket)

type wsServerConn struct {
	c  net.Conn
	r  *bufio.Reader
	mu sync.Mutex
}

func (s *wsServerConn) write(v any) error {
	b, _ := json.Marshal(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	h := []byte{0x81}
	switch {
	case len(b) < 126:
		h = append(h, byte(len(b)))
	case len(b) < 65536:
		h = append(h, 126, byte(len(b)>>8), byte(len(b)))
	default:
		h = append(h, 127)
		var x [8]byte
		binary.BigEndian.PutUint64(x[:], uint64(len(b)))
		h = append(h, x[:]...)
	}
	_, err := s.c.Write(append(h, b...))
	return err
}

func (s *wsServerConn) read() ([]byte, byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(s.r, h[:]); err != nil {
		return nil, 0, err
	}
	op := h[0] & 15
	n := uint64(h[1] & 0x7f)
	if n == 126 {
		var b [2]byte
		io.ReadFull(s.r, b[:])
		n = uint64(binary.BigEndian.Uint16(b[:]))
	} else if n == 127 {
		var b [8]byte
		io.ReadFull(s.r, b[:])
		n = binary.BigEndian.Uint64(b[:])
	}
	var mask [4]byte
	if h[1]&0x80 != 0 {
		io.ReadFull(s.r, mask[:])
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(s.r, p); err != nil {
		return nil, 0, err
	}
	for i := range p {
		p[i] ^= mask[i%4]
	}
	return p, op, nil
}

type matterSim struct {
	mu    sync.Mutex
	nodes map[int]map[string]any
	conns map[*wsServerConn]bool
}

var ms = &matterSim{conns: map[*wsServerConn]bool{}, nodes: map[int]map[string]any{
	7: {"0/40/1": "Nuki", "0/40/3": "Smart Lock Ultra", "0/40/5": "Haustuer Matter", "0/40/10": "5.0.12", "0/40/15": "SIM0007",
		"1/257/0": 1, "1/257/1": 0, "1/257/2": true, "1/257/3": 1, "1/257/65532": 0x1000 | 0x20, "1/47/12": 170, "1/47/14": 0},
	8: {"0/40/1": "Acme", "0/40/3": "Lampe", "0/40/5": "Licht Flur", "1/6/0": false},
}}

func (m *matterSim) nodeJSON(id int) map[string]any {
	return map[string]any{"node_id": id, "date_commissioned": "2026-11-01T10:00:00", "last_interview": "2026-12-01T10:00:00",
		"interview_version": 6, "available": true, "is_bridge": false, "attributes": m.nodes[id], "attribute_subscriptions": []any{}}
}

func (m *matterSim) set(node int, path string, v any) {
	m.mu.Lock()
	m.nodes[node][path] = v
	var cs []*wsServerConn
	for c := range m.conns {
		cs = append(cs, c)
	}
	m.mu.Unlock()
	for _, c := range cs {
		c.write(map[string]any{"event": "attribute_updated", "data": []any{node, path, v}})
	}
}

func matterHandler(rw http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/door" { // nur Simulator: Tuer oeffnen/schliessen
		v, _ := strconv.Atoi(r.URL.Query().Get("state"))
		ms.set(7, "1/257/3", v)
		rw.WriteHeader(200)
		return
	}
	hj, ok := rw.(http.Hijacker)
	if !ok || r.Header.Get("Upgrade") != "websocket" {
		rw.WriteHeader(400)
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	c, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(h[:]) + "\r\n\r\n")
	brw.Flush()
	s := &wsServerConn{c: c, r: brw.Reader}
	defer c.Close()
	s.write(map[string]any{"fabric_id": 1, "compressed_fabric_id": 1234, "schema_version": 11, "min_supported_schema_version": 9,
		"sdk_version": "2025.7.0", "wifi_credentials_set": false, "thread_credentials_set": true, "bluetooth_enabled": false})
	log.Printf("Matter: Client verbunden")
	defer func() {
		ms.mu.Lock()
		delete(ms.conns, s)
		ms.mu.Unlock()
	}()
	for {
		p, op, err := s.read()
		if err != nil {
			return
		}
		if op == 8 {
			return
		}
		if op == 9 {
			s.mu.Lock()
			c.Write([]byte{0x8A, 0})
			s.mu.Unlock()
			continue
		}
		if op != 1 {
			continue
		}
		var req map[string]any
		json.Unmarshal(p, &req)
		id := req["message_id"]
		args, _ := req["args"].(map[string]any)
		switch req["command"] {
		case "start_listening":
			ms.mu.Lock()
			var nodes []any
			for nid := range ms.nodes {
				nodes = append(nodes, ms.nodeJSON(nid))
			}
			ms.conns[s] = true
			ms.mu.Unlock()
			s.write(map[string]any{"message_id": id, "result": nodes})
		case "device_command":
			node := int(args["node_id"].(float64))
			cmd := fmt.Sprint(args["command_name"])
			log.Printf("Matter: %s an Knoten %d (Endpunkt %v, Cluster %v, timed %v)", cmd, node, args["endpoint_id"], args["cluster_id"], args["timed_request_timeout_ms"])
			if args["timed_request_timeout_ms"] == nil {
				s.write(map[string]any{"message_id": id, "error_code": 0, "details": "Command requires timed interaction"})
				continue
			}
			s.write(map[string]any{"message_id": id, "result": nil})
			go func() {
				time.Sleep(500 * time.Millisecond)
				switch cmd {
				case "LockDoor":
					ms.set(node, "1/257/0", nil)
					time.Sleep(time.Second)
					ms.set(node, "1/257/0", 1)
				case "UnboltDoor":
					ms.set(node, "1/257/0", nil)
					time.Sleep(time.Second)
					ms.set(node, "1/257/0", 2)
				case "UnlockDoor":
					ms.set(node, "1/257/0", 3)
					time.Sleep(2 * time.Second)
					ms.set(node, "1/257/0", 2)
				}
			}()
		default:
			s.write(map[string]any{"message_id": id, "error_code": 1, "details": "unknown command"})
		}
	}
}

// ----------------------------------------------------------------

func main() {
	bridgeAddr := flag.String("bridge", "192.168.178.61:8080", "Adresse der simulierten Bridge")
	discAddr := flag.String("disc", "127.0.0.1:8121", "Adresse der Bridge-Suche")
	webAddr := flag.String("web", "127.0.0.1:8122", "Adresse von Nuki Web")
	matterAddr := flag.String("matter", "127.0.0.1:5580", "Adresse des Matter-Servers")
	mqttAddr := flag.String("mqtt", "127.0.0.1:1883", "MQTT-Broker fuer das simulierte Schloss")
	mqttUser := flag.String("mqttuser", "nuki", "MQTT-Benutzer")
	mqttPass := flag.String("mqttpass", "", "MQTT-Passwort")
	flag.Parse()
	w.bridgeIP, _, _ = strings.Cut(*bridgeAddr, ":")

	w.bridge = []*lock{
		{ID: 0x1A2B3C4D, Type: 4, Name: "Haustuer", State: 1, Mode: 2, Charge: 82, Door: 2, Keypad: true, FW: "3.8.2"},
		{ID: 0x2B3C4D5E, Type: 2, Name: "Hauseingang", State: 1, Mode: 2, FW: "1.9.3", RingTS: "2026-12-01T08:00:00+00:00"},
	}
	w.web = []*lock{
		{ID: 0x3C4D5E6F, Type: 0, Name: "Ferienwohnung 1", State: 1, Mode: 2, Charge: 64, FW: "2.12.4"},
		{ID: 0x4D5E6F70, Type: 4, Name: "Ferienwohnung 2", State: 3, Mode: 2, Charge: 45, Door: 3, Keypad: true, FW: "3.8.2"},
	}
	mqttLocks := []*mqttLock{
		{l: &lock{ID: 0x5E6F7081, Type: 4, Name: "Kellertuer", State: 1, Mode: 2, Charge: 91, Keypad: true, FW: "4.2.1"}},
		{l: &lock{ID: 0x6F708192, Type: 5, Name: "Gartentor", State: 3, Mode: 2, Charge: 55, Door: 2, FW: "5.1.0"}},
	}
	for _, m := range mqttLocks {
		w.mqttLocks = append(w.mqttLocks, m.l)
	}
	w.notify = func(l *lock, src string) {
		switch src {
		case "bridge":
			sendCallbacks(l)
		case "mqtt":
			for _, m := range mqttLocks {
				if m.l == l {
					m.publishState()
				}
			}
		}
	}

	go func() {
		log.Fatal(http.ListenAndServe(*bridgeAddr, http.HandlerFunc(bridgeHandler)))
	}()
	go func() {
		log.Fatal(http.ListenAndServe(*discAddr, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			host, port, _ := strings.Cut(*bridgeAddr, ":")
			p, _ := strconv.Atoi(port)
			jsonReply(rw, 200, map[string]any{"bridges": []any{map[string]any{"bridgeId": 987654, "ip": host, "port": p,
				"dateUpdated": time.Now().UTC().Format(time.RFC3339)}}, "errorCode": 0})
		})))
	}()
	go func() { log.Fatal(http.ListenAndServe(*webAddr, http.HandlerFunc(webHandler))) }()
	go func() { log.Fatal(http.ListenAndServe(*matterAddr, http.HandlerFunc(matterHandler))) }()
	if *mqttPass != "" {
		go mqttLocks[0].run(*mqttAddr, *mqttUser, *mqttPass, false)
		go mqttLocks[1].run(*mqttAddr, *mqttUser, *mqttPass, true)
	}
	log.Printf("Nuki-Simulator: Bridge %s, Suche %s, Web %s, Matter %s, MQTT %s", *bridgeAddr, *discAddr, *webAddr, *matterAddr, *mqttAddr)
	select {}
}

package main

import (
	"bufio"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MQTT fuer Nuki Smart Lock 3.0 Pro / 4. Generation / Ultra / Go:
// eingebauter Broker (MQTT 3.1.1 und 5) oder Anbindung an einen vorhandenen Broker.

const (
	mqConnect     = 1
	mqConnack     = 2
	mqPublish     = 3
	mqPuback      = 4
	mqPubrec      = 5
	mqPubrel      = 6
	mqPubcomp     = 7
	mqSubscribe   = 8
	mqSuback      = 9
	mqUnsubscribe = 10
	mqUnsuback    = 11
	mqPingreq     = 12
	mqPingresp    = 13
	mqDisconnect  = 14
)

// ---------------------------------------------------------------- Pakete lesen und schreiben

type mqPacket struct {
	typ   byte
	flags byte
	body  []byte
}

func readPacket(r *bufio.Reader) (*mqPacket, error) {
	h, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	n, mul := 0, 1
	for i := 0; ; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		n += int(b&0x7f) * mul
		if b&0x80 == 0 {
			break
		}
		mul *= 128
		if i >= 3 {
			return nil, errors.New("ungueltige Paketlaenge")
		}
	}
	if n > 1<<20 {
		return nil, errors.New("Paket zu gross")
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return &mqPacket{typ: h >> 4, flags: h & 0x0f, body: body}, nil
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

func encodePacket(typ, flags byte, body []byte) []byte {
	out := []byte{typ<<4 | flags}
	out = append(out, varint(len(body))...)
	return append(out, body...)
}

func mqStr(s string) []byte {
	b := make([]byte, 2+len(s))
	binary.BigEndian.PutUint16(b, uint16(len(s)))
	copy(b[2:], s)
	return b
}

type mqReader struct {
	b   []byte
	err error
}

func (r *mqReader) u8() byte {
	if len(r.b) < 1 {
		r.err = io.ErrUnexpectedEOF
		return 0
	}
	v := r.b[0]
	r.b = r.b[1:]
	return v
}

func (r *mqReader) u16() int {
	if len(r.b) < 2 {
		r.err = io.ErrUnexpectedEOF
		return 0
	}
	v := int(binary.BigEndian.Uint16(r.b))
	r.b = r.b[2:]
	return v
}

func (r *mqReader) bytes() []byte {
	n := r.u16()
	if r.err != nil || len(r.b) < n {
		r.err = io.ErrUnexpectedEOF
		return nil
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

func (r *mqReader) str() string { return string(r.bytes()) }

func (r *mqReader) varint() int {
	n, mul := 0, 1
	for i := 0; i < 4; i++ {
		b := r.u8()
		if r.err != nil {
			return 0
		}
		n += int(b&0x7f) * mul
		if b&0x80 == 0 {
			return n
		}
		mul *= 128
	}
	r.err = errors.New("ungueltige Zahl")
	return 0
}

// MQTT-5-Eigenschaften ueberspringen
func (r *mqReader) skipProps() {
	n := r.varint()
	if r.err != nil || len(r.b) < n {
		r.err = io.ErrUnexpectedEOF
		return
	}
	r.b = r.b[n:]
}

// Themenfilter mit + und #
func topicMatch(filter, topic string) bool {
	if strings.HasPrefix(topic, "$") && !strings.HasPrefix(filter, "$") {
		return false
	}
	f := strings.Split(filter, "/")
	t := strings.Split(topic, "/")
	for i, p := range f {
		if p == "#" {
			return true
		}
		if i >= len(t) {
			return false
		}
		if p != "+" && p != t[i] {
			return false
		}
	}
	return len(f) == len(t)
}

// ---------------------------------------------------------------- Broker

type mqClient struct {
	id      string
	v5      bool
	conn    net.Conn
	wmu     sync.Mutex
	subs    map[string]byte
	nextPID uint16
	will    *mqMessage
	done    chan struct{}
	once    sync.Once
}

type mqMessage struct {
	topic   string
	payload []byte
	qos     byte
	retain  bool
	expiry  int // Sekunden, 0 = ohne
}

func (c *mqClient) send(b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := c.conn.Write(b)
	return err
}

func (c *mqClient) pid() uint16 {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.nextPID++
	if c.nextPID == 0 {
		c.nextPID = 1
	}
	return c.nextPID
}

func (c *mqClient) close() {
	c.once.Do(func() {
		close(c.done)
		c.conn.Close()
	})
}

func publishBody(msg *mqMessage, qos byte, pid uint16, v5 bool) []byte {
	body := mqStr(msg.topic)
	if qos > 0 {
		body = append(body, byte(pid>>8), byte(pid))
	}
	if v5 {
		if msg.expiry > 0 {
			props := []byte{0x02, 0, 0, 0, 0}
			binary.BigEndian.PutUint32(props[1:], uint32(msg.expiry))
			body = append(body, varint(len(props))...)
			body = append(body, props...)
		} else {
			body = append(body, 0)
		}
	}
	return append(body, msg.payload...)
}

func (c *mqClient) deliver(msg *mqMessage, qos byte, retain bool) {
	var flags byte = qos << 1
	if retain {
		flags |= 1
	}
	var pid uint16
	if qos > 0 {
		pid = c.pid()
	}
	c.send(encodePacket(mqPublish, flags, publishBody(msg, qos, pid, c.v5)))
}

type Broker struct {
	hub      *MQTTHub
	mu       sync.Mutex
	clients  map[string]*mqClient
	retained map[string]*mqMessage
	ln       net.Listener
	err      string
}

func newBroker(h *MQTTHub) *Broker {
	return &Broker{hub: h, clients: map[string]*mqClient{}, retained: map[string]*mqMessage{}}
}

func (b *Broker) Listen(port int) error {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.err = fmt.Sprintf("Port %d ist belegt oder gesperrt (%v)", port, err)
		return err
	}
	b.ln = ln
	b.err = ""
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go b.serve(c)
		}
	}()
	log.Printf("MQTT-Broker lauscht auf Port %d", port)
	return nil
}

func (b *Broker) Close() {
	b.mu.Lock()
	if b.ln != nil {
		b.ln.Close()
		b.ln = nil
	}
	var cs []*mqClient
	for _, c := range b.clients {
		cs = append(cs, c)
	}
	b.mu.Unlock()
	for _, c := range cs {
		c.close()
	}
}

func (b *Broker) State() (bool, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ln != nil, b.err
}

func (b *Broker) Clients() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for id := range b.clients {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (b *Broker) serve(conn net.Conn) {
	r := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	p, err := readPacket(r)
	if err != nil || p.typ != mqConnect {
		conn.Close()
		return
	}
	rd := &mqReader{b: p.body}
	proto := rd.str()
	level := rd.u8()
	flags := rd.u8()
	keep := rd.u16()
	v5 := level == 5
	if v5 {
		rd.skipProps()
	}
	cid := rd.str()
	var will *mqMessage
	if flags&0x04 != 0 {
		if v5 {
			rd.skipProps()
		}
		will = &mqMessage{topic: rd.str(), payload: append([]byte(nil), rd.bytes()...), qos: (flags >> 3) & 3, retain: flags&0x20 != 0}
	}
	var user, pass string
	if flags&0x80 != 0 {
		user = rd.str()
	}
	if flags&0x40 != 0 {
		pass = string(rd.bytes())
	}
	connack := func(code byte) {
		body := []byte{0, code}
		if v5 {
			body = append(body, 0)
		}
		conn.Write(encodePacket(mqConnack, 0, body))
	}
	if rd.err != nil || (proto != "MQTT" && proto != "MQIsdp") || level < 3 || level > 5 {
		connack(map[bool]byte{true: 0x84, false: 1}[v5])
		conn.Close()
		return
	}
	cfg := b.hub.a.cfg.Get().MQTT
	if cfg.User != "" || cfg.Pass != "" {
		okU := subtle.ConstantTimeCompare([]byte(user), []byte(cfg.User)) == 1
		okP := subtle.ConstantTimeCompare([]byte(pass), []byte(cfg.Pass)) == 1
		if !okU || !okP {
			log.Printf("MQTT: Anmeldung von %s (%s) abgelehnt", cid, conn.RemoteAddr())
			connack(map[bool]byte{true: 0x86, false: 4}[v5])
			conn.Close()
			return
		}
	}
	if cid == "" {
		cid = "anon-" + randomPassword(8)
	}
	c := &mqClient{id: cid, v5: v5, conn: conn, subs: map[string]byte{}, will: will, done: make(chan struct{})}
	b.mu.Lock()
	if old := b.clients[cid]; old != nil {
		old.will = nil
		old.close()
	}
	b.clients[cid] = c
	b.mu.Unlock()
	connack(0)
	log.Printf("MQTT: %s verbunden (%s, MQTT %s)", cid, conn.RemoteAddr(), map[bool]string{true: "5", false: "3.1.1"}[v5])

	graceful := false
	defer func() {
		b.mu.Lock()
		if b.clients[cid] == c {
			delete(b.clients, cid)
		}
		b.mu.Unlock()
		c.close()
		if !graceful && c.will != nil {
			b.Publish(c.will, cid)
		}
		log.Printf("MQTT: %s getrennt", cid)
	}()
	inflight2 := map[int]bool{}
	for {
		if keep > 0 {
			conn.SetReadDeadline(time.Now().Add(time.Duration(keep)*1500*time.Millisecond + 5*time.Second))
		} else {
			conn.SetReadDeadline(time.Time{})
		}
		p, err := readPacket(r)
		if err != nil {
			return
		}
		rd := &mqReader{b: p.body}
		switch p.typ {
		case mqPublish:
			qos := (p.flags >> 1) & 3
			retain := p.flags&1 != 0
			topic := rd.str()
			pid := 0
			if qos > 0 {
				pid = rd.u16()
			}
			if v5 {
				rd.skipProps()
			}
			if rd.err != nil || strings.ContainsAny(topic, "+#") {
				return
			}
			msg := &mqMessage{topic: topic, payload: append([]byte(nil), rd.b...), qos: qos, retain: retain}
			switch qos {
			case 1:
				c.send(encodePacket(mqPuback, 0, []byte{byte(pid >> 8), byte(pid)}))
				b.Publish(msg, cid)
			case 2:
				if !inflight2[pid] {
					inflight2[pid] = true
					b.Publish(msg, cid)
				}
				c.send(encodePacket(mqPubrec, 0, []byte{byte(pid >> 8), byte(pid)}))
			default:
				b.Publish(msg, cid)
			}
		case mqPubrel:
			pid := rd.u16()
			delete(inflight2, pid)
			c.send(encodePacket(mqPubcomp, 0, []byte{byte(pid >> 8), byte(pid)}))
		case mqPubrec:
			pid := rd.u16()
			c.send(encodePacket(mqPubrel, 2, []byte{byte(pid >> 8), byte(pid)}))
		case mqPuback, mqPubcomp:
		case mqSubscribe:
			pid := rd.u16()
			if v5 {
				rd.skipProps()
			}
			var codes []byte
			var added []string
			for len(rd.b) > 0 && rd.err == nil {
				f := rd.str()
				opt := rd.u8()
				q := opt & 3
				if q > 2 {
					q = 2
				}
				b.mu.Lock()
				c.subs[f] = q
				b.mu.Unlock()
				codes = append(codes, q)
				if (opt>>4)&3 != 2 {
					added = append(added, f)
				}
			}
			body := []byte{byte(pid >> 8), byte(pid)}
			if v5 {
				body = append(body, 0)
			}
			c.send(encodePacket(mqSuback, 0, append(body, codes...)))
			for _, f := range added {
				b.sendRetained(c, f)
			}
		case mqUnsubscribe:
			pid := rd.u16()
			if v5 {
				rd.skipProps()
			}
			var codes []byte
			for len(rd.b) > 0 && rd.err == nil {
				f := rd.str()
				b.mu.Lock()
				delete(c.subs, f)
				b.mu.Unlock()
				codes = append(codes, 0)
			}
			body := []byte{byte(pid >> 8), byte(pid)}
			if v5 {
				body = append(body, 0)
				body = append(body, codes...)
			}
			c.send(encodePacket(mqUnsuback, 0, body))
		case mqPingreq:
			c.send([]byte{mqPingresp << 4, 0})
		case mqDisconnect:
			graceful = true
			return
		default:
		}
	}
}

func (b *Broker) sendRetained(c *mqClient, filter string) {
	b.mu.Lock()
	var list []*mqMessage
	for t, m := range b.retained {
		if topicMatch(filter, t) {
			list = append(list, m)
		}
	}
	q := c.subs[filter]
	b.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].topic < list[j].topic })
	for _, msg := range list {
		c.deliver(msg, min(q, msg.qos), true)
	}
}

// Nachricht verteilen (from = Absender, wird nicht erneut beliefert bei "no local" nicht beachtet)
func (b *Broker) Publish(msg *mqMessage, from string) {
	if msg.retain {
		b.mu.Lock()
		if len(msg.payload) == 0 {
			delete(b.retained, msg.topic)
		} else {
			cp := *msg
			cp.retain = true
			b.retained[msg.topic] = &cp
		}
		b.mu.Unlock()
	}
	type target struct {
		c *mqClient
		q byte
	}
	var ts []target
	b.mu.Lock()
	for _, c := range b.clients {
		best := -1
		for f, q := range c.subs {
			if topicMatch(f, msg.topic) && int(q) > best {
				best = int(q)
			}
		}
		if best >= 0 {
			ts = append(ts, target{c, min(byte(best), msg.qos)})
		}
	}
	b.mu.Unlock()
	for _, t := range ts {
		t.c.deliver(msg, t.q, false)
	}
	b.hub.onMessage(msg.topic, string(msg.payload))
}

// ---------------------------------------------------------------- Client fuer einen vorhandenen Broker (MQTT 3.1.1)

type ExtClient struct {
	hub  *MQTTHub
	mu   sync.Mutex
	conn net.Conn
	pid  uint16
	err  string
	ok   bool
	stop chan struct{}
}

func (e *ExtClient) run(host, user, pass string, stop chan struct{}) {
	if !strings.Contains(host, ":") {
		host += ":1883"
	}
	for {
		err := e.session(host, user, pass, stop)
		e.mu.Lock()
		e.ok = false
		if err != nil {
			e.err = err.Error()
		}
		e.mu.Unlock()
		select {
		case <-stop:
			return
		case <-time.After(15 * time.Second):
		}
	}
}

func (e *ExtClient) session(host, user, pass string, stop chan struct{}) error {
	conn, err := net.DialTimeout("tcp", host, 8*time.Second)
	if err != nil {
		return fmt.Errorf("Broker %s nicht erreichbar", host)
	}
	defer conn.Close()
	var flags byte = 0x02
	body := append(mqStr("MQTT"), 4)
	payload := mqStr("ccu-nuki-bridge-" + randomPassword(6))
	if user != "" {
		flags |= 0x80
		payload = append(payload, mqStr(user)...)
	}
	if pass != "" {
		flags |= 0x40
		payload = append(payload, mqStr(pass)...)
	}
	body = append(body, flags, 0, 60)
	conn.Write(encodePacket(mqConnect, 0, append(body, payload...)))
	r := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	p, err := readPacket(r)
	if err != nil || p.typ != mqConnack || len(p.body) < 2 {
		return errors.New("Broker antwortet nicht")
	}
	if p.body[1] != 0 {
		return fmt.Errorf("Broker lehnt die Anmeldung ab (Code %d)", p.body[1])
	}
	e.mu.Lock()
	e.conn, e.ok, e.err = conn, true, ""
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.conn = nil
		e.mu.Unlock()
	}()
	e.write(encodePacket(mqSubscribe, 2, append([]byte{0, 1}, append(mqStr("nuki/#"), 1)...)))
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				conn.Close()
				return
			case <-t.C:
				if e.write([]byte{mqPingreq << 4, 0}) != nil {
					return
				}
			}
		}
	}()
	for {
		conn.SetReadDeadline(time.Now().Add(100 * time.Second))
		p, err := readPacket(r)
		if err != nil {
			return errors.New("Verbindung zum Broker getrennt")
		}
		rd := &mqReader{b: p.body}
		switch p.typ {
		case mqPublish:
			qos := (p.flags >> 1) & 3
			topic := rd.str()
			pid := 0
			if qos > 0 {
				pid = rd.u16()
			}
			if qos == 1 {
				e.write(encodePacket(mqPuback, 0, []byte{byte(pid >> 8), byte(pid)}))
			} else if qos == 2 {
				e.write(encodePacket(mqPubrec, 0, []byte{byte(pid >> 8), byte(pid)}))
			}
			e.hub.onMessage(topic, string(rd.b))
		case mqPubrel:
			pid := rd.u16()
			e.write(encodePacket(mqPubcomp, 0, []byte{byte(pid >> 8), byte(pid)}))
		case mqPubrec:
			pid := rd.u16()
			e.write(encodePacket(mqPubrel, 2, []byte{byte(pid >> 8), byte(pid)}))
		}
	}
}

func (e *ExtClient) write(b []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.conn == nil {
		return errors.New("nicht mit dem Broker verbunden")
	}
	e.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := e.conn.Write(b)
	return err
}

func (e *ExtClient) publish(msg *mqMessage) error {
	e.mu.Lock()
	e.pid++
	if e.pid == 0 {
		e.pid = 1
	}
	pid := e.pid
	e.mu.Unlock()
	var flags byte = msg.qos << 1
	if msg.retain {
		flags |= 1
	}
	return e.write(encodePacket(mqPublish, flags, publishBody(msg, msg.qos, pid, false)))
}

// ---------------------------------------------------------------- Nuki-Themen auswerten

type nukiTopicState struct {
	values   map[string]string
	lastSeen time.Time
}

type MQTTHub struct {
	a      *App
	life   sync.Mutex // Start/Neustart
	mu     sync.Mutex
	broker *Broker
	ext    *ExtClient
	nukis  map[string]*nukiTopicState
	errMsg string
}

func newMQTTHub(a *App) *MQTTHub { return &MQTTHub{a: a, nukis: map[string]*nukiTopicState{}} }

func (h *MQTTHub) Start() {
	h.life.Lock()
	defer h.life.Unlock()
	h.start()
}

func (h *MQTTHub) start() {
	cfg := h.a.cfg.Get().MQTT
	if !cfg.Enabled {
		return
	}
	if cfg.External && cfg.ExtHost != "" {
		e := &ExtClient{hub: h, stop: make(chan struct{})}
		h.mu.Lock()
		h.ext = e
		h.mu.Unlock()
		go e.run(cfg.ExtHost, cfg.ExtUser, cfg.ExtPass, e.stop)
		return
	}
	br := newBroker(h)
	if err := br.Listen(cfg.Port); err != nil {
		log.Printf("MQTT-Broker: %v", err)
	}
	h.mu.Lock()
	h.broker = br
	h.mu.Unlock()
}

// Nach Aenderung der Einstellungen neu starten
func (h *MQTTHub) Restart() {
	h.life.Lock()
	defer h.life.Unlock()
	h.mu.Lock()
	br, ext := h.broker, h.ext
	h.broker, h.ext = nil, nil
	h.mu.Unlock()
	if br != nil {
		br.Close()
	}
	if ext != nil {
		close(ext.stop)
		ext.mu.Lock()
		if ext.conn != nil {
			ext.conn.Close()
		}
		ext.mu.Unlock()
	}
	h.start()
}

func (h *MQTTHub) onMessage(topic, payload string) {
	parts := strings.Split(topic, "/")
	if len(parts) != 3 || parts[0] != "nuki" {
		return
	}
	id := strings.ToUpper(parts[1])
	name := parts[2]
	h.mu.Lock()
	ns := h.nukis[id]
	if ns == nil {
		ns = &nukiTopicState{values: map[string]string{}}
		h.nukis[id] = ns
	}
	ns.values[name] = payload
	ns.lastSeen = time.Now()
	vals := map[string]string{}
	for k, v := range ns.values {
		vals[k] = v
	}
	h.mu.Unlock()
	d := h.a.cfg.Find(id)
	if d == nil || d.Source != "mqtt" {
		return
	}
	switch name {
	case "connected":
		if payload == "false" {
			h.a.setOnline(d, false, "Schloss hat die MQTT-Verbindung getrennt")
		} else {
			h.a.seen(d)
		}
		return
	case "firmware":
		h.a.setFW(d, payload)
		return
	case "commandResponse":
		if payload != "0" {
			log.Printf("%s: Befehl mit Fehlercode %s abgelehnt", d.Name, payload)
		}
		return
	case "lockActionEvent":
		f := strings.Split(payload, ",")
		at := func(i int) *int {
			if i < len(f) {
				return numPtr(f[i])
			}
			return nil
		}
		h.a.Apply(d, NukiState{LastAction: at(0), Trigger: at(1), AuthID: at(2), CodeID: at(3)})
		return
	}
	h.a.Apply(d, stateFromTopics(vals))
}

func stateFromTopics(v map[string]string) NukiState {
	get := func(k string) any {
		if s, ok := v[k]; ok {
			return s
		}
		return nil
	}
	return NukiState{State: numPtr(get("state")), Mode: numPtr(get("mode")), BatteryCritical: boolPtr(get("batteryCritical")),
		BatteryCharge: numPtr(get("batteryChargeState")), Charging: boolPtr(get("batteryCharging")),
		KeypadCritical: boolPtr(get("keypadBatteryCritical")), DoorCritical: boolPtr(get("doorsensorBatteryCritical")),
		DoorState: numPtr(get("doorsensorState")), RingTS: v["ringactionTimestamp"]}
}

func (h *MQTTHub) Replay(d *Device) {
	h.mu.Lock()
	ns := h.nukis[strings.ToUpper(d.ID)]
	var vals map[string]string
	if ns != nil {
		vals = map[string]string{}
		for k, v := range ns.values {
			vals[k] = v
		}
	}
	h.mu.Unlock()
	if vals == nil {
		return
	}
	if fw := vals["firmware"]; fw != "" {
		h.a.setFW(d, fw)
	}
	if vals["connected"] == "false" {
		h.a.setOnline(d, false, "Schloss nicht mit MQTT verbunden")
		return
	}
	h.a.Apply(d, stateFromTopics(vals))
}

func (h *MQTTHub) Action(d *Device, act int) error {
	if act < 1 || act > 6 {
		return errors.New("Aktion wird per MQTT nicht unterstuetzt")
	}
	msg := &mqMessage{topic: "nuki/" + strings.ToUpper(d.ID) + "/lockAction", payload: []byte(strconv.Itoa(act)), qos: 2, expiry: 10}
	h.mu.Lock()
	br, ext := h.broker, h.ext
	h.mu.Unlock()
	switch {
	case br != nil:
		found := false
		br.mu.Lock()
		for _, c := range br.clients {
			for f := range c.subs {
				if topicMatch(f, msg.topic) {
					found = true
				}
			}
		}
		br.mu.Unlock()
		if !found {
			return errors.New("Das Schloss ist nicht mit dem MQTT-Broker verbunden oder \"Sperren erlauben\" ist in der Nuki-App aus")
		}
		br.Publish(msg, "")
		return nil
	case ext != nil:
		return ext.publish(msg)
	}
	return errors.New("MQTT ist nicht aktiviert")
}

func (h *MQTTHub) Found() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []map[string]any{}
	for id, ns := range h.nukis {
		d := h.a.cfg.Find(id)
		t, _ := strconv.Atoi(ns.values["deviceType"])
		out = append(out, map[string]any{"source": "mqtt", "id": id, "name": ns.values["name"], "type": t,
			"connected": ns.values["connected"] != "false", "added": d != nil, "addedSource": sourceOf(d)})
	}
	sort.Slice(out, func(i, j int) bool { return asString(out[i]["id"]) < asString(out[j]["id"]) })
	return out
}

func (h *MQTTHub) Status() map[string]any {
	cfg := h.a.cfg.Get().MQTT
	h.mu.Lock()
	s := map[string]any{"enabled": cfg.Enabled, "port": cfg.Port, "user": cfg.User, "pass": cfg.Pass, "external": cfg.External,
		"extHost": cfg.ExtHost, "extUser": cfg.ExtUser, "hasExtPass": cfg.ExtPass != ""}
	br, ext := h.broker, h.ext
	h.mu.Unlock()
	if br != nil {
		s["running"], s["error"] = br.State()
		s["clients"] = br.Clients()
	}
	if ext != nil {
		ext.mu.Lock()
		s["running"] = ext.ok
		s["error"] = ext.err
		ext.mu.Unlock()
	}
	return s
}

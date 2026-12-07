package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Nuki Bridge HTTP-API: Abfrage per /list, sofortige Rueckmeldungen per Callback, Aktionen per /lockAction

type bridgeLive struct {
	mu      sync.Mutex // die Bridge bearbeitet nur eine Anfrage gleichzeitig
	online  bool
	err     string
	lastOK  time.Time
	plain   bool // Bridge akzeptiert nur das einfache Token
	devices []map[string]any
	info    map[string]any
	cbErr   string
	cbOK    bool
	pollNow chan struct{}
	stop    chan struct{}
	stateMu sync.Mutex
}

type BridgeAPI struct {
	a     *App
	mu    sync.Mutex
	live  map[string]*bridgeLive
	cbSrv *http.Server
	disc  []map[string]any
	discT time.Time
}

func newBridgeAPI(a *App) *BridgeAPI { return &BridgeAPI{a: a, live: map[string]*bridgeLive{}} }

func (b *BridgeAPI) L(id string) *bridgeLive {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.live[id]
	if l == nil {
		l = &bridgeLive{pollNow: make(chan struct{}, 1)}
		b.live[id] = l
	}
	return l
}

var bridgeHTTP = &http.Client{Timeout: 35 * time.Second}

func rnd16() uint16 {
	var b [2]byte
	rand.Read(b[:])
	return binary.BigEndian.Uint16(b[:])
}

func randomPassword(n int) string {
	const chars = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	rand.Read(b)
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b)
}

// Anfrage an die Bridge (Token gehasht, notfalls einfach)
func (b *BridgeAPI) call(nb *NukiBridge, path string, q url.Values, out any) error {
	l := b.L(nb.ID)
	l.mu.Lock()
	defer l.mu.Unlock()
	try := func(plain bool) (int, []byte, error) {
		qq := url.Values{}
		for k, v := range q {
			qq[k] = v
		}
		if nb.Token != "" {
			if plain {
				qq.Set("token", nb.Token)
			} else {
				ts := time.Now().UTC().Format("2006-01-02T15:04:05Z")
				rnr := strconv.Itoa(int(rnd16()))
				h := sha256.Sum256([]byte(ts + "," + rnr + "," + nb.Token))
				qq.Set("ts", ts)
				qq.Set("rnr", rnr)
				qq.Set("hash", hex.EncodeToString(h[:]))
			}
		}
		resp, err := bridgeHTTP.Get("http://" + nb.Addr() + path + "?" + qq.Encode())
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return resp.StatusCode, raw, nil
	}
	var code int
	var raw []byte
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		code, raw, err = try(l.plain)
		if err == nil && code == 401 && !l.plain {
			code, raw, err = try(true)
			if err == nil && code == 200 {
				l.plain = true
			}
		}
		if err == nil && code == 503 && attempt < 2 {
			time.Sleep(time.Duration(2+attempt*3) * time.Second)
			continue
		}
		break
	}
	if err != nil {
		return fmt.Errorf("Bridge nicht erreichbar (%v)", err)
	}
	switch code {
	case 200:
	case 401:
		return errors.New("Token falsch")
	case 403:
		return errors.New("API der Bridge ist deaktiviert")
	case 404:
		return errors.New("Geraet an der Bridge unbekannt")
	case 503:
		return errors.New("Bridge beschaeftigt oder Geraet nicht erreichbar")
	default:
		return fmt.Errorf("Bridge antwortet mit HTTP %d", code)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return errors.New("unerwartete Antwort der Bridge")
		}
	}
	return nil
}

func (b *BridgeAPI) Start() {
	b.startCallbackServer()
	for _, nb := range b.a.cfg.BridgeList() {
		b.startBridge(nb)
	}
}

func (b *BridgeAPI) startBridge(nb *NukiBridge) {
	l := b.L(nb.ID)
	b.mu.Lock()
	if l.stop != nil {
		close(l.stop)
	}
	l.stop = make(chan struct{})
	stop := l.stop
	b.mu.Unlock()
	go b.loop(nb.ID, stop)
}

func (b *BridgeAPI) stopBridge(id string) {
	l := b.L(id)
	b.mu.Lock()
	if l.stop != nil {
		close(l.stop)
		l.stop = nil
	}
	b.mu.Unlock()
}

func (b *BridgeAPI) Poll(id string) {
	select {
	case b.L(id).pollNow <- struct{}{}:
	default:
	}
}

func (b *BridgeAPI) loop(id string, stop chan struct{}) {
	l := b.L(id)
	lastCB := time.Time{}
	for {
		nb := b.a.cfg.FindBridge(id)
		if nb == nil {
			return
		}
		var list []map[string]any
		err := b.call(nb, "/list", nil, &list)
		l.stateMu.Lock()
		if err != nil {
			l.online = false
			l.err = err.Error()
		} else {
			l.online = true
			l.err = ""
			l.lastOK = time.Now()
			l.devices = list
		}
		l.stateMu.Unlock()
		if err != nil {
			for _, d := range b.a.cfg.List() {
				if d.Source == "bridge" && d.BridgeID == id {
					b.a.setOnline(d, false, err.Error())
				}
			}
		} else {
			for _, item := range list {
				b.handle(id, item, m(item["lastKnownState"]))
			}
			if time.Since(lastCB) > 15*time.Minute {
				if b.ensureCallback(nb) == nil {
					lastCB = time.Now()
				}
			}
		}
		wait := time.Duration(b.a.cfg.Get().BridgePoll) * time.Second
		if err != nil {
			wait = 30 * time.Second
		}
		select {
		case <-stop:
			return
		case <-l.pollNow:
		case <-time.After(wait):
		}
	}
}

func m(v any) map[string]any {
	if x, ok := v.(map[string]any); ok {
		return x
	}
	return map[string]any{}
}

func arr(v any) []any {
	if x, ok := v.([]any); ok {
		return x
	}
	return nil
}

func hexID(v any) string {
	return fmt.Sprintf("%08X", int64(asFloat(v)))
}

// Zustand aus /list oder Callback
func (b *BridgeAPI) handle(bridgeID string, item, st map[string]any) {
	id := hexID(item["nukiId"])
	d := b.a.cfg.Find(id)
	if d == nil || d.Source != "bridge" || d.BridgeID != bridgeID {
		return
	}
	if len(st) == 0 {
		st = item
	}
	ns := NukiState{State: numPtr(st["state"]), Mode: numPtr(st["mode"]), BatteryCritical: boolPtr(st["batteryCritical"]),
		BatteryCharge: numPtr(st["batteryChargeState"]), Charging: boolPtr(st["batteryCharging"]),
		KeypadCritical: boolPtr(st["keypadBatteryCritical"]), DoorCritical: boolPtr(st["doorsensorBatteryCritical"]),
		DoorState: numPtr(st["doorsensorState"]), RingTS: asString(st["ringactionTimestamp"]), Ring: boolPtr(st["ringactionState"])}
	if fw := asString(item["firmwareVersion"]); fw != "" {
		b.a.setFW(d, fw)
	}
	b.a.Apply(d, ns)
}

func (b *BridgeAPI) Action(d *Device, act int) error {
	nb := b.a.cfg.FindBridge(d.BridgeID)
	if nb == nil {
		return errors.New("Bridge nicht mehr vorhanden")
	}
	if act > 5 {
		act = 2 // "voll verriegeln" kennt die Bridge-API nicht
	}
	q := url.Values{"nukiId": {strconv.FormatInt(d.NukiID(), 10)}, "deviceType": {strconv.Itoa(d.Type)},
		"action": {strconv.Itoa(act)}, "nowait": {"1"}}
	var r map[string]any
	if err := b.call(nb, "/lockAction", q, &r); err != nil {
		return err
	}
	if r["success"] == false {
		return errors.New("Bridge meldet: Aktion fehlgeschlagen")
	}
	go func() {
		time.Sleep(8 * time.Second)
		b.Poll(nb.ID)
	}()
	return nil
}

// ---------------------------------------------------------------- Rueckmeldungen der Bridge (Callback)

func (b *BridgeAPI) startCallbackServer() {
	port := b.a.cfg.Get().CallbackPort
	mux := http.NewServeMux()
	mux.HandleFunc("/nuki/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/nuki/")
		var item map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&item); err != nil {
			w.WriteHeader(400)
			return
		}
		if b.a.cfg.FindBridge(id) == nil {
			w.WriteHeader(404)
			return
		}
		l := b.L(id)
		l.stateMu.Lock()
		l.cbOK = true
		l.stateMu.Unlock()
		b.handle(id, item, nil)
		w.WriteHeader(200)
	})
	b.cbSrv = &http.Server{Addr: fmt.Sprintf(":%d", port), Handler: mux, ReadTimeout: 10 * time.Second}
	go func() {
		if err := b.cbSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("Callback-Port %d: %v", port, err)
		}
	}()
}

// eigene Adresse aus Sicht der Bridge
func localIPFor(host string) string {
	c, err := net.Dial("udp", net.JoinHostPort(host, "80"))
	if err != nil {
		return ""
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

func (b *BridgeAPI) callbackURL(nb *NukiBridge) string {
	ip := localIPFor(nb.Host)
	if ip == "" {
		return ""
	}
	return fmt.Sprintf("http://%s:%d/nuki/%s", ip, b.a.cfg.Get().CallbackPort, url.PathEscape(nb.ID))
}

func (b *BridgeAPI) ensureCallback(nb *NukiBridge) error {
	l := b.L(nb.ID)
	setErr := func(e string) {
		l.stateMu.Lock()
		l.cbErr = e
		l.stateMu.Unlock()
	}
	want := b.callbackURL(nb)
	if want == "" {
		setErr("eigene Adresse nicht ermittelbar")
		return errors.New("keine Adresse")
	}
	var list struct {
		Callbacks []struct {
			ID  int    `json:"id"`
			URL string `json:"url"`
		} `json:"callbacks"`
	}
	if err := b.call(nb, "/callback/list", nil, &list); err != nil {
		setErr(err.Error())
		return err
	}
	for _, c := range list.Callbacks {
		if c.URL == want {
			setErr("")
			return nil
		}
	}
	// veraltete Eintraege dieser Bridge (andere IP der Zentrale) entfernen
	for _, c := range list.Callbacks {
		if strings.HasSuffix(c.URL, "/nuki/"+url.PathEscape(nb.ID)) {
			b.call(nb, "/callback/remove", url.Values{"id": {strconv.Itoa(c.ID)}}, nil)
			list.Callbacks = nil
		}
	}
	if len(list.Callbacks) >= 3 {
		setErr("Die Bridge hat schon 3 Rueckmelde-Adressen (Maximum). Bitte eine davon entfernen.")
		return errors.New("voll")
	}
	var r map[string]any
	if err := b.call(nb, "/callback/add", url.Values{"url": {want}}, &r); err != nil {
		setErr(err.Error())
		return err
	}
	if r["success"] == false {
		setErr(asString(r["message"]))
		return errors.New(asString(r["message"]))
	}
	setErr("")
	log.Printf("Rueckmeldung an %s eingerichtet: %s", nb.Host, want)
	return nil
}

func (b *BridgeAPI) removeCallback(nb *NukiBridge) {
	var list struct {
		Callbacks []struct {
			ID  int    `json:"id"`
			URL string `json:"url"`
		} `json:"callbacks"`
	}
	if b.call(nb, "/callback/list", nil, &list) != nil {
		return
	}
	for _, c := range list.Callbacks {
		if strings.HasSuffix(c.URL, "/nuki/"+url.PathEscape(nb.ID)) {
			b.call(nb, "/callback/remove", url.Values{"id": {strconv.Itoa(c.ID)}}, nil)
		}
	}
}

// ---------------------------------------------------------------- Bridge finden, Token anfordern, hinzufuegen

func (b *BridgeAPI) Discover() ([]map[string]any, error) {
	b.mu.Lock()
	if time.Since(b.discT) < 20*time.Second && b.disc != nil {
		d := b.disc
		b.mu.Unlock()
		return d, nil
	}
	b.mu.Unlock()
	cl := &http.Client{Timeout: 10 * time.Second}
	resp, err := cl.Get(discoverURL)
	if err != nil {
		return nil, fmt.Errorf("Nuki-Server nicht erreichbar (%v)", err)
	}
	defer resp.Body.Close()
	var r struct {
		Bridges []map[string]any `json:"bridges"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, errors.New("unerwartete Antwort der Bridge-Suche")
	}
	out := []map[string]any{}
	for _, x := range r.Bridges {
		ip := asString(x["ip"])
		if ip == "" || ip == "0.0.0.0" {
			continue
		}
		id := asString(x["bridgeId"])
		if id == "" {
			id = fmt.Sprint(int64(asFloat(x["bridgeId"])))
		}
		out = append(out, map[string]any{"id": id, "host": ip, "port": int(asFloat(x["port"])), "added": b.a.cfg.FindBridge(id) != nil})
	}
	sort.Slice(out, func(i, j int) bool { return asString(out[i]["host"]) < asString(out[j]["host"]) })
	b.mu.Lock()
	b.disc, b.discT = out, time.Now()
	b.mu.Unlock()
	return out, nil
}

var discoverURL = "https://api.nuki.io/discover/bridges"

// Token per Knopfdruck an der Bridge anfordern (die Bridge wartet bis zu 30 Sekunden)
func (b *BridgeAPI) Auth(host string, port int) (string, error) {
	cl := &http.Client{Timeout: 40 * time.Second}
	resp, err := cl.Get(fmt.Sprintf("http://%s:%d/auth", host, port))
	if err != nil {
		return "", fmt.Errorf("Bridge nicht erreichbar (%v)", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 403 {
		return "", errors.New("Die HTTP-API der Bridge ist nicht aktiviert (Nuki-App: Bridge > Entwicklermodus/HTTP-API)")
	}
	var r struct {
		Token   string `json:"token"`
		Success bool   `json:"success"`
	}
	json.NewDecoder(resp.Body).Decode(&r)
	if !r.Success || r.Token == "" {
		return "", errors.New("Kein Knopfdruck an der Bridge erkannt – bitte erneut versuchen")
	}
	return r.Token, nil
}

func (b *BridgeAPI) AddBridge(id, host string, port int, token string) (*NukiBridge, error) {
	if port == 0 {
		port = 8080
	}
	if id == "" {
		id = host
	}
	nb := &NukiBridge{ID: id, Host: host, Port: port, Token: token}
	var info map[string]any
	if err := b.call(nb, "/info", nil, &info); err != nil {
		return nil, err
	}
	if sid := asString(m(info["ids"])["serverId"]); sid != "" && id == host {
		nb.ID = sid
	}
	if old := b.a.cfg.FindBridge(nb.ID); old != nil {
		nb.Name = old.Name
	}
	l := b.L(nb.ID)
	l.stateMu.Lock()
	l.info = info
	l.stateMu.Unlock()
	b.a.cfg.PutBridge(nb)
	b.startBridge(nb)
	return nb, nil
}

func (b *BridgeAPI) RemoveBridge(id string) {
	nb := b.a.cfg.FindBridge(id)
	if nb == nil {
		return
	}
	b.stopBridge(id)
	go b.removeCallback(nb)
	for _, d := range b.a.cfg.List() {
		if d.Source == "bridge" && d.BridgeID == id {
			b.a.RemoveDevice(d.ID, true)
		}
	}
	b.a.cfg.RemoveBridge(id)
}

// Geraete einer Bridge (fuer die Oberflaeche)
func (b *BridgeAPI) Found() []map[string]any {
	out := []map[string]any{}
	for _, nb := range b.a.cfg.BridgeList() {
		l := b.L(nb.ID)
		l.stateMu.Lock()
		for _, it := range l.devices {
			id := hexID(it["nukiId"])
			d := b.a.cfg.Find(id)
			out = append(out, map[string]any{"source": "bridge", "bridgeId": nb.ID, "id": id, "name": asString(it["name"]),
				"type": int(asFloat(it["deviceType"])), "added": d != nil, "addedSource": map[bool]string{true: sourceOf(d)}[d != nil]})
		}
		l.stateMu.Unlock()
	}
	return out
}

func sourceOf(d *Device) string {
	if d == nil {
		return ""
	}
	return d.Source
}

func (b *BridgeAPI) Status() []map[string]any {
	out := []map[string]any{}
	for _, nb := range b.a.cfg.BridgeList() {
		l := b.L(nb.ID)
		l.stateMu.Lock()
		e := map[string]any{"id": nb.ID, "host": nb.Host, "port": nb.Port, "online": l.online, "error": l.err,
			"callbackError": l.cbErr, "callbackSeen": l.cbOK, "devices": len(l.devices)}
		if !l.lastOK.IsZero() {
			e["lastOk"] = l.lastOK.Unix()
		}
		if v := m(l.info["versions"]); len(v) > 0 {
			e["firmware"] = asString(v["firmwareVersion"])
		}
		l.stateMu.Unlock()
		out = append(out, e)
	}
	return out
}

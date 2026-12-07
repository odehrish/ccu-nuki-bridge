package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Nuki Web API (Cloud): Abfrage aller Geraete des Kontos, Aktionen per POST /smartlock/{id}/action

var webBase = "https://api.nuki.io"

type WebAPI struct {
	a       *App
	mu      sync.Mutex
	locks   []map[string]any
	err     string
	ok      time.Time
	pollNow chan struct{}
}

func newWebAPI(a *App) *WebAPI { return &WebAPI{a: a, pollNow: make(chan struct{}, 1)} }

var webHTTP = &http.Client{Timeout: 20 * time.Second}

func (w *WebAPI) req(method, path string, body any, out any) error {
	token := w.a.cfg.Get().WebToken
	if token == "" {
		return errors.New("Nuki Web ist nicht eingerichtet")
	}
	var rd io.Reader
	if body != nil {
		bb, _ := json.Marshal(body)
		rd = bytes.NewReader(bb)
	}
	req, _ := http.NewRequest(method, webBase+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := webHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("Nuki Web nicht erreichbar (%v)", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return errors.New("Nuki Web: API-Token ungueltig oder ohne Berechtigung")
	case resp.StatusCode == 429:
		return errors.New("Nuki Web: zu viele Anfragen")
	case resp.StatusCode >= 300:
		var e struct {
			DetailMessage string `json:"detailMessage"`
		}
		json.Unmarshal(raw, &e)
		if e.DetailMessage != "" {
			return fmt.Errorf("Nuki Web: %s", e.DetailMessage)
		}
		return fmt.Errorf("Nuki Web antwortet mit HTTP %d", resp.StatusCode)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return errors.New("Nuki Web: unerwartete Antwort")
		}
	}
	return nil
}

func (w *WebAPI) Start() { go w.loop() }

func (w *WebAPI) Poll() {
	select {
	case w.pollNow <- struct{}{}:
	default:
	}
}

// Nuki-ID und Geraetetyp aus der smartlockId (Typ in den oberen 32 Bit)
func webIDs(x map[string]any) (string, int) {
	sid := int64(asFloat(x["smartlockId"]))
	t := int(asFloat(x["type"]))
	if _, ok := x["type"]; !ok {
		t = int(sid >> 32)
	}
	return fmt.Sprintf("%08X", sid&0xFFFFFFFF), t
}

func (w *WebAPI) loop() {
	for {
		s := w.a.cfg.Get()
		wait := time.Duration(s.WebPollSec) * time.Second
		if s.WebToken != "" {
			var list []map[string]any
			err := w.req("GET", "/smartlock", nil, &list)
			w.mu.Lock()
			if err != nil {
				w.err = err.Error()
			} else {
				w.err = ""
				w.ok = time.Now()
				w.locks = list
			}
			w.mu.Unlock()
			if err != nil {
				log.Printf("%v", err)
				for _, d := range w.a.cfg.List() {
					if d.Source == "web" {
						w.a.setOnline(d, false, err.Error())
					}
				}
				wait = 2 * time.Minute
			} else {
				for _, x := range list {
					w.apply(x)
				}
			}
		}
		select {
		case <-w.pollNow:
		case <-time.After(wait):
		}
	}
}

func (w *WebAPI) apply(x map[string]any) {
	id, _ := webIDs(x)
	d := w.a.cfg.Find(id)
	if d == nil || d.Source != "web" {
		return
	}
	st := m(x["state"])
	ns := NukiState{State: numPtr(st["state"]), Mode: numPtr(st["mode"]), BatteryCritical: boolPtr(st["batteryCritical"]),
		BatteryCharge: numPtr(st["batteryCharge"]), Charging: boolPtr(st["batteryCharging"]),
		KeypadCritical: boolPtr(st["keypadBatteryCritical"]), DoorCritical: boolPtr(st["doorsensorBatteryCritical"]),
		DoorState: numPtr(st["doorState"]), LastAction: numPtr(st["lastAction"]), Trigger: numPtr(st["trigger"])}
	// Nuki Web meldet den Keypad-Akku immer; ein Keypad gibt es nur, wenn es gekoppelt ist
	if cfg := m(x["config"]); len(cfg) > 0 && cfg["keypadPaired"] != true && cfg["keypad2Paired"] != true {
		ns.KeypadCritical = nil
		if d.Keypad {
			nd := *d
			nd.Keypad = false
			w.a.cfg.Put(&nd)
			w.a.cfg.Save()
			w.a.hm.AnnounceDevice(&nd)
			d = &nd
		}
	} else if len(cfg) == 0 && (ns.KeypadCritical == nil || !*ns.KeypadCritical) && !d.Keypad {
		ns.KeypadCritical = nil
	}
	if fw := x["firmwareVersion"]; fw != nil {
		w.a.setFW(d, fwString(fw))
	}
	if asFloat(x["serverState"]) != 0 {
		w.a.setOnline(d, false, "Nuki Web: Geraet nicht mit dem Server verbunden")
		return
	}
	w.a.Apply(d, ns)
}

// Firmware als Zahl (z. B. 197895 = 3.5.7) in lesbare Form bringen
func fwString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	n := int(asFloat(v))
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d", n>>16&0xFF, n>>8&0xFF, n&0xFF)
}

func (w *WebAPI) Action(d *Device, act int) error {
	if d.WebID == 0 {
		return errors.New("Nuki-Web-ID fehlt")
	}
	body := map[string]any{"action": act}
	if act == 6 {
		body = map[string]any{"action": 2, "option": 4}
	}
	if err := w.req("POST", fmt.Sprintf("/smartlock/%d/action", d.WebID), body, nil); err != nil {
		return err
	}
	go func() {
		for _, s := range []int{5, 10} {
			time.Sleep(time.Duration(s) * time.Second)
			w.Poll()
		}
	}()
	return nil
}

func (w *WebAPI) Found() []map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := []map[string]any{}
	for _, x := range w.locks {
		id, t := webIDs(x)
		if t == 1 { // Nuki Box
			continue
		}
		d := w.a.cfg.Find(id)
		out = append(out, map[string]any{"source": "web", "id": id, "webId": int64(asFloat(x["smartlockId"])), "name": asString(x["name"]),
			"type": t, "added": d != nil, "addedSource": sourceOf(d)})
	}
	return out
}

func (w *WebAPI) Status() map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := map[string]any{"configured": w.a.cfg.Get().WebToken != "", "error": w.err, "devices": len(w.locks)}
	if !w.ok.IsZero() {
		s["lastOk"] = w.ok.Unix()
	}
	return s
}

// Pruefen und Geraete laden (nach Eingabe des Tokens)
func (w *WebAPI) Check() error {
	var list []map[string]any
	if err := w.req("GET", "/smartlock", nil, &list); err != nil {
		return err
	}
	w.mu.Lock()
	w.locks, w.err, w.ok = list, "", time.Now()
	w.mu.Unlock()
	return nil
}

func typeName(t int) string {
	switch t {
	case 0:
		return "Smart Lock"
	case 2:
		return "Opener"
	case 3:
		return "Smart Door"
	case 4:
		return "Smart Lock 3.0/4. Gen"
	case 5:
		return "Smart Lock Ultra/Go/Pro"
	}
	return strings.TrimSpace(fmt.Sprintf("Nuki %d", t))
}

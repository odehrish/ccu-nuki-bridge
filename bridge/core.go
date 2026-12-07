package main

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// Laufzeitzustand eines Geraets
type Live struct {
	mu       sync.Mutex
	online   bool
	err      string
	lastSeen time.Time
	fw       string
	ringTS   string
}

func (l *Live) state() (bool, string, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.online, l.err, l.lastSeen
}

type App struct {
	cfg    *Config
	hm     *HM
	mu     sync.Mutex
	live   map[string]*Live
	bridge *BridgeAPI
	web    *WebAPI
	mqtt   *MQTTHub
	matter *MatterClient
}

func newApp(cfg *Config) *App {
	a := &App{cfg: cfg, live: map[string]*Live{}}
	a.hm = newHM(a)
	a.bridge = newBridgeAPI(a)
	a.web = newWebAPI(a)
	a.mqtt = newMQTTHub(a)
	a.matter = newMatterClient(a)
	return a
}

func (a *App) L(id string) *Live {
	a.mu.Lock()
	defer a.mu.Unlock()
	l := a.live[id]
	if l == nil {
		l = &Live{}
		a.live[id] = l
	}
	return l
}

func (a *App) firmware(d *Device) string {
	l := a.L(d.ID)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fw != "" {
		return l.fw
	}
	return "1.0"
}

func (a *App) setFW(d *Device, fw string) {
	if fw == "" {
		return
	}
	l := a.L(d.ID)
	l.mu.Lock()
	l.fw = fw
	l.mu.Unlock()
}

func (a *App) Start() {
	a.bridge.Start()
	a.web.Start()
	a.mqtt.Start()
	a.matter.Start()
	go a.watchdog()
	// nach einem Neustart die bisherige Anmeldung der Zentrale weiter nutzen
	a.cfg.mu.Lock()
	saved := map[string]string{}
	for u, id := range a.cfg.Clients {
		saved[u] = id
	}
	a.cfg.mu.Unlock()
	for u, id := range saved {
		a.hm.mu.Lock()
		a.hm.callbacks[u] = id
		a.hm.mu.Unlock()
		go a.hm.announceAll(u, id)
	}
}

// Geraete, die lange nichts gemeldet haben, als nicht erreichbar kennzeichnen
func (a *App) watchdog() {
	for range time.Tick(30 * time.Second) {
		for _, d := range a.cfg.List() {
			online, _, last := a.L(d.ID).state()
			limit := 10 * time.Minute
			if d.Source == "web" {
				limit = 15 * time.Minute
			}
			if online && !last.IsZero() && time.Since(last) > limit && d.Source != "mqtt" && d.Source != "matter" {
				a.setOnline(d, false, "keine Meldung seit "+time.Since(last).Round(time.Minute).String())
			}
		}
	}
}

func (a *App) setOnline(d *Device, on bool, err string) {
	l := a.L(d.ID)
	l.mu.Lock()
	l.online = on
	l.err = err
	if on {
		l.lastSeen = time.Now()
	}
	l.mu.Unlock()
	a.hm.Set(d.Address()+":0", "UNREACH", !on, false)
}

func (a *App) seen(d *Device) {
	l := a.L(d.ID)
	l.mu.Lock()
	wasOnline := l.online
	l.online = true
	l.err = ""
	l.lastSeen = time.Now()
	l.mu.Unlock()
	if !wasOnline {
		a.hm.Set(d.Address()+":0", "UNREACH", false, false)
	}
}

// Zustand eines Geraets uebernehmen und an die Zentrale melden
func (a *App) Apply(d *Device, st NukiState) {
	// Tuersensor und Keypad erkennen
	nd := *d
	if st.DoorState != nil && doorSensorPresent(*st.DoorState) {
		nd.DoorSensor = true
	}
	if st.KeypadCritical != nil && !d.Keypad && d.Source != "matter" {
		nd.Keypad = true
	}
	if st.DoorCritical != nil && *st.DoorCritical {
		nd.DoorSensor = true
	}
	if nd.DoorSensor != d.DoorSensor || nd.Keypad != d.Keypad {
		a.cfg.Put(&nd)
		a.cfg.Save()
		a.hm.AnnounceDevice(&nd)
		d = &nd
	}
	h := a.hm
	m := d.Address() + ":0"
	if st.BatteryCritical != nil {
		h.Set(m, "LOW_BAT", *st.BatteryCritical, false)
	}
	if st.BatteryCharge != nil && !d.IsOpener() {
		h.Set(m, "BATTERY_LEVEL", *st.BatteryCharge, false)
	}
	if st.Charging != nil && !d.IsOpener() {
		h.Set(m, "BATTERY_CHARGING", *st.Charging, false)
	}
	if st.KeypadCritical != nil && d.Keypad {
		h.Set(m, "KEYPAD_LOW_BAT", *st.KeypadCritical, false)
	}
	if st.DoorCritical != nil && d.DoorSensor {
		h.Set(m, "DOOR_SENSOR_LOW_BAT", *st.DoorCritical, false)
	}
	c1 := d.Address() + ":1"
	if d.IsOpener() {
		if st.State != nil {
			s := *st.State
			h.Set(c1, "OPENER_STATE", lockStateIndex(s), false)
			h.Set(c1, "STATE", s == 3, false)
			h.Set(d.Address()+":3", "STATE", s == 5 || s == 7, s == 5)
		}
		if st.Mode != nil {
			h.Set(d.Address()+":2", "STATE", *st.Mode == 3, false)
		}
		// Klingel: neuer Zeitstempel oder ringactionState
		l := a.L(d.ID)
		l.mu.Lock()
		prev := l.ringTS
		if st.RingTS != "" {
			l.ringTS = st.RingTS
		}
		l.mu.Unlock()
		if st.RingTS != "" && prev != "" && st.RingTS != prev {
			h.Set(d.Address()+":4", "PRESS_SHORT", true, true)
		} else if st.RingTS == "" && st.Ring != nil && *st.Ring {
			h.Set(d.Address()+":4", "PRESS_SHORT", true, true)
		}
	} else {
		if st.State != nil {
			s := *st.State
			h.Set(c1, "LOCK_STATE", lockStateIndex(s), false)
			switch s {
			case 1: // verriegelt
				h.Set(c1, "STATE", false, false)
				h.Set(c1, "STATE_UNCERTAIN", false, false)
			case 3, 5, 6: // entriegelt / geoeffnet
				h.Set(c1, "STATE", true, false)
				h.Set(c1, "STATE_UNCERTAIN", false, false)
			case 2, 7: // entriegelt gerade
				h.Set(c1, "STATE", true, false)
				h.Set(c1, "STATE_UNCERTAIN", true, false)
			case 4: // verriegelt gerade
				h.Set(c1, "STATE", false, false)
				h.Set(c1, "STATE_UNCERTAIN", true, false)
			default:
				h.Set(c1, "STATE_UNCERTAIN", true, false)
			}
			e := 0
			if s == 254 {
				e = 2
			}
			h.Set(c1, "ERROR", e, false)
		}
		if st.LastAction != nil && *st.LastAction >= 0 && *st.LastAction < len(lockActionNames) {
			h.Set(c1, "LAST_ACTION", *st.LastAction, st.Trigger != nil)
		}
		if st.Trigger != nil {
			t := triggerIndex(*st.Trigger)
			if st.CodeID != nil && *st.CodeID > 0 {
				t = 8
			}
			h.Set(c1, "LAST_TRIGGER", t, true)
		}
		if st.AuthID != nil {
			h.Set(c1, "LAST_AUTH_ID", *st.AuthID, true)
		}
		if st.CodeID != nil {
			h.Set(c1, "LAST_CODE_ID", *st.CodeID, true)
		}
		if st.DoorState != nil && d.DoorSensor {
			ds := *st.DoorState
			h.Set(d.Address()+":2", "DOOR_STATE", doorStateIndex(ds), false)
			if ds == 2 {
				h.Set(d.Address()+":2", "STATE", 0, false)
			} else if ds == 3 {
				h.Set(d.Address()+":2", "STATE", 1, false)
			}
		}
	}
	a.seen(d)
}

// ---------------------------------------------------------------- Steuern aus der Zentrale

func (a *App) Control(addr, key string, v any) error {
	dev, idx := splitAddr(addr)
	d := a.cfg.Find(dev)
	if d == nil {
		return rpcFault{-2, "Unknown instance"}
	}
	act := 0
	if d.IsOpener() {
		switch {
		case idx == 1 && key == "STATE":
			act = map[bool]int{true: 1, false: 2}[asBool(v)]
		case idx == 1 && key == "OPENER_ACTION":
			act = int(asFloat(v))
		case idx == 2 && key == "STATE":
			act = map[bool]int{true: 4, false: 5}[asBool(v)]
		case idx == 3 && key == "STATE":
			if asBool(v) {
				act = 3
			}
		case idx == 4 && (key == "PRESS_SHORT" || key == "PRESS_LONG"):
			a.hm.Set(addr, key, true, true)
			return nil
		}
	} else if idx == 1 {
		switch key {
		case "STATE":
			act = map[bool]int{true: 1, false: 2}[asBool(v)]
		case "OPEN":
			act = 3
		case "LOCK_ACTION":
			act = int(asFloat(v))
		}
	}
	if act <= 0 {
		return nil
	}
	if err := a.Action(d, act); err != nil {
		log.Printf("%s Aktion %d: %v", d.Name, act, err)
		return rpcFault{-1, err.Error()}
	}
	return nil
}

func (a *App) Action(d *Device, act int) error {
	switch d.Source {
	case "bridge":
		return a.bridge.Action(d, act)
	case "web":
		return a.web.Action(d, act)
	case "mqtt":
		return a.mqtt.Action(d, act)
	case "matter":
		return a.matter.Action(d, act)
	}
	return errors.New("unbekannte Anbindung")
}

// ---------------------------------------------------------------- Geraete verwalten

func (a *App) AddDevice(d *Device) {
	isNew := a.cfg.Find(d.ID) == nil
	a.cfg.Put(d)
	a.cfg.Save()
	if isNew {
		a.hm.AnnounceDevice(d)
	} else {
		a.hm.AnnounceDevice(d)
	}
	go a.Refresh(d)
}

// sofort den aktuellen Zustand holen
func (a *App) Refresh(d *Device) {
	switch d.Source {
	case "bridge":
		a.bridge.Poll(d.BridgeID)
	case "web":
		a.web.Poll()
	case "mqtt":
		a.mqtt.Replay(d)
	case "matter":
		a.matter.Replay(d)
	}
}

func (a *App) RemoveDevice(id string, notify bool) {
	d := a.cfg.Find(id)
	if d == nil {
		return
	}
	a.cfg.Remove(d.ID)
	a.cfg.Save()
	if notify {
		a.hm.RemoveDevice(d)
	}
}

func channelName(d *Device, idx int, name string) string {
	if d.IsOpener() {
		return name + map[int]string{1: " Ring to Open", 2: " Dauermodus", 3: " Tueroeffner", 4: " Klingel"}[idx]
	}
	if idx == 2 {
		return name + " Tuer"
	}
	return name
}

var nameMu sync.Mutex

// Namen in die Zentrale uebernehmen (nur Standardnamen), Geraete freigeben und Steuerelemente der WebUI setzen
func (a *App) nameDevices() {
	nameMu.Lock()
	defer nameMu.Unlock()
	var sb strings.Builder
	devs := a.cfg.List()
	for _, d := range devs {
		name := d.Name
		if name == "" {
			name = "Nuki " + d.ID
		}
		var chs strings.Builder
		for _, i := range d.ChannelIndexes() {
			if i == 0 {
				continue
			}
			chs.WriteString(fmt.Sprintf("      if (sA == sAddr # \":%d\") { if (oC.Name().Find(sAddr) >= 0) { oC.Name(%s); } }\n", i, regaQuote(channelName(d, i, name))))
		}
		sb.WriteString("sAddr = " + regaQuote(d.Address()) + "; sName = " + regaQuote(name) + "; oDev = null;\n")
		sb.WriteString(`foreach (sId, dom.GetObject(ID_DEVICES).EnumUsedIDs()) { o = dom.GetObject(sId); if (o) { if (o.Address() == sAddr) { oDev = o; } } }
if (oDev) {
  if (oDev.Name().Find(sAddr) >= 0) { oDev.Name(sName); }
  foreach (sC, oDev.Channels()) {
    oC = dom.GetObject(sC);
    if (oC) {
      sA = oC.Address();
      if (sA == sAddr # ":0") { if (oC.Name().Find(sAddr) >= 0) { oC.Name(sName # ":0"); } }
` + chs.String() + `      oC.ReadyConfig(true);
    }
  }
  oDev.ReadyConfig(true, false);
}
`)
		for _, i := range d.ChannelIndexes() {
			_, ps := channelParams(d, i)
			for _, p := range ps {
				if p.Ctl == "" {
					continue
				}
				dp := regaQuote(fmt.Sprintf("Nuki.%s:%d.%s", d.Address(), i, p.ID))
				cv := regaQuote(p.Ctl)
				sb.WriteString("o = dom.GetObject(" + dp + "); if (o) { if (o.MetaData(\"CONTROL\") != " + cv + ") { o.RemoveMetaData(\"CONTROL\"); o.AddMetaData(\"CONTROL\", " + cv + "); } }\n")
			}
		}
	}
	if len(devs) == 0 {
		return
	}
	script := "string sAddr; string sName; string sId; string sC; string sA; object oDev; object oC; object o;\n" + sb.String()
	if _, err := regaScript(script); err != nil {
		log.Printf("Namen setzen fehlgeschlagen: %v", err)
	}
}

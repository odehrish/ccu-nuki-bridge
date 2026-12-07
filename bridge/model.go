package main

import (
	"fmt"
	"math"
	"strings"
)

// Abbildung der Nuki-Geraete auf Kanaele der Zentrale

// Nuki-Schlosszustaende (Bridge, MQTT, Web) -> Index der Aufzaehlung LOCK_STATE
var lockStateNames = []string{"UNCALIBRATED", "LOCKED", "UNLOCKING", "UNLOCKED", "LOCKING", "UNLATCHED", "UNLOCKED_LOCK_N_GO",
	"UNLATCHING", "BOOT_RUN", "MOTOR_BLOCKED", "UNDEFINED"}

func lockStateIndex(s int) int {
	switch {
	case s >= 0 && s <= 7:
		return s
	case s == 253:
		return 8
	case s == 254:
		return 9
	}
	return 10
}

var openerStateNames = []string{"UNTRAINED", "ONLINE", "UNKNOWN", "RTO_ACTIVE", "UNKNOWN", "OPEN", "UNKNOWN", "OPENING", "BOOT_RUN", "UNKNOWN", "UNDEFINED"}

// Aktionen fuer Programme (LOCK_ACTION / OPENER_ACTION), Index = Nuki-Aktion
var lockActionNames = []string{"NONE", "UNLOCK", "LOCK", "UNLATCH", "LOCK_N_GO", "LOCK_N_GO_UNLATCH", "FULL_LOCK"}
var openerActionNames = []string{"NONE", "ACTIVATE_RTO", "DEACTIVATE_RTO", "OPEN", "ACTIVATE_CONTINUOUS", "DEACTIVATE_CONTINUOUS"}

// Ausloeser der letzten Aktion
var triggerNames = []string{"UNKNOWN", "SYSTEM", "MANUAL", "BUTTON", "AUTOMATIC", "AUTO_LOCK", "HOMEKIT_MATTER", "MQTT", "KEYPAD", "WEB"}

func triggerIndex(t int) int {
	switch t {
	case 0:
		return 1
	case 1:
		return 2
	case 2:
		return 3
	case 3:
		return 4
	case 6:
		return 5
	case 171:
		return 6
	case 172:
		return 7
	}
	return 0
}

func ctl(c string, p param) param {
	p.Ctl = c
	return p
}

func pBool(id string, ops int) param {
	return param{ID: id, Type: "BOOL", Ops: ops, Min: false, Max: true, Def: false, Flags: 1}
}
func pAction(id string, ops int) param {
	return param{ID: id, Type: "ACTION", Ops: ops, Min: false, Max: true, Def: false, Flags: 1}
}
func pFloat(id string, ops int, min, max float64, unit string) param {
	return param{ID: id, Type: "FLOAT", Ops: ops, Min: min, Max: max, Def: math.Max(min, math.Min(0, max)), Unit: unit, Flags: 1}
}
func pInt(id string, ops int, lo, hi int, unit string) param {
	return param{ID: id, Type: "INTEGER", Ops: ops, Min: lo, Max: hi, Def: max(lo, min(0, hi)), Unit: unit, Flags: 1}
}
func pEnum(id string, ops int, list ...string) param {
	return param{ID: id, Type: "ENUM", Ops: ops, Min: 0, Max: len(list) - 1, Def: 0, List: list, Flags: 1}
}
func service(p param) param {
	p.Flags = 9
	return p
}

// Kanalnummern je Geraet
func (d *Device) ChannelIndexes() []int {
	if d.IsOpener() {
		return []int{0, 1, 2, 3, 4}
	}
	if d.DoorSensor {
		return []int{0, 1, 2}
	}
	return []int{0, 1}
}

func channelParams(d *Device, idx int) (string, []param) {
	if idx == 0 {
		ps := []param{
			service(pBool("UNREACH", opRE)),
			service(pBool("CONFIG_PENDING", opRE)),
			service(pBool("LOW_BAT", opRE)),
		}
		if !d.IsOpener() {
			ps = append(ps, pInt("BATTERY_LEVEL", opRE, 0, 100, "%"), pBool("BATTERY_CHARGING", opRE))
		}
		if d.Keypad {
			ps = append(ps, service(pBool("KEYPAD_LOW_BAT", opRE)))
		}
		if d.DoorSensor {
			ps = append(ps, service(pBool("DOOR_SENSOR_LOW_BAT", opRE)))
		}
		return "MAINTENANCE", ps
	}
	if d.IsOpener() {
		switch idx {
		case 1: // Ring to Open
			return "SWITCH", []param{ctl("SWITCH.STATE", pBool("STATE", opRW)),
				ctl("NONE", pEnum("OPENER_STATE", opRE, openerStateNames...)),
				ctl("NONE", pEnum("OPENER_ACTION", opWE, openerActionNames...))}
		case 2: // Dauermodus
			return "SWITCH", []param{ctl("SWITCH.STATE", pBool("STATE", opRW))}
		case 3: // Tueroeffner
			return "DDC", []param{ctl("DOOROPENER.STATE", pBool("STATE", opWE))}
		case 4: // Klingel
			return "KEY_TRANSCEIVER", []param{ctl("BUTTON.SHORT", pAction("PRESS_SHORT", opWE)), ctl("BUTTON.LONG", pAction("PRESS_LONG", opWE))}
		}
		return "", nil
	}
	switch idx {
	case 1:
		return "KEYMATIC", []param{
			ctl("LOCK.STATE", pBool("STATE", opRW)),
			ctl("LOCK.OPEN", pAction("OPEN", opW)),
			ctl("LOCK.UNCERTAIN", pBool("STATE_UNCERTAIN", opRE)),
			ctl("NONE", service(pEnum("ERROR", opRE, "NO_ERROR", "CLUTCH_FAILURE", "MOTOR_ABORTED"))),
			ctl("NONE", pEnum("LOCK_STATE", opRE, lockStateNames...)),
			ctl("NONE", pEnum("LOCK_ACTION", opWE, lockActionNames...)),
			ctl("NONE", pEnum("LAST_ACTION", opRE, lockActionNames...)),
			ctl("NONE", pEnum("LAST_TRIGGER", opRE, triggerNames...)),
			ctl("NONE", pInt("LAST_AUTH_ID", opRE, 0, math.MaxInt32, "")),
			ctl("NONE", pInt("LAST_CODE_ID", opRE, 0, math.MaxInt32, "")),
		}
	case 2:
		if d.DoorSensor {
			return "SHUTTER_CONTACT", []param{ctl("DOOR_SENSOR.STATE", pEnum("STATE", opRE, "CLOSED", "OPEN")),
				ctl("NONE", pEnum("DOOR_STATE", opRE, "UNAVAILABLE", "DEACTIVATED", "CLOSED", "OPEN", "UNKNOWN", "CALIBRATING", "UNCALIBRATED", "TAMPERED"))}
		}
	}
	return "", nil
}

// Einheitlicher Zustand aus Bridge, MQTT, Nuki Web und Matter (nil = unbekannt)
type NukiState struct {
	State           *int
	Mode            *int
	BatteryCritical *bool
	BatteryCharge   *int
	Charging        *bool
	KeypadCritical  *bool
	DoorCritical    *bool
	DoorState       *int // Nuki-Tuersensor: 0 nicht vorhanden, 1 deaktiviert, 2 zu, 3 offen, 4 unbekannt, 5 kalibriert, 16 unkalibriert, 240 manipuliert
	RingTS          string
	Ring            *bool
	LastAction      *int
	Trigger         *int
	AuthID          *int
	CodeID          *int
}

func iptr(v int) *int   { return &v }
func bptr(v bool) *bool { return &v }
func numPtr(v any) *int {
	switch x := v.(type) {
	case float64:
		return iptr(int(x))
	case int:
		return iptr(x)
	case int64:
		return iptr(int(x))
	case string:
		var n int
		if _, err := fmt.Sscan(strings.TrimSpace(x), &n); err == nil {
			return iptr(n)
		}
	}
	return nil
}
func boolPtr(v any) *bool {
	switch x := v.(type) {
	case bool:
		return bptr(x)
	case string:
		s := strings.TrimSpace(strings.ToLower(x))
		if s == "true" || s == "1" {
			return bptr(true)
		}
		if s == "false" || s == "0" {
			return bptr(false)
		}
	case float64:
		return bptr(x != 0)
	}
	return nil
}

func doorStateIndex(s int) int {
	switch s {
	case 0, 1, 2, 3, 4, 5:
		return s
	case 16:
		return 6
	case 240:
		return 7
	}
	return 4
}

// Tuersensor vorhanden?
func doorSensorPresent(s int) bool { return s >= 2 }

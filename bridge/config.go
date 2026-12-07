package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Nuki Bridge (Bluetooth-Gateway mit HTTP-API)
type NukiBridge struct {
	ID    string `json:"id"` // Bridge-ID aus der Suche oder Host
	Name  string `json:"name,omitempty"`
	Host  string `json:"host"`
	Port  int    `json:"port"`
	Token string `json:"token"`
}

func (n *NukiBridge) Addr() string { return fmt.Sprintf("%s:%d", n.Host, n.Port) }

// Ein Nuki-Geraet in der Zentrale. Die ID ist die Nuki-ID (8 Hex-Zeichen) oder bei Matter "M" + Knoten.
type Device struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Type       int    `json:"type"`   // Nuki-Geraetetyp: 0 Smart Lock 1/2, 2 Opener, 3 Smart Door, 4 Smart Lock 3/4, 5 Ultra/Go/Pro 5; -1 Matter
	Source     string `json:"source"` // bridge | web | mqtt | matter
	BridgeID   string `json:"bridgeId,omitempty"`
	WebID      int64  `json:"webId,omitempty"`
	MatterNode int64  `json:"matterNode,omitempty"`
	MatterEP   int    `json:"matterEndpoint,omitempty"`
	DoorSensor bool   `json:"doorSensor,omitempty"`
	Keypad     bool   `json:"keypad,omitempty"`
	Model      string `json:"model,omitempty"`
}

func (d *Device) Address() string { return "NUK" + strings.ToUpper(d.ID) }

func (d *Device) IsOpener() bool { return d.Type == 2 }

func (d *Device) HMType() string {
	switch {
	case d.Source == "matter":
		return "NUKI-MATTER-LOCK"
	case d.Type == 2:
		return "NUKI-OPENER"
	case d.Type == 3:
		return "NUKI-SMARTDOOR"
	}
	return "NUKI-SMARTLOCK"
}

// Nuki-ID als Zahl (fuer die Bridge-API)
func (d *Device) NukiID() int64 {
	var n int64
	fmt.Sscanf(d.ID, "%x", &n)
	return n
}

type MQTTConfig struct {
	Enabled  bool   `json:"enabled"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Pass     string `json:"pass"`
	External bool   `json:"external,omitempty"` // vorhandenen Broker nutzen statt des eingebauten
	ExtHost  string `json:"extHost,omitempty"`
	ExtUser  string `json:"extUser,omitempty"`
	ExtPass  string `json:"extPass,omitempty"`
}

type Config struct {
	Bridges      []*NukiBridge     `json:"bridges"`
	Devices      []*Device         `json:"devices"`
	WebToken     string            `json:"webToken,omitempty"`
	WebPollSec   int               `json:"webPollSec"`
	BridgePoll   int               `json:"bridgePollSec"`
	CallbackPort int               `json:"callbackPort"`
	MQTT         MQTTConfig        `json:"mqtt"`
	MatterURL    string            `json:"matterUrl,omitempty"`
	Clients      map[string]string `json:"clients,omitempty"` // angemeldete Logikschichten (URL -> Kennung)

	path string
	mu   sync.Mutex
}

func loadConfig(path string) *Config {
	c := &Config{path: path, WebPollSec: 30, BridgePoll: 60, CallbackPort: 8721, MQTT: MQTTConfig{Port: 1883, User: "nuki"}}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, c)
	}
	if c.WebPollSec < 10 {
		c.WebPollSec = 30
	}
	if c.BridgePoll < 10 {
		c.BridgePoll = 60
	}
	if c.CallbackPort <= 0 {
		c.CallbackPort = 8721
	}
	if c.MQTT.Port <= 0 {
		c.MQTT.Port = 1883
	}
	if c.MQTT.Pass == "" {
		c.MQTT.Pass = randomPassword(12)
		c.Save()
	}
	return c
}

func (c *Config) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	sort.Slice(c.Devices, func(i, j int) bool { return c.Devices[i].ID < c.Devices[j].ID })
	b, _ := json.MarshalIndent(c, "", "  ")
	os.MkdirAll(filepath.Dir(c.path), 0o755)
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}

func (c *Config) Find(id string) *Device {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, d := range c.Devices {
		if strings.EqualFold(d.ID, id) || d.Address() == id {
			return d
		}
	}
	return nil
}

func (c *Config) List() []*Device {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*Device(nil), c.Devices...)
}

func (c *Config) Put(d *Device) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, x := range c.Devices {
		if x.ID == d.ID {
			c.Devices[i] = d
			return
		}
	}
	c.Devices = append(c.Devices, d)
}

func (c *Config) Remove(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, x := range c.Devices {
		if x.ID == id {
			c.Devices = append(c.Devices[:i], c.Devices[i+1:]...)
			return
		}
	}
}

func (c *Config) BridgeList() []*NukiBridge {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*NukiBridge(nil), c.Bridges...)
}

func (c *Config) FindBridge(id string) *NukiBridge {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range c.Bridges {
		if b.ID == id {
			return b
		}
	}
	return nil
}

func (c *Config) PutBridge(nb *NukiBridge) {
	c.mu.Lock()
	for i, x := range c.Bridges {
		if x.ID == nb.ID {
			c.Bridges[i] = nb
			c.mu.Unlock()
			c.Save()
			return
		}
	}
	c.Bridges = append(c.Bridges, nb)
	c.mu.Unlock()
	c.Save()
}

func (c *Config) RemoveBridge(id string) {
	c.mu.Lock()
	for i, x := range c.Bridges {
		if x.ID == id {
			c.Bridges = append(c.Bridges[:i], c.Bridges[i+1:]...)
			break
		}
	}
	c.mu.Unlock()
	c.Save()
}

func (c *Config) SetClients(cl map[string]string) {
	c.mu.Lock()
	c.Clients = cl
	c.mu.Unlock()
	c.Save()
}

type Settings struct {
	WebToken     string
	WebPollSec   int
	BridgePoll   int
	CallbackPort int
	MQTT         MQTTConfig
	MatterURL    string
}

// Einstellungen gesichert lesen und aendern
func (c *Config) Get() Settings {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Settings{c.WebToken, c.WebPollSec, c.BridgePoll, c.CallbackPort, c.MQTT, c.MatterURL}
}

func (c *Config) Update(f func(c *Config)) {
	c.mu.Lock()
	f(c)
	c.mu.Unlock()
	c.Save()
}

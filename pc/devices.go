package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Device is something paired with this PC (the hub): a phone, tablet or
// another PC. Each has its own secret token, so it can be removed on its own.
type Device struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Type     string    `json:"type"` // "phone", "tablet" or "pc"
	Token    string    `json:"token"`
	Added    time.Time `json:"added"`
	LastSeen time.Time `json:"lastSeen"`
	Via      string    `json:"via,omitempty"` // "wifi" or "bluetooth", last used
}

// DeviceView is what the window and the devices list show.
type DeviceView struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Type     string    `json:"type"`
	Online   bool      `json:"online"`
	LastSeen time.Time `json:"lastSeen"`
	Added    time.Time `json:"added"`
	Hub      bool      `json:"hub,omitempty"`
	You      bool      `json:"you,omitempty"`
	Via      string    `json:"via,omitempty"`
}

type devices struct {
	mu   sync.Mutex
	path string
	list []*Device
	live map[string]int // open connections per device
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func openDevices(path string) *devices {
	d := &devices{path: path, live: map[string]int{}}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &d.list)
	}
	return d
}

func (d *devices) saveLocked() {
	b, _ := json.MarshalIndent(d.list, "", "  ")
	_ = os.MkdirAll(filepath.Dir(d.path), 0o700)
	tmp := d.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, d.path)
	}
}

func cleanName(s string, fallback string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60])
	}
	if s == "" {
		return fallback
	}
	return s
}

func cleanType(t string) string {
	switch t {
	case "phone", "tablet", "pc":
		return t
	}
	return "phone"
}

func (d *devices) add(name, typ string) *Device {
	d.mu.Lock()
	defer d.mu.Unlock()
	dev := &Device{
		ID:       randHex(6),
		Name:     cleanName(name, "Device"),
		Type:     cleanType(typ),
		Token:    randHex(24),
		Added:    time.Now(),
		LastSeen: time.Now(),
	}
	d.list = append(d.list, dev)
	d.saveLocked()
	return dev
}

// byToken finds the device a request belongs to.
func (d *devices) byToken(tok string) *Device {
	if len(tok) < 16 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, dev := range d.list {
		if subtle.ConstantTimeCompare([]byte(dev.Token), []byte(tok)) == 1 {
			return dev
		}
	}
	return nil
}

func (d *devices) remove(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, dev := range d.list {
		if dev.ID == id {
			d.list = append(d.list[:i], d.list[i+1:]...)
			delete(d.live, id)
			d.saveLocked()
			return true
		}
	}
	return false
}

// seen records activity. delta is +1/-1 around an open long-poll.
func (d *devices) seen(dev *Device, delta int, via string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dev.LastSeen = time.Now()
	if via != "" {
		dev.Via = via
	}
	d.live[dev.ID] += delta
	if d.live[dev.ID] <= 0 {
		delete(d.live, dev.ID)
	}
}

func (d *devices) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.list)
}

func (d *devices) views(hubID, hubName, you string) []DeviceView {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []DeviceView{{ID: hubID, Name: hubName, Type: "pc", Online: true, Hub: true, You: you == hubID}}
	for _, dev := range d.list {
		out = append(out, DeviceView{
			ID:       dev.ID,
			Name:     dev.Name,
			Type:     dev.Type,
			Online:   d.live[dev.ID] > 0 || time.Since(dev.LastSeen) < 35*time.Second,
			LastSeen: dev.LastSeen,
			Added:    dev.Added,
			You:      dev.ID == you,
			Via:      dev.Via,
		})
	}
	return out
}

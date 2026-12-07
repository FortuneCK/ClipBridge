package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const historyLimit = 300

// HistItem is one thing that went through ClipBridge.
type HistItem struct {
	ID     int64     `json:"id"`
	Time   time.Time `json:"time"`
	Source string    `json:"source"` // "phone" or "pc"
	Kind   string    `json:"kind"`   // "text" or "image"
	Text   string    `json:"text,omitempty"`
	File   string    `json:"file,omitempty"`
	W      int       `json:"w,omitempty"`
	H      int       `json:"h,omitempty"`
	Size   int       `json:"size"` // characters for text, bytes for images
	Device string    `json:"device,omitempty"`
	// FromType is "pc", "phone" or "tablet" for items from other devices.
	FromType string `json:"fromType,omitempty"`
	Hash     string `json:"hash"`
}

type history struct {
	mu     sync.Mutex
	dir    string
	items  []HistItem // newest first
	nextID int64
}

func contentHash(mime string, data []byte) string {
	s := sha256.Sum256(append([]byte(mime+"\x00"), data...))
	return hex.EncodeToString(s[:16])
}

func openHistory(dir string) *history {
	h := &history{dir: dir}
	_ = os.MkdirAll(dir, 0o700)
	if b, err := os.ReadFile(filepath.Join(dir, "index.json")); err == nil {
		_ = json.Unmarshal(b, &h.items)
	}
	for _, it := range h.items {
		if it.ID >= h.nextID {
			h.nextID = it.ID
		}
	}
	return h
}

func (h *history) saveLocked() {
	b, err := json.Marshal(h.items)
	if err != nil {
		return
	}
	tmp := filepath.Join(h.dir, "index.json.tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(h.dir, "index.json"))
	}
}

// add records an item. If the same content is already in history it moves
// to the top instead of appearing twice.
// addFrom records an item received from another device.
func (h *history) addFrom(mime string, data []byte, name, typ string) HistItem {
	return h.addItem("device", mime, data, name, typ)
}

func (h *history) add(source, mime string, data []byte, device string) HistItem {
	typ := ""
	if source == "phone" {
		typ = "phone"
	}
	return h.addItem(source, mime, data, device, typ)
}

func (h *history) addItem(source, mime string, data []byte, device, typ string) HistItem {
	hash := contentHash(mime, data)
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, it := range h.items {
		if it.Hash == hash {
			it.Time = time.Now()
			if device != "" {
				it.Device, it.FromType = device, typ
			}
			copy(h.items[1:i+1], h.items[:i])
			h.items[0] = it
			h.saveLocked()
			return it
		}
	}
	h.nextID++
	it := HistItem{ID: h.nextID, Time: time.Now(), Source: source, Device: device, FromType: typ, Hash: hash}
	if mime == "text/plain" {
		it.Kind, it.Text, it.Size = "text", string(data), len([]rune(string(data)))
	} else {
		it.Kind, it.Size = "image", len(data)
		it.File = fmt.Sprintf("%d.png", it.ID)
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			it.W, it.H = cfg.Width, cfg.Height
		}
		_ = os.WriteFile(filepath.Join(h.dir, it.File), data, 0o600)
	}
	h.items = append([]HistItem{it}, h.items...)
	for len(h.items) > historyLimit {
		last := h.items[len(h.items)-1]
		if last.File != "" {
			_ = os.Remove(filepath.Join(h.dir, last.File))
		}
		h.items = h.items[:len(h.items)-1]
	}
	h.saveLocked()
	return it
}

func (h *history) list() []HistItem {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]HistItem(nil), h.items...)
}

func (h *history) get(id int64) (HistItem, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, it := range h.items {
		if it.ID == id {
			return it, true
		}
	}
	return HistItem{}, false
}

// content returns the item as mime + bytes, ready for the clipboard or phone.
func (h *history) content(it HistItem) (string, []byte, error) {
	if it.Kind == "text" {
		return "text/plain", []byte(it.Text), nil
	}
	b, err := os.ReadFile(filepath.Join(h.dir, it.File))
	return "image/png", b, err
}

func (h *history) imagePath(it HistItem) string { return filepath.Join(h.dir, it.File) }

func (h *history) remove(id int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, it := range h.items {
		if it.ID == id {
			if it.File != "" {
				_ = os.Remove(filepath.Join(h.dir, it.File))
			}
			h.items = append(h.items[:i], h.items[i+1:]...)
			h.saveLocked()
			return true
		}
	}
	return false
}

func (h *history) clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, it := range h.items {
		if it.File != "" {
			_ = os.Remove(filepath.Join(h.dir, it.File))
		}
	}
	h.items = nil
	h.saveLocked()
}

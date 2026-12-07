// In-memory clipboard, used by tests (and as a stand-in on systems
// without a real clipboard backend).
package main

import (
	"image"
	"sync"
)

type memClipboard struct {
	mu   sync.Mutex
	seq  uint32
	mime string
	data []byte
}

func (m *memClipboard) Seq() uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seq
}

func (m *memClipboard) Read() (string, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mime == "" {
		return "", nil, errEmpty
	}
	return m.mime, append([]byte(nil), m.data...), nil
}

func (m *memClipboard) set(mime string, data []byte) {
	m.mu.Lock()
	m.mime, m.data = mime, data
	m.seq++
	m.mu.Unlock()
}

func (m *memClipboard) WriteText(s string) error { m.set("text/plain", []byte(s)); return nil }

func (m *memClipboard) WriteImage(png []byte, _ image.Image) error {
	m.set("image/png", png)
	return nil
}

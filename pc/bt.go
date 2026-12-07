package main

// Bluetooth link. A phone opens one Bluetooth (RFCOMM) connection and sends
// framed requests over it; each frame is the same request it would make over
// Wi-Fi (/pair, /clip, /next, ...). Requests carry an ID so several can be in
// flight at once (a waiting /next and a /clip, say). The PC runs each one
// through the normal handlers and sends back a framed response.
//
// Frame: 4-byte big-endian header length, JSON header, 4-byte big-endian
// body length, body.

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync"
)

// BluetoothUUID identifies the ClipBridge service; the phone connects to it.
const BluetoothUUID = "6f3b0a52-8d1e-4c47-9a2e-3c5b7e1d9f40"

const maxFrameHeader = 64 << 10

type btReqHeader struct {
	ID     int64             `json:"id"`
	Method string            `json:"m"`
	Path   string            `json:"p"`
	Header map[string]string `json:"h"`
}

type btRespHeader struct {
	ID     int64             `json:"id"`
	Status int               `json:"s"`
	Header map[string]string `json:"h"`
}

func writeFrame(w io.Writer, hdr any, body []byte) error {
	h, err := json.Marshal(hdr)
	if err != nil {
		return err
	}
	buf := make([]byte, 0, 8+len(h)+len(body))
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(h)))
	buf = append(buf, h...)
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(body)))
	buf = append(buf, body...)
	_, err = w.Write(buf)
	return err
}

func readFrame(r io.Reader, hdr any) ([]byte, error) {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return nil, err
	}
	hl := binary.BigEndian.Uint32(n[:])
	if hl > maxFrameHeader {
		return nil, errors.New("frame header too large")
	}
	h := make([]byte, hl)
	if _, err := io.ReadFull(r, h); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(h, hdr); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return nil, err
	}
	bl := binary.BigEndian.Uint32(n[:])
	if bl > maxBody+1024 {
		return nil, errors.New("frame body too large")
	}
	body := make([]byte, bl)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// serveBT handles one Bluetooth connection until it closes.
func (a *app) serveBT(conn io.ReadWriteCloser) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handler := a.lanHandler()
	var wmu sync.Mutex
	var wg sync.WaitGroup
	for {
		var h btReqHeader
		body, err := readFrame(conn, &h)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				log.Printf("Bluetooth connection closed: %v", err)
			}
			cancel()
			wg.Wait()
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(h.Method, h.Path, bytes.NewReader(body)).WithContext(ctx)
			for k, v := range h.Header {
				req.Header.Set(k, v)
			}
			req.Header.Set("X-Via", "bluetooth")
			req.RemoteAddr = "bluetooth"
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if ctx.Err() != nil {
				return
			}
			out := btRespHeader{ID: h.ID, Status: rec.Code, Header: map[string]string{}}
			for k := range rec.Header() {
				out.Header[k] = rec.Header().Get(k)
			}
			wmu.Lock()
			err := writeFrame(conn, out, rec.Body.Bytes())
			wmu.Unlock()
			if err != nil {
				cancel()
				conn.Close()
			}
		}()
	}
}

// btStatus is shown in the window.
type btStatus struct {
	mu      sync.Mutex
	state   string // "off", "ready", "unavailable"
	detail  string
	stopper func()
}

func (b *btStatus) get() (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state, b.detail
}

func (b *btStatus) set(state, detail string) {
	b.mu.Lock()
	b.state, b.detail = state, detail
	b.mu.Unlock()
}

// applyBluetooth starts or stops the Bluetooth listener to match settings.
func (a *app) applyBluetooth() {
	on := a.set.get().Bluetooth
	a.bt.mu.Lock()
	stop := a.bt.stopper
	running := stop != nil
	a.bt.mu.Unlock()
	switch {
	case on && !running:
		stopper, detail, err := startBluetooth(a.serveBT)
		if err != nil {
			a.bt.set("unavailable", err.Error())
			log.Printf("Bluetooth not available: %v", err)
		} else {
			a.bt.mu.Lock()
			a.bt.stopper = stopper
			a.bt.mu.Unlock()
			a.bt.set("ready", detail)
			log.Printf("Bluetooth ready: %s", detail)
		}
	case !on && running:
		stop()
		a.bt.mu.Lock()
		a.bt.stopper = nil
		a.bt.mu.Unlock()
		a.bt.set("off", "")
	case !on:
		a.bt.set("off", "")
	}
	a.events.notify()
}

var _ = http.StatusOK

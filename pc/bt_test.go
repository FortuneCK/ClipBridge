package main

import (
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"
)

// btClient is a minimal stand-in for the phone side of the Bluetooth link.
type btClient struct {
	conn    net.Conn
	wmu     sync.Mutex
	mu      sync.Mutex
	nextID  int64
	waiters map[int64]chan btResp
}

type btResp struct {
	h    btRespHeader
	body []byte
}

func newBTClient(c net.Conn) *btClient {
	b := &btClient{conn: c, waiters: map[int64]chan btResp{}}
	go func() {
		for {
			var h btRespHeader
			body, err := readFrame(c, &h)
			if err != nil {
				return
			}
			b.mu.Lock()
			ch := b.waiters[h.ID]
			delete(b.waiters, h.ID)
			b.mu.Unlock()
			if ch != nil {
				ch <- btResp{h, body}
			}
		}
	}()
	return b
}

func (b *btClient) start(method, path string, hdr map[string]string, body []byte) chan btResp {
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	ch := make(chan btResp, 1)
	b.waiters[id] = ch
	b.mu.Unlock()
	b.wmu.Lock()
	writeFrame(b.conn, btReqHeader{ID: id, Method: method, Path: path, Header: hdr}, body)
	b.wmu.Unlock()
	return ch
}

func (b *btClient) call(t *testing.T, method, path string, hdr map[string]string, body []byte) btResp {
	select {
	case r := <-b.start(method, path, hdr, body):
		return r
	case <-time.After(5 * time.Second):
		t.Fatalf("no reply to %s %s", method, path)
	}
	return btResp{}
}

func TestBluetoothLink(t *testing.T) {
	hub := newPC(t)
	phoneEnd, pcEnd := net.Pipe()
	go hub.a.serveBT(pcEnd)
	bt := newBTClient(phoneEnd)
	defer phoneEnd.Close()

	// pair over Bluetooth
	pb, _ := json.Marshal(pairReq{Name: "Pixel 7", Type: "phone"})
	r := bt.call(t, "POST", "/pair", map[string]string{"X-Code": "abcd2345", "Content-Type": "application/json"}, pb)
	if r.h.Status != 200 {
		t.Fatalf("pair %d %s", r.h.Status, r.body)
	}
	var pr pairResp
	json.Unmarshal(r.body, &pr)
	tok := map[string]string{"X-Token": pr.Token}

	// a long poll is waiting while we send on the same link
	sess := hub.a.relay.session
	after := hub.a.relay.currentSeq()
	wait := bt.start("GET", "/next?after="+itoa(after)+"&session="+sess, tok, nil)
	send := bt.call(t, "POST", "/clip", map[string]string{"X-Token": pr.Token, "Content-Type": "text/plain"}, []byte("over bluetooth"))
	if send.h.Status != 204 {
		t.Fatalf("clip %d %s", send.h.Status, send.body)
	}
	if hub.clipText() != "over bluetooth" {
		t.Fatalf("hub clipboard %q", hub.clipText())
	}
	// the hub's own copy reaches the phone through the waiting poll
	hub.cb.WriteText("pc to phone over bluetooth")
	select {
	case got := <-wait:
		if got.h.Status != 200 || string(got.body) != "pc to phone over bluetooth" || got.h.Header["X-From-Type"] != "pc" {
			t.Fatalf("poll got %d %q %v", got.h.Status, got.body, got.h.Header)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("poll never answered")
	}
	// the window shows the phone as connected via Bluetooth
	var phone *DeviceView
	for _, d := range getState(t, hub).Devices {
		if d.Name == "Pixel 7" {
			d := d
			phone = &d
		}
	}
	if phone == nil || phone.Via != "bluetooth" || !phone.Online {
		t.Fatalf("device view %+v", phone)
	}
	// a Wi-Fi request can't pretend to be Bluetooth
	p2, _ := pairPhone(t, hub, "Other", "phone", "abcd2345")
	req := p2.do("GET", "/ping", "", nil)
	req.Body.Close()
	for _, d := range getState(t, hub).Devices {
		if d.Name == "Other" && d.Via != "wifi" {
			t.Fatalf("wifi device shows via %q", d.Via)
		}
	}
	// closing the link ends cleanly
	phoneEnd.Close()
}

func itoa(i int64) string { b, _ := json.Marshal(i); return string(b) }

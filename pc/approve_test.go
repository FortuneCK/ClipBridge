package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"
)

func pairNoCode(hub *testPC, name string) chan *http.Response {
	ch := make(chan *http.Response, 1)
	go func() {
		body, _ := json.Marshal(pairReq{Name: name, Type: "phone"})
		resp, err := http.Post(hub.lan.URL+"/pair", "application/json", bytes.NewReader(body))
		if err != nil {
			ch <- nil
			return
		}
		ch <- resp
	}()
	return ch
}

func waitRequest(t *testing.T, hub *testPC, name string) string {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, r := range hub.a.approvals.list() {
			if r.Name == name {
				return r.ID
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no request from %s", name)
	return ""
}

func TestApproveOnPC(t *testing.T) {
	hub := newPC(t)

	// allowed
	ch := pairNoCode(hub, "Pixel 7")
	id := waitRequest(t, hub, "Pixel 7")
	var st struct {
		Requests []pairRequest
	}
	resp, _ := http.Get(hub.ui.URL + "/api/state")
	json.NewDecoder(resp.Body).Decode(&st)
	if len(st.Requests) != 1 || st.Requests[0].Via != "wifi" {
		t.Fatalf("window requests %+v", st.Requests)
	}
	if uiPost(t, hub, "/api/requests/"+id+"/allow", "") != 204 {
		t.Fatal("allow")
	}
	r := <-ch
	var pr pairResp
	json.NewDecoder(r.Body).Decode(&pr)
	if r.StatusCode != 200 || pr.Token == "" {
		t.Fatalf("allowed pair got %d", r.StatusCode)
	}
	if hub.a.devs.byToken(pr.Token) == nil {
		t.Fatal("device not added")
	}

	// denied
	ch = pairNoCode(hub, "Stranger")
	id = waitRequest(t, hub, "Stranger")
	uiPost(t, hub, "/api/requests/"+id+"/deny", "")
	if r := <-ch; r.StatusCode != 403 {
		t.Fatalf("denied pair got %d", r.StatusCode)
	}
	// answering a request that's gone
	if uiPost(t, hub, "/api/requests/"+id+"/allow", "") != 404 {
		t.Fatal("stale answer accepted")
	}
	// asking twice replaces the first request
	first := pairNoCode(hub, "Twice")
	waitRequest(t, hub, "Twice")
	second := pairNoCode(hub, "Twice")
	if r := <-first; r.StatusCode != 409 {
		t.Fatalf("replaced request got %d", r.StatusCode)
	}
	id = waitRequest(t, hub, "Twice")
	uiPost(t, hub, "/api/requests/"+id+"/allow", "")
	if r := <-second; r.StatusCode != 200 {
		t.Fatalf("second request got %d", r.StatusCode)
	}
	if n := len(hub.a.approvals.list()); n != 0 {
		t.Fatalf("%d requests left over", n)
	}
	// a wrong code is still refused outright (no prompt)
	if _, code := pairPhone(t, hub, "x", "phone", "nope"); code != 401 {
		t.Fatalf("wrong code got %d", code)
	}
}

func TestApproveOverBluetooth(t *testing.T) {
	hub := newPC(t)
	phoneEnd, pcEnd := net.Pipe()
	go hub.a.serveBT(pcEnd)
	bt := newBTClient(phoneEnd)
	defer phoneEnd.Close()
	body, _ := json.Marshal(pairReq{Name: "Galaxy", Type: "tablet"})
	wait := bt.start("POST", "/pair", map[string]string{"Content-Type": "application/json"}, body)
	id := waitRequest(t, hub, "Galaxy")
	if r := hub.a.approvals.list()[0]; r.Via != "bluetooth" || r.Type != "tablet" {
		t.Fatalf("request %+v", r)
	}
	uiPost(t, hub, "/api/requests/"+id+"/allow", "")
	select {
	case r := <-wait:
		if r.h.Status != 200 {
			t.Fatalf("bt pair %d %s", r.h.Status, r.body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no answer over bluetooth")
	}
}

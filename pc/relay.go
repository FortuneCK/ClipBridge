package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- relay queue: recent items every device can catch up on ----------

type logItem struct {
	seq      int64
	mime     string
	data     []byte
	origin   string // device ID that sent it ("" = nobody to skip)
	fromName string
	fromType string
}

const relayKeep = 40

type relay struct {
	mu       sync.Mutex
	session  string
	items    []logItem
	seq      int64
	changed  chan struct{}
	lastHash string
}

func newRelay() *relay { return &relay{session: newCode(), changed: make(chan struct{})} }

// isNew reports whether content differs from the last thing that went
// through this PC's clipboard, and remembers it. Stops ping-pong.
func (r *relay) isNew(mime string, data []byte) bool {
	hs := contentHash(mime, data)
	r.mu.Lock()
	defer r.mu.Unlock()
	if hs == r.lastHash {
		return false
	}
	r.lastHash = hs
	return true
}

func (r *relay) push(it logItem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	it.seq = r.seq
	r.items = append(r.items, it)
	if len(r.items) > relayKeep {
		r.items = r.items[len(r.items)-relayKeep:]
	}
	close(r.changed)
	r.changed = make(chan struct{})
}

// next returns the first item after seq that didn't come from `exclude`,
// plus the channel to wait on and the newest seq.
func (r *relay) next(after int64, exclude string) (*logItem, chan struct{}, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.items {
		it := &r.items[i]
		if it.seq > after && it.origin != exclude {
			cp := *it
			return &cp, r.changed, r.seq
		}
	}
	return nil, r.changed, r.seq
}

func (r *relay) currentSeq() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seq
}

// ---------- device-facing HTTP ----------

func (a *app) joinedMsg(w http.ResponseWriter) bool {
	if j := a.set.get().Join; j != nil {
		http.Error(w, fmt.Sprintf("this PC syncs through %s now; pair with %s instead", j.HubName, j.HubName), http.StatusConflict)
		return true
	}
	return false
}

// device finds the paired device making a request, or answers 401.
func (a *app) device(w http.ResponseWriter, r *http.Request) *Device {
	dev := a.devs.byToken(strings.TrimSpace(r.Header.Get("X-Token")))
	if dev == nil {
		if r.Header.Get("X-Code") != "" {
			http.Error(w, "this app version is too old; update ClipBridge on this device and pair again", http.StatusUnauthorized)
		} else {
			http.Error(w, "device not paired (it may have been removed)", http.StatusUnauthorized)
		}
		return nil
	}
	if a.joinedMsg(w) {
		return nil
	}
	return dev
}

type pairReq struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type pairResp struct {
	ID      string `json:"id"`
	Token   string `json:"token"`
	HubID   string `json:"hubId"`
	HubName string `json:"hubName"`
}

func via(r *http.Request) string {
	if r.Header.Get("X-Via") == "bluetooth" && r.RemoteAddr == "bluetooth" {
		return "bluetooth"
	}
	return "wifi"
}

func (a *app) hubName() string { return hostName() }

// POST /pair: a new device trades the pairing code for its own token.
func (a *app) pair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if a.joinedMsg(w) {
		return
	}
	cfg := a.set.get()
	var in pairReq
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in)
	in.Name, in.Type = cleanName(in.Name, "Device"), cleanType(in.Type)
	if strings.TrimSpace(r.Header.Get("X-Code")) == "" {
		// No code: ask whoever is at the PC.
		if !a.waitForApproval(w, r, in) {
			return
		}
	} else if !codeMatches(r.Header.Get("X-Code"), cfg.Code) {
		http.Error(w, "wrong pairing code", http.StatusUnauthorized)
		return
	}
	// Pairing again from an already-paired device replaces its old entry.
	if old := a.devs.byToken(strings.TrimSpace(r.Header.Get("X-Token"))); old != nil {
		a.devs.remove(old.ID)
	}
	dev := a.devs.add(in.Name, in.Type)
	log.Printf("Paired %s (%s)", dev.Name, dev.Type)
	a.events.notify()
	trayNotify("New device paired", dev.Name)
	writeJSON(w, pairResp{ID: dev.ID, Token: dev.Token, HubID: cfg.HubID, HubName: a.hubName()})
}

// waitForApproval holds a pairing request until it's allowed or denied on
// this PC. It reports whether to go ahead (and has answered if not).
func (a *app) waitForApproval(w http.ResponseWriter, r *http.Request, in pairReq) bool {
	how := "Wi-Fi"
	if via(r) == "bluetooth" {
		how = "Bluetooth"
	}
	req := a.approvals.add(in.Name, in.Type, via(r))
	log.Printf("%s (%s) asks to pair over %s", in.Name, in.Type, how)
	a.events.notify()
	a.events.send("request " + req.Name)
	trayNotify(in.Name+" wants to connect", "Open ClipBridge to allow or deny it.")
	if a.uiURL != "" {
		go openWindow(a.uiURL)
	}
	timer := time.NewTimer(approveWait)
	defer timer.Stop()
	select {
	case ok, open := <-req.answer:
		a.events.notify()
		if !open {
			http.Error(w, "replaced by a newer request", http.StatusConflict)
			return false
		}
		if !ok {
			http.Error(w, a.hubName()+" said no", http.StatusForbidden)
			return false
		}
		return true
	case <-timer.C:
		a.approvals.drop(req)
		a.events.notify()
		http.Error(w, "nobody allowed it on "+a.hubName()+" in time", http.StatusRequestTimeout)
	case <-r.Context().Done():
		a.approvals.drop(req)
		a.events.notify()
	}
	return false
}

// GET /hello: no pairing needed; lets a phone check which address reaches
// this PC before pairing.
func (a *app) hello(w http.ResponseWriter, r *http.Request) {
	cfg := a.set.get()
	role := "hub"
	if cfg.Join != nil {
		role = "joined"
	}
	writeJSON(w, discoveryReply{"clipbridge", a.hubName(), cfg.Port, version, role, cfg.HubID})
}

func (a *app) ping(w http.ResponseWriter, r *http.Request) {
	dev := a.device(w, r)
	if dev == nil {
		return
	}
	a.devs.seen(dev, 0, via(r))
	a.events.notify()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, a.hubName())
}

// readItem parses an incoming text or image body into history format.
func readItem(r *http.Request) (string, []byte, int, string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return "", nil, http.StatusBadRequest, "read error"
	}
	if len(body) > maxBody {
		return "", nil, http.StatusRequestEntityTooLarge, "too large (25 MB limit)"
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	switch {
	case strings.HasPrefix(ct, "text/"):
		return "text/plain", []byte(strings.ReplaceAll(string(body), "\r\n", "\n")), 0, ""
	case strings.HasPrefix(ct, "image/"):
		img, format, err := image.Decode(bytes.NewReader(body))
		if err != nil {
			return "", nil, http.StatusUnsupportedMediaType, "unsupported image format (PNG, JPEG or GIF only)"
		}
		if format != "png" {
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				return "", nil, http.StatusInternalServerError, err.Error()
			}
			body = buf.Bytes()
		}
		return "image/png", body, 0, ""
	}
	return "", nil, http.StatusUnsupportedMediaType, "send text/* or image/*"
}

// POST /clip: a device sends something. It goes on this PC's clipboard and
// out to every other device.
func (a *app) clip(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	dev := a.device(w, r)
	if dev == nil {
		return
	}
	a.devs.seen(dev, 0, via(r))
	cfg := a.set.get()
	if cfg.Paused || !cfg.AcceptFromPhone {
		http.Error(w, "receiving is turned off on "+a.hubName(), http.StatusForbidden)
		return
	}
	mime, data, code, msg := readItem(r)
	if code != 0 {
		http.Error(w, msg, code)
		return
	}
	a.receive(mime, data, dev.ID, dev.Name, dev.Type)
	w.WriteHeader(http.StatusNoContent)
}

// receive handles an item that arrived from another device: this PC's
// clipboard, history, notification, and (on a hub) the other devices.
func (a *app) receive(mime string, data []byte, origin, name, typ string) {
	if a.relay.isNew(mime, data) {
		if err := setClipboard(a.cb, mime, data); err != nil {
			log.Printf("Could not set PC clipboard: %v", err)
		}
	}
	it := a.hist.addFrom(mime, data, name, typ)
	if a.set.get().Join == nil {
		a.relay.push(logItem{mime: mime, data: data, origin: origin, fromName: name, fromType: typ})
	}
	a.events.notifyItem(it)
	if a.set.get().Notify {
		trayNotify("From "+name, preview(it))
	}
}

// GET /next: long poll for the next item this device hasn't had.
func (a *app) next(w http.ResponseWriter, r *http.Request) {
	dev := a.device(w, r)
	if dev == nil {
		return
	}
	a.devs.seen(dev, 1, via(r))
	a.events.notify()
	defer func() { a.devs.seen(dev, -1, ""); a.events.notifyLater() }()

	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if r.URL.Query().Get("session") != a.relay.session {
		after = a.relay.currentSeq() // new device or hub restarted: start from now
	}
	timeout := time.NewTimer(25 * time.Second)
	defer timeout.Stop()
	for {
		it, ch, latest := a.relay.next(after, dev.ID)
		w.Header().Set("X-Session", a.relay.session)
		if it != nil {
			w.Header().Set("X-Clip-Id", strconv.FormatInt(it.seq, 10))
			w.Header().Set("X-From-Name", url.QueryEscape(it.fromName))
			w.Header().Set("X-From-Type", it.fromType)
			ct := it.mime
			if ct == "text/plain" {
				ct = "text/plain; charset=utf-8"
			}
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Content-Length", strconv.Itoa(len(it.data)))
			_, _ = w.Write(it.data)
			return
		}
		select {
		case <-ch:
		case <-timeout.C:
			w.Header().Set("X-Clip-Id", strconv.FormatInt(latest, 10))
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			return
		}
	}
}

type devicesResp struct {
	HubID   string       `json:"hubId"`
	HubName string       `json:"hubName"`
	You     string       `json:"you"`
	Devices []DeviceView `json:"devices"`
	Link    string       `json:"link"`
}

// GET /devices: the device list, for any paired device.
func (a *app) devicesList(w http.ResponseWriter, r *http.Request) {
	dev := a.device(w, r)
	if dev == nil {
		return
	}
	cfg := a.set.get()
	writeJSON(w, devicesResp{
		HubID: cfg.HubID, HubName: a.hubName(), You: dev.ID,
		Devices: a.devs.views(cfg.HubID, a.hubName(), dev.ID),
		Link:    pairLink(cfg),
	})
}

// POST /devices/{id}/remove: any paired device may remove another (or itself).
func (a *app) deviceRemove(w http.ResponseWriter, r *http.Request) {
	dev := a.device(w, r)
	if dev == nil {
		return
	}
	id := r.PathValue("id")
	if id == a.set.get().HubID {
		http.Error(w, "the hub PC can't be removed", http.StatusBadRequest)
		return
	}
	if !a.devs.remove(id) {
		http.Error(w, "no such device", http.StatusNotFound)
		return
	}
	log.Printf("%s removed device %s", dev.Name, id)
	a.events.notify()
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) lanHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/pair", a.pair)
	mux.HandleFunc("GET /hello", a.hello)
	mux.HandleFunc("/ping", a.ping)
	mux.HandleFunc("/clip", a.clip)
	mux.HandleFunc("/next", a.next)
	mux.HandleFunc("GET /devices", a.devicesList)
	mux.HandleFunc("POST /devices/{id}/remove", a.deviceRemove)
	return mux
}

// ---------- discovery ----------

type discoveryReply struct {
	App  string `json:"app"`
	Name string `json:"name"`
	Port int    `json:"port"`
	V    string `json:"v"`
	Role string `json:"role"` // "hub" or "joined"
	ID   string `json:"id"`
}

// discovery answers "is there a ClipBridge here?" broadcasts.
func (a *app) discovery(port int) {
	pc, err := net.ListenPacket("udp4", fmt.Sprintf(":%d", port))
	if err != nil {
		log.Printf("Auto-discovery off: %v", err)
		return
	}
	buf := make([]byte, 512)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			continue
		}
		if string(buf[:n]) != "CLIPBRIDGE?" {
			continue
		}
		cfg := a.set.get()
		role := "hub"
		if cfg.Join != nil {
			role = "joined"
		}
		reply, _ := json.Marshal(discoveryReply{"clipbridge", a.hubName(), port, version, role, cfg.HubID})
		_, _ = pc.WriteTo(reply, addr)
	}
}

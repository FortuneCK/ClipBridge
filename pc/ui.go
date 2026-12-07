package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"
)

//go:embed ui.html
var uiHTML []byte

//go:embed icon.png
var iconPNG []byte

// ---------- live updates for the window (server-sent events) ----------

type broadcaster struct {
	mu   sync.Mutex
	subs map[chan string]struct{}
}

func newBroadcaster() *broadcaster { return &broadcaster{subs: map[chan string]struct{}{}} }

func (b *broadcaster) send(msg string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for c := range b.subs {
		select {
		case c <- msg:
		default:
		}
	}
}

func (b *broadcaster) notify() { b.send("state") }

func (b *broadcaster) notifyLater() { time.AfterFunc(36*time.Second, b.notify) }

func (b *broadcaster) notifyItem(it HistItem) {
	j, _ := json.Marshal(map[string]any{"id": it.ID, "device": it.Device, "preview": preview(it)})
	b.send("arrived " + string(j))
}

func (b *broadcaster) sub() chan string {
	c := make(chan string, 16)
	b.mu.Lock()
	b.subs[c] = struct{}{}
	b.mu.Unlock()
	return c
}

func (b *broadcaster) unsub(c chan string) {
	b.mu.Lock()
	delete(b.subs, c)
	b.mu.Unlock()
}

// ---------- window API (only reachable from this PC) ----------

type itemJSON struct {
	HistItem
	Truncated bool `json:"truncated,omitempty"`
}

const listTextLimit = 20000

func (a *app) state() map[string]any {
	items := a.hist.list()
	out := make([]itemJSON, len(items))
	for i, it := range items {
		j := itemJSON{HistItem: it}
		if r := []rune(it.Text); len(r) > listTextLimit {
			j.Text, j.Truncated = string(r[:listTextLimit]), true
		}
		j.Hash = ""
		out[i] = j
	}
	cfg := a.set.get()
	name := hostName()
	btState, btDetail := a.bt.get()
	mode := "hub"
	var devs []DeviceView
	var joinInfo map[string]any
	if cfg.Join != nil {
		mode = "joined"
		a.join.mu.Lock()
		joinInfo = map[string]any{
			"hubName":   cfg.Join.HubName,
			"host":      cfg.Join.Host,
			"connected": a.join.connected,
			"removed":   a.join.removed,
			"error":     a.join.err,
		}
		if a.join.remote != nil {
			devs = a.join.remote.Devices
		}
		a.join.mu.Unlock()
		if devs == nil {
			devs = []DeviceView{{ID: cfg.Join.HubID, Name: cfg.Join.HubName, Type: "pc", Hub: true, Online: false}}
		}
	} else {
		devs = a.devs.views(cfg.HubID, name, cfg.HubID)
	}
	return map[string]any{
		"version": version,
		"os":      runtime.GOOS,
		"items":   out,
		"settings": map[string]any{
			"sendToPhone":      cfg.SendToPhone,
			"acceptFromPhone":  cfg.AcceptFromPhone,
			"notify":           cfg.Notify,
			"bluetooth":        cfg.Bluetooth,
			"paused":           cfg.Paused,
			"startWithWindows": startupEnabled(),
			"startupSupported": startupSupported(),
			"tutorialSeen":     cfg.TutorialSeen,
		},
		"pairing": map[string]any{
			"addresses": lanAddresses(),
			"port":      cfg.Port,
			"code":      cfg.Code,
			"pcName":    name,
			"link":      pairLink(cfg),
		},
		"mode":     mode,
		"requests": a.approvals.list(),
		"bluetooth": map[string]any{
			"state":  btState,
			"detail": btDetail,
		},
		"devices": devs,
		"join":    joinInfo,
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func (a *app) uiHandler(uiURL string) http.Handler {
	mux := http.NewServeMux()
	port := strconv.Itoa(a.set.get().Port + 1)

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'")
		_, _ = w.Write(uiHTML)
	})
	mux.HandleFunc("GET /icon.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(iconPNG)
	})
	mux.HandleFunc("GET /api/qr.png", func(w http.ResponseWriter, r *http.Request) {
		code, err := qr.Encode(pairLink(a.set.get()), qr.M)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		code.Scale = 10
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(code.PNG())
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.state())
	})
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no streaming", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		c := a.events.sub()
		defer a.events.unsub(c)
		fmt.Fprint(w, ": hi\n\n")
		fl.Flush()
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case m := <-c:
				ev, data, _ := strings.Cut(m, " ")
				if data == "" {
					data = "1"
				}
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, data)
				fl.Flush()
			case <-tick.C:
				fmt.Fprint(w, ": ping\n\n")
				fl.Flush()
			case <-r.Context().Done():
				return
			}
		}
	})
	itemFrom := func(w http.ResponseWriter, r *http.Request) (HistItem, bool) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		it, ok := a.hist.get(id)
		if !ok {
			http.Error(w, "not found", 404)
		}
		return it, ok
	}
	mux.HandleFunc("GET /api/image/{id}", func(w http.ResponseWriter, r *http.Request) {
		if it, ok := itemFrom(w, r); ok && it.Kind == "image" {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "private, max-age=86400")
			http.ServeFile(w, r, a.hist.imagePath(it))
		}
	})
	mux.HandleFunc("GET /api/item/{id}/text", func(w http.ResponseWriter, r *http.Request) {
		if it, ok := itemFrom(w, r); ok {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(it.Text))
		}
	})
	mux.HandleFunc("POST /api/item/{id}/copy", func(w http.ResponseWriter, r *http.Request) {
		it, ok := itemFrom(w, r)
		if !ok {
			return
		}
		mime, data, err := a.hist.content(it)
		if err == nil {
			err = setClipboard(a.cb, mime, data)
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/item/{id}/send", func(w http.ResponseWriter, r *http.Request) {
		it, ok := itemFrom(w, r)
		if !ok {
			return
		}
		mime, data, err := a.hist.content(it)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		cfg := a.set.get()
		if cfg.Join != nil {
			go a.sendToHub(mime, data)
		} else {
			a.relay.push(logItem{mime: mime, data: data, origin: cfg.HubID, fromName: hostName(), fromType: "pc"})
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/item/{id}/delete", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		a.hist.remove(id)
		a.events.notify()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/clear", func(w http.ResponseWriter, r *http.Request) {
		a.hist.clear()
		a.events.notify()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]bool
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad json", 400)
			return
		}
		a.set.update(func(c *config) {
			for k, v := range in {
				switch k {
				case "sendToPhone":
					c.SendToPhone = v
				case "acceptFromPhone":
					c.AcceptFromPhone = v
				case "notify":
					c.Notify = v
				case "paused":
					c.Paused = v
				case "bluetooth":
					c.Bluetooth = v
				case "tutorialSeen":
					c.TutorialSeen = v
				}
			}
		})
		if _, ok := in["bluetooth"]; ok {
			go a.applyBluetooth()
		}
		if v, ok := in["startWithWindows"]; ok {
			if err := setStartup(v); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
		a.events.notify()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/newcode", func(w http.ResponseWriter, r *http.Request) {
		a.set.update(func(c *config) { c.Code = newCode() })
		a.events.notify()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/devices/{id}/remove", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var err error
		if a.set.get().Join != nil {
			err = a.removeViaHub(id)
		} else if !a.devs.remove(id) {
			err = fmt.Errorf("no such device")
		}
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		a.events.notify()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/requests/{id}/{answer}", func(w http.ResponseWriter, r *http.Request) {
		ans := r.PathValue("answer")
		if ans != "allow" && ans != "deny" {
			http.Error(w, "allow or deny", 400)
			return
		}
		if !a.approvals.answer(r.PathValue("id"), ans == "allow") {
			http.Error(w, "that request has gone (it may have timed out)", 404)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/discover", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.findHubs(a.set.get().Port))
	})
	mux.HandleFunc("POST /api/join", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Host string `json:"host"`
			Port int    `json:"port"`
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.Host) == "" {
			http.Error(w, "enter the other PC's address and pairing code", 400)
			return
		}
		if in.Port == 0 {
			in.Port = 8765
		}
		if err := a.joinHub(strings.TrimSpace(in.Host), in.Port, in.Code); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		a.events.notify()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/leave", func(w http.ResponseWriter, r *http.Request) {
		a.leaveHub()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/show", func(w http.ResponseWriter, r *http.Request) {
		go openWindow(uiURL)
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(204)
		go func() { time.Sleep(300 * time.Millisecond); a.quit() }()
	})

	// Only this PC may use the window API: check the Host header (blocks DNS
	// rebinding) and require a custom header on changes (blocks other sites
	// posting forms to it).
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, p, err := net.SplitHostPort(r.Host)
		if err != nil || p != port || (host != "127.0.0.1" && host != "localhost") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-ClipBridge") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

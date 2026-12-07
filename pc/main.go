// ClipBridge PC side: watches the PC clipboard, syncs it with the ClipBridge
// Android app over the local network, and keeps a history you can browse in
// its window.
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	_ "image/gif"
	_ "image/jpeg"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxBody = 25 << 20 // 25 MB
	version = "0.8"
)

var (
	errEmpty = errors.New("clipboard has no text or image")
	errSkip  = errors.New("clipboard content marked private by the app that copied it")
)

// ---------- config ----------

type config struct {
	Code            string   `json:"code"`
	Port            int      `json:"port"`
	SendToPhone     bool     `json:"sendToPhone"`
	AcceptFromPhone bool     `json:"acceptFromPhone"`
	Notify          bool     `json:"notify"`
	Paused          bool     `json:"paused"`
	HubID           string   `json:"hubId"`
	Bluetooth       bool     `json:"bluetooth"`
	TutorialSeen    bool     `json:"tutorialSeen"`
	Join            *joinCfg `json:"join,omitempty"`
}

func dataDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "clipbridge")
}

func newCode() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

type settings struct {
	mu  sync.Mutex
	c   config
	pth string
}

func loadSettings(reset bool, port int) *settings {
	return loadSettingsAt(filepath.Join(dataDir(), "config.json"), reset, port)
}

func loadSettingsAt(path string, reset bool, port int) *settings {
	s := &settings{pth: path}
	s.c = config{SendToPhone: true, AcceptFromPhone: true, Notify: true, Bluetooth: true}
	if b, err := os.ReadFile(s.pth); err == nil {
		_ = json.Unmarshal(b, &s.c)
	}
	if reset || s.c.Code == "" {
		s.c.Code = newCode()
	}
	if s.c.HubID == "" {
		s.c.HubID = randHex(6)
	}
	if port != 0 {
		s.c.Port = port
	}
	if s.c.Port == 0 {
		s.c.Port = 8765
	}
	s.save()
	return s
}

func (s *settings) get() config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.c
}

func (s *settings) update(f func(*config)) config {
	s.mu.Lock()
	f(&s.c)
	c := s.c
	s.mu.Unlock()
	s.save()
	return c
}

func (s *settings) save() {
	s.mu.Lock()
	b, _ := json.MarshalIndent(s.c, "", "  ")
	s.mu.Unlock()
	_ = os.MkdirAll(filepath.Dir(s.pth), 0o700)
	_ = os.WriteFile(s.pth, b, 0o600)
}

// ---------- app ----------

type app struct {
	set       *settings
	cb        clipboard
	relay     *relay
	devs      *devices
	hist      *history
	events    *broadcaster
	join      *joinState
	bt        *btStatus
	approvals *approvals
	uiURL     string
}

func newApp(set *settings, cb clipboard, dir string) *app {
	return &app{
		set:       set,
		cb:        cb,
		relay:     newRelay(),
		devs:      openDevices(filepath.Join(dir, "devices.json")),
		hist:      openHistory(filepath.Join(dir, "history")),
		events:    newBroadcaster(),
		join:      &joinState{refresh: make(chan struct{}, 1)},
		bt:        &btStatus{state: "off"},
		approvals: &approvals{},
	}
}

func codeMatches(got, want string) bool {
	got = strings.ToLower(strings.TrimSpace(got))
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func preview(it HistItem) string {
	if it.Kind == "image" {
		if it.W > 0 {
			return fmt.Sprintf("Image, %d by %d", it.W, it.H)
		}
		return "Image"
	}
	t := strings.Join(strings.Fields(it.Text), " ")
	if r := []rune(t); len(r) > 200 {
		t = string(r[:200]) + "…"
	}
	return t
}

func (a *app) watch() {
	last := a.cb.Seq()
	for {
		time.Sleep(350 * time.Millisecond)
		s := a.cb.Seq()
		if s == last {
			continue
		}
		last = s
		cfg := a.set.get()
		if cfg.Paused {
			continue
		}
		var mime string
		var data []byte
		var err error
		for try := 0; try < 5; try++ {
			mime, data, err = a.cb.Read()
			if err == nil || errors.Is(err, errEmpty) || errors.Is(err, errSkip) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if err != nil {
			if !errors.Is(err, errEmpty) && !errors.Is(err, errSkip) {
				log.Printf("Could not read PC clipboard: %v", err)
			}
			continue
		}
		if len(data) > maxBody {
			continue
		}
		if mime == "text/plain" {
			data = []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
			if strings.TrimSpace(string(data)) == "" {
				continue
			}
		}
		if !a.relay.isNew(mime, data) {
			continue
		}
		a.hist.add("pc", mime, data, "")
		if cfg.SendToPhone {
			if cfg.Join != nil {
				go a.sendToHub(mime, data)
			} else {
				a.relay.push(logItem{mime: mime, data: data, origin: cfg.HubID, fromName: a.hubName(), fromType: "pc"})
			}
		}
		a.events.notify()
	}
}

type lanAddr struct {
	IP    string `json:"ip"`
	Iface string `json:"iface"`
}

func lanAddresses() []lanAddr {
	var out []lanAddr
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLinkLocalUnicast() {
				continue
			}
			out = append(out, lanAddr{ip.String(), ifc.Name})
		}
	}
	// Most likely to work first: real Wi-Fi/Ethernet, then Tailscale, then
	// virtual adapters (Hyper-V, WSL, VirtualBox, VMware...).
	score := func(a lanAddr) int {
		n := strings.ToLower(a.Iface)
		for _, v := range []string{"vethernet", "virtualbox", "vmware", "wsl", "hyper-v", "docker", "bluetooth", "loopback", "vpn"} {
			if strings.Contains(n, v) {
				return 3
			}
		}
		ip := net.ParseIP(a.IP).To4()
		switch {
		case ip[0] == 100 && ip[1]&0xC0 == 64: // 100.64.0.0/10, Tailscale
			return 2
		case ip.IsPrivate():
			return 0
		}
		return 1
	}
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) < score(out[j]) })
	return out
}

// pairLink is what the QR code holds. The phone app opens it and tries each
// address in turn.
func pairLink(cfg config) string {
	var hosts []string
	for _, a := range lanAddresses() {
		hosts = append(hosts, a.IP)
	}
	name, _ := os.Hostname()
	q := url.Values{}
	q.Set("h", strings.Join(hosts, ","))
	q.Set("p", strconv.Itoa(cfg.Port))
	q.Set("c", cfg.Code)
	q.Set("n", name)
	q.Set("i", cfg.HubID)
	return "clipbridge://pair?" + q.Encode()
}

func main() {
	port := flag.Int("port", 0, "port to listen on (default 8765, remembered)")
	reset := flag.Bool("new-code", false, "make a new pairing code")
	background := flag.Bool("background", false, "start without opening the window")
	flag.Parse()

	_ = os.MkdirAll(dataDir(), 0o700)
	if f, err := os.OpenFile(filepath.Join(dataDir(), "log.txt"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		log.SetOutput(io.MultiWriter(f, os.Stderr))
	}
	log.SetFlags(log.Ldate | log.Ltime)

	set := loadSettings(*reset, *port)
	cfg := set.get()
	uiURL := fmt.Sprintf("http://127.0.0.1:%d/", cfg.Port+1)

	// One copy at a time: if the window port is taken, ClipBridge is already
	// running, so just show its window.
	uiLn, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", cfg.Port+1))
	if err != nil {
		allowForeground()
		req, _ := http.NewRequest("POST", uiURL+"api/show", nil)
		req.Header.Set("X-ClipBridge", "1")
		if resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req); err == nil && resp.StatusCode == 204 {
			return
		}
		openWindow(uiURL)
		return
	}
	lanLn, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		fatal(fmt.Sprintf("ClipBridge can't use port %d, another program is using it.\n\nRun it with -port 9000 (or another number) to pick a different port.", cfg.Port))
	}
	if err := clipInit(); err != nil {
		fatal("Clipboard not available: " + err.Error())
	}

	a := newApp(set, sysClipboard{}, dataDir())
	a.uiURL = uiURL
	go a.watch()
	go a.discovery(cfg.Port)
	a.startJoin()
	go a.applyBluetooth()

	go func() {
		srv := &http.Server{Handler: a.lanHandler(), ReadHeaderTimeout: 10 * time.Second}
		log.Fatal(srv.Serve(lanLn))
	}()
	go func() {
		srv := &http.Server{Handler: a.uiHandler(uiURL), ReadHeaderTimeout: 10 * time.Second}
		log.Fatal(srv.Serve(uiLn))
	}()

	log.Printf("ClipBridge %s running. Phone port %d, window %s", version, cfg.Port, uiURL)
	fmt.Println("ClipBridge is running. Window:", uiURL)
	if !*background {
		openWindow(uiURL)
	}
	runTray(trayActions{
		url:  uiURL,
		open: func() { openWindow(uiURL) },
		pause: func() bool {
			p := a.set.update(func(c *config) { c.Paused = !c.Paused }).Paused
			a.events.notify()
			return p
		},
		paused: func() bool { return a.set.get().Paused },
		quit:   func() { a.quit() },
	}) // blocks; returns only if there is no tray on this system
	select {}
}

func (a *app) quit() {
	trayRemove()
	os.Exit(0)
}

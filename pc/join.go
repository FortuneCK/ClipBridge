package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A PC can join another PC's hub instead of being a hub itself. It then sends
// its copies to the hub and receives everyone else's from it.

type joinCfg struct {
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Token   string `json:"token"`
	HubID   string `json:"hubId"`
	HubName string `json:"hubName"`
	MyID    string `json:"myId"`
}

type joinState struct {
	mu        sync.Mutex
	cancel    context.CancelFunc
	connected bool
	removed   bool
	err       string
	remote    *devicesResp
	refresh   chan struct{}
}

var errRemoved = errors.New("removed by the hub")

func hostName() string {
	n, _ := os.Hostname()
	if n == "" {
		n = "PC"
	}
	return n
}

func (j *joinCfg) base() string { return fmt.Sprintf("http://%s:%d", j.Host, j.Port) }

func hubRequest(ctx context.Context, j *joinCfg, method, path string, body io.Reader, ct string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, j.base()+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Token", j.Token)
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		resp.Body.Close()
		return nil, errRemoved
	}
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		resp.Body.Close()
		return nil, fmt.Errorf("%s", strings.TrimSpace(string(msg)))
	}
	return resp, nil
}

// joinHub pairs this PC with a hub using its pairing code.
func (a *app) joinHub(host string, port int, code string) error {
	if a.devs.count() > 0 {
		return errors.New("remove the devices paired with this PC first; they would stop syncing")
	}
	body, _ := json.Marshal(pairReq{Name: hostName(), Type: "pc"})
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://%s:%d/pair", host, port), bytes.NewReader(body))
	req.Header.Set("X-Code", strings.TrimSpace(code))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 6 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("can't reach %s: %v", host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return errors.New(strings.TrimSpace(string(msg)))
	}
	var pr pairResp
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		return err
	}
	if pr.HubID == a.set.get().HubID {
		return errors.New("that's this PC")
	}
	j := &joinCfg{Host: host, Port: port, Token: pr.Token, HubID: pr.HubID, HubName: pr.HubName, MyID: pr.ID}
	a.set.update(func(c *config) { c.Join = j })
	log.Printf("Joined %s at %s:%d", pr.HubName, host, port)
	a.startJoin()
	return nil
}

// leaveHub disconnects from the hub (and asks it to forget this PC).
func (a *app) leaveHub() {
	j := a.set.get().Join
	a.stopJoin()
	if j != nil && !a.join.isRemoved() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		if resp, err := hubRequest(ctx, j, "POST", "/devices/"+j.MyID+"/remove", nil, ""); err == nil {
			resp.Body.Close()
		}
		cancel()
	}
	a.set.update(func(c *config) { c.Join = nil })
	a.join.mu.Lock()
	a.join.removed, a.join.connected, a.join.err, a.join.remote = false, false, "", nil
	a.join.mu.Unlock()
	a.events.notify()
}

func (s *joinState) isRemoved() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removed
}

func (a *app) setJoinStatus(connected bool, err string) {
	a.join.mu.Lock()
	changed := a.join.connected != connected || a.join.err != err
	a.join.connected, a.join.err = connected, err
	a.join.mu.Unlock()
	if changed {
		a.events.notify()
	}
}

func (a *app) stopJoin() {
	a.join.mu.Lock()
	if a.join.cancel != nil {
		a.join.cancel()
		a.join.cancel = nil
	}
	a.join.mu.Unlock()
}

// startJoin runs the receive loop and the device-list refresher.
func (a *app) startJoin() {
	j := a.set.get().Join
	if j == nil {
		return
	}
	a.stopJoin()
	ctx, cancel := context.WithCancel(context.Background())
	a.join.mu.Lock()
	a.join.cancel = cancel
	a.join.removed = false
	a.join.mu.Unlock()
	go a.joinReceive(ctx, j)
	go a.joinDevices(ctx, j)
}

func (a *app) markRemoved() {
	a.join.mu.Lock()
	a.join.removed, a.join.connected = true, false
	a.join.err = "removed"
	a.join.mu.Unlock()
	a.stopJoin()
	a.events.notify()
	trayNotify("ClipBridge", "This PC was removed from the hub. Open ClipBridge to join again.")
}

func (a *app) joinReceive(ctx context.Context, j *joinCfg) {
	after, session := int64(0), ""
	backoff := time.Second
	for ctx.Err() == nil {
		rctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		resp, err := hubRequest(rctx, j, "GET", fmt.Sprintf("/next?after=%d&session=%s", after, url.QueryEscape(session)), nil, "")
		if err != nil {
			cancel()
			if errors.Is(err, errRemoved) {
				a.markRemoved()
				return
			}
			if ctx.Err() != nil {
				return
			}
			a.setJoinStatus(false, err.Error())
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		a.setJoinStatus(true, "")
		session = resp.Header.Get("X-Session")
		after, _ = strconv.ParseInt(resp.Header.Get("X-Clip-Id"), 10, 64)
		if resp.StatusCode == 200 {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
			mime := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
			name, _ := url.QueryUnescape(resp.Header.Get("X-From-Name"))
			typ := cleanType(resp.Header.Get("X-From-Type"))
			if mime == "text/plain" || mime == "image/png" {
				a.receive(mime, data, "", cleanName(name, j.HubName), typ)
			}
		}
		resp.Body.Close()
		cancel()
	}
}

// joinDevices keeps a copy of the hub's device list for the window.
func (a *app) joinDevices(ctx context.Context, j *joinCfg) {
	for {
		rctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		resp, err := hubRequest(rctx, j, "GET", "/devices", nil, "")
		if err == nil {
			var dr devicesResp
			a.setJoinStatus(true, "")
			if json.NewDecoder(resp.Body).Decode(&dr) == nil {
				a.join.mu.Lock()
				a.join.remote = &dr
				a.join.mu.Unlock()
				a.events.notify()
			}
			resp.Body.Close()
		} else if errors.Is(err, errRemoved) {
			cancel()
			a.markRemoved()
			return
		}
		cancel()
		select {
		case <-time.After(15 * time.Second):
		case <-ctx.Done():
			return
		case <-a.join.refresh:
		}
	}
}

// sendToHub passes a local copy on to the hub.
func (a *app) sendToHub(mime string, data []byte) {
	j := a.set.get().Join
	if j == nil || a.join.isRemoved() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := hubRequest(ctx, j, "POST", "/clip", bytes.NewReader(data), mime)
	if err != nil {
		if errors.Is(err, errRemoved) {
			a.markRemoved()
		} else {
			log.Printf("Couldn't send to %s: %v", j.HubName, err)
		}
		return
	}
	resp.Body.Close()
}

// removeViaHub asks the hub to remove a device (used from a joined PC's window).
func (a *app) removeViaHub(id string) error {
	j := a.set.get().Join
	if j == nil {
		return errors.New("not joined")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	resp, err := hubRequest(ctx, j, "POST", "/devices/"+url.PathEscape(id)+"/remove", nil, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	select {
	case a.join.refresh <- struct{}{}:
	default:
	}
	return nil
}

// ---------- finding hub PCs on the network ----------

type foundHub struct {
	IP   string `json:"ip"`
	Name string `json:"name"`
	Port int    `json:"port"`
	ID   string `json:"id"`
}

func broadcastAddrs() []net.IP {
	out := []net.IP{net.IPv4bcast}
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil {
				continue
			}
			ip, mask := ipn.IP.To4(), ipn.Mask
			if len(mask) == 16 {
				mask = mask[12:]
			}
			b := make(net.IP, 4)
			for i := range b {
				b[i] = ip[i] | ^mask[i]
			}
			out = append(out, b)
		}
	}
	return out
}

// findHubs asks the network for ClipBridge hubs (other than this PC).
func (a *app) findHubs(port int) []foundHub {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil
	}
	defer conn.Close()
	for i := 0; i < 2; i++ {
		for _, b := range broadcastAddrs() {
			_, _ = conn.WriteToUDP([]byte("CLIPBRIDGE?"), &net.UDPAddr{IP: b, Port: port})
		}
	}
	me := a.set.get().HubID
	seen := map[string]foundHub{}
	buf := make([]byte, 1024)
	end := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(end) {
		_ = conn.SetReadDeadline(end)
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		var r discoveryReply
		if json.Unmarshal(buf[:n], &r) != nil || r.App != "clipbridge" || r.Role == "joined" || r.ID == me {
			continue
		}
		key := r.ID
		if key == "" {
			key = from.IP.String()
		}
		if _, ok := seen[key]; !ok {
			seen[key] = foundHub{IP: from.IP.String(), Name: r.Name, Port: r.Port, ID: r.ID}
		}
	}
	out := make([]foundHub, 0, len(seen))
	for _, h := range seen {
		out = append(out, h)
	}
	return out
}

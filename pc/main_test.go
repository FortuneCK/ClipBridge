package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---------- simulated PCs and phones ----------

type testPC struct {
	a   *app
	cb  *memClipboard
	lan *httptest.Server
	ui  *httptest.Server
}

func newPC(t *testing.T) *testPC {
	dir := t.TempDir()
	set := loadSettingsAt(dir+"/config.json", false, 0)
	set.update(func(c *config) { c.Code = "abcd2345" })
	cb := &memClipboard{}
	a := newApp(set, cb, dir)
	go a.watch()
	pc := &testPC{a: a, cb: cb, lan: httptest.NewServer(a.lanHandler())}
	pc.ui = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "127.0.0.1:8766"
		a.uiHandler("").ServeHTTP(w, r)
	}))
	t.Cleanup(func() { a.stopJoin(); pc.lan.Close(); pc.ui.Close() })
	return pc
}

func (pc *testPC) hostPort() (string, int) {
	u, _ := url.Parse(pc.lan.URL)
	h, p, _ := net.SplitHostPort(u.Host)
	n, _ := strconv.Atoi(p)
	return h, n
}

func (pc *testPC) clipText() string {
	_, d, _ := pc.cb.Read()
	return string(d)
}

type testPhone struct {
	t       *testing.T
	base    string
	token   string
	id      string
	after   int64
	session string
}

func pairPhone(t *testing.T, hub *testPC, name, typ, code string) (*testPhone, int) {
	body, _ := json.Marshal(pairReq{Name: name, Type: typ})
	req, _ := http.NewRequest("POST", hub.lan.URL+"/pair", bytes.NewReader(body))
	req.Header.Set("X-Code", code)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, resp.StatusCode
	}
	var pr pairResp
	json.NewDecoder(resp.Body).Decode(&pr)
	return &testPhone{t: t, base: hub.lan.URL, token: pr.Token, id: pr.ID}, 200
}

func (p *testPhone) do(method, path, ct string, body []byte) *http.Response {
	req, _ := http.NewRequest(method, p.base+path, bytes.NewReader(body))
	req.Header.Set("X-Token", p.token)
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	return resp
}

func (p *testPhone) send(text string) int {
	return p.do("POST", "/clip", "text/plain; charset=utf-8", []byte(text)).StatusCode
}

// start begins a long poll (like the phone's background service).
func (p *testPhone) start() chan *http.Response {
	ch := make(chan *http.Response, 1)
	go func() {
		resp := p.do("GET", "/next?after="+strconv.FormatInt(p.after, 10)+"&session="+p.session, "", nil)
		if id, err := strconv.ParseInt(resp.Header.Get("X-Clip-Id"), 10, 64); err == nil {
			p.after = id
		}
		p.session = resp.Header.Get("X-Session")
		ch <- resp
	}()
	time.Sleep(250 * time.Millisecond)
	return ch
}

// prime makes the first (session-establishing) poll and then starts a real one.
func (p *testPhone) prime(hub *testPC) chan *http.Response {
	p.session = hub.a.relay.session
	p.after = hub.a.relay.currentSeq()
	return p.start()
}

type got struct {
	status int
	text   string
	from   string
	typ    string
}

func wait(t *testing.T, ch chan *http.Response, d time.Duration) *got {
	select {
	case resp := <-ch:
		b, _ := io.ReadAll(resp.Body)
		from, _ := url.QueryUnescape(resp.Header.Get("X-From-Name"))
		return &got{resp.StatusCode, string(b), from, resp.Header.Get("X-From-Type")}
	case <-time.After(d):
		return nil
	}
}

func uiPost(t *testing.T, pc *testPC, path, body string) int {
	r, _ := http.NewRequest("POST", pc.ui.URL+path, strings.NewReader(body))
	r.Header.Set("X-ClipBridge", "1")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

type uiState struct {
	Items    []HistItem
	Settings map[string]bool
	Mode     string
	Devices  []DeviceView
	Join     map[string]any
}

func getState(t *testing.T, pc *testPC) (st uiState) {
	resp, err := http.Get(pc.ui.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&st)
	return
}

// ---------- tests ----------

func TestPairingAndFanOut(t *testing.T) {
	hub := newPC(t)
	if _, code := pairPhone(t, hub, "Nope", "phone", "wrong"); code != 401 {
		t.Fatalf("wrong code got %d", code)
	}
	a, _ := pairPhone(t, hub, "Pixel 7", "phone", "ABCD2345 ")
	b, _ := pairPhone(t, hub, "Galaxy Tab", "tablet", "abcd2345")

	// old app versions (pairing code instead of a token) are told to update
	req, _ := http.NewRequest("GET", hub.lan.URL+"/next", nil)
	req.Header.Set("X-Code", "abcd2345")
	if r, _ := http.DefaultClient.Do(req); r.StatusCode != 401 {
		t.Fatalf("legacy request got %d", r.StatusCode)
	}

	chA, chB := a.prime(hub), b.prime(hub)
	// phone A -> hub clipboard + tablet B, not back to A
	if c := a.send("hello from A\nline 2"); c != 204 {
		t.Fatalf("send %d", c)
	}
	g := wait(t, chB, 3*time.Second)
	if g == nil || g.text != "hello from A\nline 2" || g.from != "Pixel 7" || g.typ != "phone" {
		t.Fatalf("B got %+v", g)
	}
	if hub.clipText() != "hello from A\r\nline 2" {
		t.Fatalf("hub clipboard %q", hub.clipText())
	}
	if wait(t, chA, 600*time.Millisecond) != nil {
		t.Fatal("A got its own item back")
	}
	// hub's own copy -> both
	chA = a.start()
	chB = b.start()
	hub.cb.WriteText("copied on hub")
	gA, gB := wait(t, chA, 3*time.Second), wait(t, chB, 3*time.Second)
	if gA == nil || gB == nil || gA.text != "copied on hub" || gB.text != "copied on hub" || gA.typ != "pc" {
		t.Fatalf("hub copy: A %+v B %+v", gA, gB)
	}
	st := getState(t, hub)
	if len(st.Items) != 2 || st.Items[1].Device != "Pixel 7" || st.Items[1].FromType != "phone" || st.Items[1].Source != "device" {
		t.Fatalf("history %+v", st.Items)
	}
	if len(st.Devices) != 3 || !st.Devices[0].Hub || st.Devices[2].Type != "tablet" {
		t.Fatalf("devices %+v", st.Devices)
	}
}

func TestRemoveDevice(t *testing.T) {
	hub := newPC(t)
	a, _ := pairPhone(t, hub, "Pixel 7", "phone", "abcd2345")
	b, _ := pairPhone(t, hub, "Old phone", "phone", "abcd2345")

	// a phone sees the list (hub first, itself marked)
	var dr devicesResp
	json.NewDecoder(a.do("GET", "/devices", "", nil).Body).Decode(&dr)
	if len(dr.Devices) != 3 || !dr.Devices[0].Hub || !dr.Devices[1].You || !strings.HasPrefix(dr.Link, "clipbridge://pair?") {
		t.Fatalf("devices %+v", dr)
	}
	// hub can't be removed
	if c := a.do("POST", "/devices/"+dr.HubID+"/remove", "", nil).StatusCode; c != 400 {
		t.Fatalf("remove hub got %d", c)
	}
	// remove B from the PC window
	if uiPost(t, hub, "/api/devices/"+b.id+"/remove", "") != 204 {
		t.Fatal("remove")
	}
	if c := b.send("x"); c != 401 {
		t.Fatalf("removed device send got %d", c)
	}
	// a phone removes itself
	if c := a.do("POST", "/devices/"+a.id+"/remove", "", nil).StatusCode; c != 204 {
		t.Fatalf("self remove %d", c)
	}
	if n := len(getState(t, hub).Devices); n != 1 {
		t.Fatalf("%d devices left", n)
	}
	// re-pairing an already-paired device replaces it rather than adding a second entry
	body, _ := json.Marshal(pairReq{Name: "Pixel 7", Type: "phone"})
	c0, _ := pairPhone(t, hub, "Tab", "tablet", "abcd2345")
	req, _ := http.NewRequest("POST", hub.lan.URL+"/pair", bytes.NewReader(body))
	req.Header.Set("X-Code", "abcd2345")
	req.Header.Set("X-Token", c0.token)
	http.DefaultClient.Do(req)
	if n := len(getState(t, hub).Devices); n != 2 {
		t.Fatalf("re-pair left %d devices", n)
	}
	if r, _ := http.Get(hub.lan.URL + "/hello"); r.StatusCode != 200 {
		t.Fatal("hello")
	}
	// devices survive a restart
	c, _ := pairPhone(t, hub, "New", "phone", "abcd2345")
	if openDevices(hub.a.devs.path).byToken(c.token) == nil {
		t.Fatal("pairing not saved")
	}
}

func TestPCJoinsHub(t *testing.T) {
	hub, pc := newPC(t), newPC(t)
	phone, _ := pairPhone(t, hub, "Pixel 7", "phone", "abcd2345")
	ch := phone.prime(hub)

	host, port := hub.hostPort()
	if err := pc.a.joinHub(host, port, "wrong"); err == nil {
		t.Fatal("joined with wrong code")
	}
	if code := uiPost(t, pc, "/api/join", `{"host":"`+host+`","port":`+strconv.Itoa(port)+`,"code":"abcd2345"}`); code != 204 {
		t.Fatalf("join got %d", code)
	}
	time.Sleep(500 * time.Millisecond)

	// copy on the joined PC -> hub clipboard and the phone
	pc.cb.WriteText("from second PC")
	g := wait(t, ch, 4*time.Second)
	if g == nil || g.text != "from second PC" || g.typ != "pc" {
		t.Fatalf("phone got %+v", g)
	}
	if hub.clipText() != "from second PC" {
		t.Fatalf("hub clipboard %q", hub.clipText())
	}
	// phone -> hub -> joined PC
	phone.send("from phone")
	deadline := time.Now().Add(4 * time.Second)
	for pc.clipText() != "from phone" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if pc.clipText() != "from phone" {
		t.Fatalf("joined PC clipboard %q", pc.clipText())
	}
	// hub copy -> joined PC
	hub.cb.WriteText("from hub")
	deadline = time.Now().Add(4 * time.Second)
	for pc.clipText() != "from hub" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if pc.clipText() != "from hub" {
		t.Fatalf("joined PC didn't get hub copy: %q", pc.clipText())
	}
	// joined PC history says where things came from, and shows the hub's devices
	time.Sleep(300 * time.Millisecond)
	st := getState(t, pc)
	if st.Mode != "joined" || len(st.Devices) != 3 {
		t.Fatalf("joined state %s %+v", st.Mode, st.Devices)
	}
	var sawPhone bool
	for _, it := range st.Items {
		if it.Text == "from phone" && it.Device == "Pixel 7" && it.FromType == "phone" {
			sawPhone = true
		}
	}
	if !sawPhone {
		t.Fatalf("history %+v", st.Items)
	}
	// a joined PC doesn't take pairings itself
	if _, code := pairPhone(t, pc, "x", "phone", "abcd2345"); code != 409 {
		t.Fatalf("pair on joined PC got %d", code)
	}
	// leave: the hub forgets it
	if uiPost(t, pc, "/api/leave", "") != 204 {
		t.Fatal("leave")
	}
	if n := len(getState(t, hub).Devices); n != 2 {
		t.Fatalf("hub still lists %d devices", n)
	}
	if getState(t, pc).Mode != "hub" {
		t.Fatal("still joined")
	}
}

func TestJoinedPCRemovedByHub(t *testing.T) {
	hub, pc := newPC(t), newPC(t)
	host, port := hub.hostPort()
	if err := pc.a.joinHub(host, port, "abcd2345"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	id := pc.a.set.get().Join.MyID
	uiPost(t, hub, "/api/devices/"+id+"/remove", "")
	pc.cb.WriteText("after removal") // triggers a send, which gets 401
	deadline := time.Now().Add(5 * time.Second)
	for !pc.a.join.isRemoved() && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if !pc.a.join.isRemoved() {
		t.Fatal("joined PC didn't notice removal")
	}
}

func TestImagesAndWindowAPI(t *testing.T) {
	hub := newPC(t)
	phone, _ := pairPhone(t, hub, "Pixel 7", "phone", "abcd2345")
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	img.Set(1, 1, color.NRGBA{200, 10, 20, 255})
	var buf bytes.Buffer
	png.Encode(&buf, img)
	if c := phone.do("POST", "/clip", "image/png", buf.Bytes()).StatusCode; c != 204 {
		t.Fatalf("image %d", c)
	}
	st := getState(t, hub)
	if len(st.Items) != 1 || st.Items[0].Kind != "image" || st.Items[0].W != 3 {
		t.Fatalf("%+v", st.Items)
	}
	id := strconv.FormatInt(st.Items[0].ID, 10)
	r, _ := http.Post(hub.ui.URL+"/api/item/"+id+"/copy", "", nil)
	if r.StatusCode != 403 {
		t.Fatalf("no-header post %d", r.StatusCode)
	}
	hub.cb.WriteText("something else")
	if uiPost(t, hub, "/api/item/"+id+"/copy", "") != 204 {
		t.Fatal("copy")
	}
	if m, d, _ := hub.cb.Read(); m != "image/png" || !bytes.Equal(d, buf.Bytes()) {
		t.Fatal("copy didn't set clipboard")
	}
	// "send to devices" reaches the phone that sent it, too (it's a deliberate resend)
	ch := phone.prime(hub)
	uiPost(t, hub, "/api/item/"+id+"/send", "")
	if g := wait(t, ch, 3*time.Second); g == nil || g.status != 200 {
		t.Fatalf("send to devices: %+v", g)
	}
	// pause refuses phone sends
	uiPost(t, hub, "/api/settings", `{"paused":true}`)
	if c := phone.send("x"); c != 403 {
		t.Fatalf("paused %d", c)
	}
	// history survives a restart
	if n := len(openHistory(hub.a.hist.dir).list()); n < 1 {
		t.Fatal("history not saved")
	}
}

func TestWindowRejectsOtherHosts(t *testing.T) {
	hub := newPC(t)
	h := hub.a.uiHandler("")
	for _, host := range []string{"evil.example:8766", "192.168.1.5:8766", "localhost:9999"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/state", nil)
		req.Host = host
		h.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Fatalf("host %s got %d", host, rec.Code)
		}
	}
}

func TestDiscovery(t *testing.T) {
	hub := newPC(t)
	go hub.a.discovery(48765)
	time.Sleep(200 * time.Millisecond)
	c, err := net.Dial("udp4", "127.0.0.1:48765")
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("CLIPBRIDGE?"))
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 512)
	n, err := c.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), `"role":"hub"`) {
		t.Fatalf("reply %q %v", buf[:n], err)
	}
}

func TestDIBRoundTrip(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 5, 3))
	img.Set(0, 0, color.NRGBA{255, 0, 0, 255})
	img.Set(4, 2, color.NRGBA{0, 0, 255, 128})
	back, err := dibToImage(imageToDIB(img))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]int{{0, 0}, {4, 2}, {2, 1}} {
		if back.At(p[0], p[1]) != img.At(p[0], p[1]) {
			t.Fatalf("pixel %v", p)
		}
	}
}

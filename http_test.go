package main

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type client struct {
	t  *testing.T
	hc *http.Client
}

type handlerTransport struct{ h http.Handler }

func (ht handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	ht.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

const base = "http://sg.test"

func newClient(t *testing.T, h http.Handler) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t, &http.Client{Transport: handlerTransport{h}, Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *client) do(method, path, origin string, kv ...string) (int, string, http.Header) {
	c.t.Helper()
	form := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		form.Set(kv[i], kv[i+1])
	}
	req, _ := http.NewRequest(method, base+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	resp, err := c.hc.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func (c *client) post(want int, path string, kv ...string) string {
	c.t.Helper()
	code, body, _ := c.do("POST", path, base, kv...)
	if code != want {
		c.t.Fatalf("POST %s = %d, want %d: %s", path, code, want, body)
	}
	return body
}

func (c *client) get(want int, path string) string {
	c.t.Helper()
	code, body, _ := c.do("GET", path, base)
	if code != want {
		c.t.Fatalf("GET %s = %d, want %d: %s", path, code, want, body)
	}
	return body
}

var versionRe = regexp.MustCompile(`state\?v=(\d+)`)

// twoPlayers returns a room with Ann and Bob in setup, and its path.
func twoPlayers(t *testing.T) (*App, http.Handler, *client, *client, string) {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	app, err := NewApp(store)
	if err != nil {
		t.Fatal(err)
	}
	h := app.Routes()
	ann, bob := newClient(t, h), newClient(t, h)
	_, _, hdr := ann.do("POST", "/create", base, "nickname", "Ann", "public", "1")
	room := hdr.Get("Location")
	if !strings.HasPrefix(room, "/r/") {
		t.Fatalf("create redirected to %q", room)
	}
	bob.post(http.StatusSeeOther, room+"/join", "nickname", "Bob")
	return app, h, ann, bob, room
}

func TestPlayARound(t *testing.T) {
	_, h, ann, bob, room := twoPlayers(t)
	ann.post(200, room+"/settings", "cats", "6", "rounds", "1")
	ann.post(400, room+"/settings", "cats", "7")
	page := ann.post(200, room+"/start", "round", "0")
	bob.post(409, room+"/start", "round", "0") // both tapped Start

	letter := regexp.MustCompile(`letter is ([A-Z])"`).FindStringSubmatch(page)[1]
	version := versionRe.FindStringSubmatch(page)[1]
	secret := letter + "secretanswer"
	ann.post(204, room+"/answers", "round", "1", "a0", secret)
	ann.post(409, room+"/answers", "round", "0", "a0", "stale")

	// Autosave, progress and late joiners must not redraw anyone's inputs.
	ann.post(200, room+"/done", "round", "1", "a0", secret, "done", "1")
	newClient(t, h).post(http.StatusSeeOther, room+"/join", "nickname", "Cat")
	bob.get(204, room+"/state?v="+version)
	if !strings.Contains(ann.get(200, room), secret) {
		t.Fatal("own answer lost on refresh")
	}
	for _, p := range []string{room, room + "/progress", room + "/state?v=0"} {
		if strings.Contains(bob.get(200, p), secret) {
			t.Fatalf("answer leaked before the review via %s", p)
		}
	}

	bob.post(200, room+"/finish", "round", "1", "a0", letter+"<b>ob")
	body := ann.get(200, room)
	if !strings.Contains(body, secret) || !strings.Contains(body, letter+"&lt;b&gt;ob") {
		t.Fatalf("review should show both answers, escaped: %s", body)
	}
	if strings.Contains(body, "Veto Ann") || !strings.Contains(body, "Veto Bob") {
		t.Fatal("Ann should be offered a veto on Bob only")
	}
	for i := range 6 {
		body = ann.post(200, room+"/review", "cat", string(rune('0'+i)))
	}
	if !strings.Contains(body, "Ann &amp; Bob tie!") {
		t.Fatalf("expected a tie: %s", body)
	}
	bob.post(200, room+"/reset", "round", "1")
	ann.post(409, room+"/reset", "round", "1")
}

func TestTimerEndsRoundWithSavedAnswers(t *testing.T) {
	app, _, ann, bob, room := twoPlayers(t)
	now := time.Now()
	app.now = func() time.Time { return now }
	ann.post(200, room+"/settings", "timer", "60")
	ann.post(200, room+"/start", "round", "0")
	now = now.Add(61 * time.Second)
	ann.post(204, room+"/answers", "round", "1", "a0", "last gasp")
	now = now.Add(2 * time.Second)
	if body := bob.get(200, room+"/state?v=0"); !strings.Contains(body, `data-phase="review"`) || !strings.Contains(body, "last gasp") {
		t.Fatal("round should be in review with the last save")
	}
	ann.post(409, room+"/answers", "round", "1", "a0", "too late")
}

func TestAccess(t *testing.T) {
	_, h, ann, _, room := twoPlayers(t)
	out := newClient(t, h)
	out.post(403, room+"/start", "round", "0")
	if body := out.get(200, room); strings.Contains(body, "Ann") {
		t.Fatal("outsiders should only see the join page")
	}
	out.post(409, room+"/join", "nickname", "ann") // name taken
	out.get(404, "/r/ZZZZ")
	if code, _, _ := ann.do("POST", room+"/start", "http://evil.test", "round", "0"); code != 403 {
		t.Fatalf("cross-site post = %d", code)
	}
	body := ann.get(200, room)
	u, _ := url.Parse(base)
	for _, c := range ann.hc.Jar.Cookies(u) {
		if c.Name == cookiePlayer && strings.Contains(body, c.Value) {
			t.Fatal("player id rendered in the page")
		}
	}
	if !strings.Contains(out.get(200, "/lobby"), room[3:]) {
		t.Fatal("public room missing from the lobby")
	}
	ann.post(200, room+"/settings", "public", "0")
	if strings.Contains(out.get(200, "/lobby"), room[3:]) {
		t.Fatal("private room in the lobby")
	}
	_, _, hdr := ann.do("POST", room+"/leave", base)
	if hdr.Get("HX-Redirect") != "/" {
		t.Fatal("leave should go home")
	}
}

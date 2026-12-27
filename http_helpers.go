package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

const (
	cookiePlayer = "sg_pid"
	cookieNick   = "sg_nick"
	codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ" // no I, L, O: easily confused
	codeLen      = 4
	maxNickLen   = 20
	cspHeader    = "default-src 'self'; style-src 'self' https://fonts.googleapis.com; font-src https://fonts.gstatic.com; script-src 'self'; img-src 'self' data:"
)

// ---------- errors ----------

type httpError struct {
	Status int
	Msg    string
}

func (e *httpError) Error() string { return e.Msg }

func forbidden(msg string) error  { return &httpError{http.StatusForbidden, msg} }
func badRequest(msg string) error { return &httpError{http.StatusBadRequest, msg} }

func (a *App) fail(w http.ResponseWriter, r *http.Request, err error) {
	var he *httpError
	switch {
	case errors.As(err, &he):
		http.Error(w, he.Msg, he.Status)
	case errors.Is(err, ErrRoomNotFound):
		w.Header().Set("HX-Redirect", "/")
		http.Error(w, "room not found", http.StatusNotFound)
	case errors.Is(err, ErrPhase), errors.Is(err, ErrFewPlayers), errors.Is(err, ErrOwnAnswer),
		errors.Is(err, ErrNotPlaying), errors.Is(err, ErrNoAnswer):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
		http.Error(w, "something went wrong", http.StatusInternalServerError)
	}
}

// ---------- identity ----------

func playerID(r *http.Request) string {
	c, err := r.Cookie(cookiePlayer)
	if err != nil || len(c.Value) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(c.Value); err != nil {
		return ""
	}
	return c.Value
}

func secureRequest(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func ensurePlayerID(w http.ResponseWriter, r *http.Request) string {
	if id := playerID(r); id != "" {
		return id
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	id := hex.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{
		Name: cookiePlayer, Value: id, Path: "/", MaxAge: 365 * 24 * 3600,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secureRequest(r),
	})
	return id
}

func rememberNick(w http.ResponseWriter, r *http.Request, nick string) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieNick, Value: url.QueryEscape(nick), Path: "/", MaxAge: 365 * 24 * 3600,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secureRequest(r),
	})
}

func savedNick(r *http.Request) string {
	c, err := r.Cookie(cookieNick)
	if err != nil {
		return ""
	}
	v, err := url.QueryUnescape(c.Value)
	if err != nil {
		return ""
	}
	nick, _ := cleanNick(v)
	return nick
}

func cleanNick(s string) (string, error) {
	if s = cleanText(s, maxNickLen); s == "" {
		return "", errors.New("Enter a name")
	}
	return s, nil
}

func normCode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if unicode.IsLetter(r) && r < 128 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func newCode() string {
	b := make([]byte, codeLen)
	for i := range b {
		b[i] = codeAlphabet[mrand.IntN(len(codeAlphabet))]
	}
	return string(b)
}

func newRNG() *mrand.Rand {
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		panic(err)
	}
	return mrand.New(mrand.NewChaCha8(seed))
}

// ---------- rendering & actions ----------

type pageData struct {
	AssetV string
	Error  string
	Nick   string
	Code   string
}

func (a *App) render(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := a.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, "something went wrong", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", cspHeader)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

// fragment renders the #game fragment for this viewer.
func (a *App) fragment(w http.ResponseWriter, r *http.Request, code, pid string) {
	rm, err := a.store.Room(r.Context(), code)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	v := buildView(rm, pid, a.assetV, a.nowMs())
	if v == nil { // not (or no longer) in the room
		w.Header().Set("HX-Redirect", "/r/"+code)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	a.render(w, http.StatusOK, "game", v)
}

type actionFunc func(rm *Room, me *Player, r *http.Request) error

// mutate authenticates the player and runs fn in a write transaction.
func (a *App) mutate(w http.ResponseWriter, r *http.Request, fn actionFunc) error {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		return badRequest("bad form")
	}
	code := normCode(r.PathValue("code"))
	a.expire(r.Context(), code)
	return a.store.Mutate(r.Context(), code, func(rm *Room) error {
		me := rm.State.player(playerID(r))
		if me == nil {
			return forbidden("Join the room first")
		}
		return fn(rm, me, r)
	})
}

// act wraps an action and answers with the redrawn game.
func (a *App) act(fn actionFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := a.mutate(w, r, fn); err != nil {
			a.fail(w, r, err)
			return
		}
		a.fragment(w, r, normCode(r.PathValue("code")), playerID(r))
	}
}

// expire ends the writing phase if the clock has run out. It runs on every
// poll and action, so the timer is enforced on the server only.
func (a *App) expire(ctx context.Context, code string) {
	_, dl, err := a.store.Peek(ctx, code)
	if err != nil || !expired(dl, a.nowMs()) {
		return
	}
	err = a.store.Mutate(ctx, code, func(rm *Room) error {
		if !rm.State.Expire(a.nowMs()) {
			return errNoChange
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrRoomNotFound) {
		log.Printf("expire %s: %v", code, err)
	}
}

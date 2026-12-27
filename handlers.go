package main

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"
)

const (
	lobbyMaxAge = 30 * time.Minute
	lobbyLimit  = 20
)

// ---------- getting into a room ----------

func (a *App) home(w http.ResponseWriter, r *http.Request) {
	a.render(w, http.StatusOK, "home.html", pageData{AssetV: a.assetV, Nick: savedNick(r)})
}

func (a *App) homeError(w http.ResponseWriter, status int, nick, code, msg string) {
	a.render(w, status, "home.html", pageData{AssetV: a.assetV, Nick: nick, Code: code, Error: msg})
}

func (a *App) lobby(w http.ResponseWriter, r *http.Request) {
	rooms, err := a.store.PublicRooms(r.Context(), a.now().Add(-lobbyMaxAge).Unix(), lobbyLimit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.render(w, http.StatusOK, "lobby", buildLobby(rooms))
}

func (a *App) create(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	nick, err := cleanNick(r.FormValue("nickname"))
	if err != nil {
		a.homeError(w, http.StatusBadRequest, "", "", err.Error())
		return
	}
	if !a.createLimiter.Allow(clientIP(r)) {
		a.homeError(w, http.StatusTooManyRequests, nick, "", "Too many rooms created recently. Please wait a few minutes.")
		return
	}
	st := NewState()
	if err := st.Join(ensurePlayerID(w, r), nick); err != nil {
		a.fail(w, r, err)
		return
	}
	for range 10 {
		code := newCode()
		err := a.store.CreateRoom(r.Context(), code, st, r.FormValue("public") == "1")
		switch {
		case isUniqueViolation(err):
			continue
		case errors.Is(err, ErrTooManyRooms):
			a.homeError(w, http.StatusServiceUnavailable, nick, "", "Too many active rooms right now. Please try again later.")
		case err != nil:
			a.fail(w, r, err)
		default:
			rememberNick(w, r, nick)
			http.Redirect(w, r, "/r/"+code, http.StatusSeeOther)
		}
		return
	}
	a.fail(w, r, errors.New("could not allocate a room code"))
}

func (a *App) joinByCode(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	code := normCode(r.FormValue("code"))
	a.join(w, r, code, func(status int, nick, msg string) { a.homeError(w, status, nick, code, msg) })
}

func (a *App) joinRoom(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	code := normCode(r.PathValue("code"))
	a.join(w, r, code, func(status int, nick, msg string) {
		a.render(w, status, "join.html", pageData{AssetV: a.assetV, Code: code, Nick: nick, Error: msg})
	})
}

func (a *App) join(w http.ResponseWriter, r *http.Request, code string, showErr func(status int, nick, msg string)) {
	nick, err := cleanNick(r.FormValue("nickname"))
	if err != nil {
		showErr(http.StatusBadRequest, "", err.Error())
		return
	}
	id := ensurePlayerID(w, r)
	a.expire(r.Context(), code)
	err = a.store.Mutate(r.Context(), code, func(rm *Room) error {
		rm.Quiet = rm.State.Phase == PhaseWriting
		if err := rm.State.Join(id, nick); err != nil {
			return &httpError{http.StatusConflict, err.Error()}
		}
		return nil
	})
	var he *httpError
	switch {
	case errors.Is(err, ErrRoomNotFound):
		showErr(http.StatusNotFound, nick, "No room with that code")
	case errors.As(err, &he):
		showErr(he.Status, nick, he.Msg)
	case err != nil:
		a.fail(w, r, err)
	default:
		rememberNick(w, r, nick)
		http.Redirect(w, r, "/r/"+code, http.StatusSeeOther)
	}
}

func (a *App) leave(w http.ResponseWriter, r *http.Request) {
	err := a.mutate(w, r, func(rm *Room, me *Player, _ *http.Request) error {
		writing := rm.State.Phase == PhaseWriting
		rm.State.Leave(me.ID)
		rm.Quiet = writing && rm.State.Phase == PhaseWriting
		return nil
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("HX-Redirect", "/")
	w.WriteHeader(http.StatusNoContent)
}

// ---------- viewing ----------

func (a *App) room(w http.ResponseWriter, r *http.Request) {
	code := normCode(r.PathValue("code"))
	a.expire(r.Context(), code)
	rm, err := a.store.Room(r.Context(), code)
	if errors.Is(err, ErrRoomNotFound) {
		a.homeError(w, http.StatusNotFound, savedNick(r), "", "No room with that code")
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	v := buildView(rm, playerID(r), a.assetV, a.nowMs())
	if v == nil {
		a.render(w, http.StatusOK, "join.html", pageData{AssetV: a.assetV, Code: code, Nick: savedNick(r)})
		return
	}
	a.render(w, http.StatusOK, "room.html", v)
}

// state is polled by every open page; 204 means nothing changed.
func (a *App) state(w http.ResponseWriter, r *http.Request) {
	code := normCode(r.PathValue("code"))
	a.expire(r.Context(), code)
	ver, _, err := a.store.Peek(r.Context(), code)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("v") == strconv.FormatInt(ver, 10) {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	a.fragment(w, r, code, playerID(r))
}

// progress is polled while writing: who's done, without touching the inputs.
func (a *App) progress(w http.ResponseWriter, r *http.Request) {
	rm, err := a.store.Room(r.Context(), normCode(r.PathValue("code")))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	v := buildView(rm, playerID(r), a.assetV, a.nowMs())
	if v == nil || v.Phase != PhaseWriting {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	a.render(w, http.StatusOK, "progress", v)
}

// ---------- setup ----------

func (a *App) doSettings(rm *Room, _ *Player, r *http.Request) error {
	if rm.State.Phase != PhaseSetup {
		return ErrPhase
	}
	set := func(name string, choices []int, dst *int) error {
		raw := r.PostFormValue(name)
		if raw == "" {
			return nil
		}
		n, err := strconv.Atoi(raw)
		if err != nil || !slices.Contains(choices, n) {
			return badRequest("Pick one of the options")
		}
		*dst = n
		return nil
	}
	if v := r.PostFormValue("public"); v != "" {
		rm.Public = v == "1"
	}
	st := &rm.State.Settings
	return errors.Join(
		set("timer", timerChoices, &st.Timer),
		set("cats", catChoices, &st.Cats),
		set("rounds", roundChoices, &st.Rounds),
	)
}

func (a *App) doHouseAdd(rm *Room, me *Player, r *http.Request) error {
	if rm.State.Phase != PhaseSetup {
		return ErrPhase
	}
	if err := rm.State.AddHouse(me.Nick, r.PostFormValue("text")); err != nil {
		return badRequest(err.Error())
	}
	return nil
}

func (a *App) doHouseRemove(rm *Room, _ *Player, r *http.Request) error {
	if rm.State.Phase != PhaseSetup {
		return ErrPhase
	}
	num := formInt(r, "num")
	rm.State.House = slices.DeleteFunc(rm.State.House, func(h HouseCat) bool { return h.Num == num })
	return nil
}

// doStart starts the first or next round. The round number the player was
// looking at guards against two people starting at once.
func (a *App) doStart(rm *Room, _ *Player, r *http.Request) error {
	if formInt(r, "round") != rm.State.Round {
		return ErrPhase
	}
	return rm.State.StartRound(newRNG(), a.nowMs())
}

func (a *App) doReset(rm *Room, _ *Player, r *http.Request) error {
	if rm.State.Phase == PhaseSetup || formInt(r, "round") != rm.State.Round {
		return ErrPhase
	}
	rm.State.Reset()
	return nil
}

// ---------- writing ----------

// readAnswers saves whatever answers came with the form.
func readAnswers(rm *Room, me *Player, r *http.Request) error {
	answers := make([]string, len(rm.State.Cats))
	for i := range answers {
		answers[i] = r.PostFormValue("a" + strconv.Itoa(i))
	}
	return rm.State.Save(me, formInt(r, "round"), answers)
}

func (a *App) saveAnswers(w http.ResponseWriter, r *http.Request) {
	err := a.mutate(w, r, func(rm *Room, me *Player, r *http.Request) error {
		rm.Quiet = true
		return readAnswers(rm, me, r)
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) done(w http.ResponseWriter, r *http.Request) {
	finished := false
	err := a.mutate(w, r, func(rm *Room, me *Player, r *http.Request) error {
		if err := readAnswers(rm, me, r); err != nil {
			return err
		}
		if err := rm.State.SetDone(me, r.PostFormValue("done") == "1"); err != nil {
			return err
		}
		finished = rm.State.Phase != PhaseWriting
		rm.Quiet = !finished
		return nil
	})
	switch {
	case err != nil:
		a.fail(w, r, err)
	case finished: // that was the last person: show the review straight away
		w.Header().Set("HX-Retarget", "#game")
		a.fragment(w, r, normCode(r.PathValue("code")), playerID(r))
	default:
		a.progress(w, r)
	}
}

// doFinish ends writing for everyone, for when someone has wandered off.
func (a *App) doFinish(rm *Room, me *Player, r *http.Request) error {
	if err := readAnswers(rm, me, r); err != nil {
		return err
	}
	rm.State.finishWriting()
	return nil
}

// ---------- review ----------

func (a *App) doVeto(rm *Room, me *Player, r *http.Request) error {
	return rm.State.Veto(me, formInt(r, "cat"), formInt(r, "player"))
}

func (a *App) doReview(rm *Room, _ *Player, r *http.Request) error {
	return rm.State.Step(formInt(r, "cat"), r.PostFormValue("back") == "1")
}

func formInt(r *http.Request, name string) int {
	n, err := strconv.Atoi(r.PostFormValue(name))
	if err != nil {
		return -1
	}
	return n
}

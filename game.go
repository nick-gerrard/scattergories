package main

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Pure game rules: no database, no HTTP. A room's whole State is stored as one
// JSON blob, so everything here can be tested directly.

type Phase string

const (
	PhaseSetup   Phase = "setup"   // choosing settings, adding house categories
	PhaseWriting Phase = "writing" // letter is showing, everyone is writing
	PhaseReview  Phase = "review"  // going through answers one category at a time
	PhaseScores  Phase = "scores"  // round (or game) totals
)

const (
	letters       = "ABCDEFGHIJKLMNOPRSTW" // the hard ones (Q U V X Y Z) are left out
	minPlayers    = 2
	maxPlayers    = 16
	maxAnswerLen  = 60
	maxCatLen     = 70
	maxHouseCats  = 60
	deadlineGrace = 2000 // ms after the buzzer in which last keystrokes still land
)

var (
	timerChoices = []int{60, 90, 120, 180, 0}
	catChoices   = []int{6, 8, 10, 12}
	roundChoices = []int{1, 3, 5}
)

var (
	ErrPhase      = errors.New("The game has moved on")
	ErrFewPlayers = errors.New("You need at least 2 players")
	ErrOwnAnswer  = errors.New("You can't veto your own answer")
	ErrNotPlaying = errors.New("You're in from the next round")
	ErrNoAnswer   = errors.New("There's nothing to veto there")
)

type Settings struct {
	Timer  int `json:"timer"` // seconds; 0 = no timer
	Cats   int `json:"cats"`
	Rounds int `json:"rounds"`
}

type Player struct {
	ID         string   `json:"id"`  // secret cookie value: never render it
	Num        int      `json:"num"` // public handle used in forms
	Nick       string   `json:"nick"`
	Score      int      `json:"score"`
	RoundScore int      `json:"round_score"`
	Playing    bool     `json:"playing"` // false for people who joined mid-review
	Done       bool     `json:"done"`
	Answers    []string `json:"answers,omitempty"`
}

func (p *Player) answer(cat int) string {
	if cat < 0 || cat >= len(p.Answers) {
		return ""
	}
	return p.Answers[cat]
}

// took reports whether the player actually took part in this round's writing.
// Someone whose phone died shouldn't count towards the veto majority.
func (p *Player) took() bool {
	return p.Playing && (p.Done || slices.ContainsFunc(p.Answers, func(s string) bool { return s != "" }))
}

type HouseCat struct {
	Num  int    `json:"num"`
	Text string `json:"text"`
	By   string `json:"by"`
}

type State struct {
	Phase       Phase            `json:"phase"`
	Settings    Settings         `json:"settings"`
	Players     []*Player        `json:"players"`
	NextNum     int              `json:"next_num"`
	Round       int              `json:"round"`
	Letter      string           `json:"letter"`
	Cats        []string         `json:"cats"`
	Review      int              `json:"review"`   // category being reviewed
	Deadline    int64            `json:"deadline"` // unix ms; 0 = none
	Vetoes      map[string][]int `json:"vetoes"`   // "cat:player num" -> voter nums
	House       []HouseCat       `json:"house"`
	UsedLetters string           `json:"used_letters"`
	UsedCats    []string         `json:"used_cats"`
}

func NewState() *State {
	return &State{Phase: PhaseSetup, Settings: Settings{Timer: 120, Cats: 8, Rounds: 3}}
}

func (s *State) num() int { s.NextNum++; return s.NextNum }

func (s *State) player(id string) *Player {
	for _, p := range s.Players {
		if id != "" && p.ID == id {
			return p
		}
	}
	return nil
}

func (s *State) byNum(num int) *Player {
	for _, p := range s.Players {
		if p.Num == num {
			return p
		}
	}
	return nil
}

func (s *State) playing() (out []*Player) {
	for _, p := range s.Players {
		if p.Playing {
			out = append(out, p)
		}
	}
	return
}

func (s *State) Join(id, nick string) error {
	for _, p := range s.Players {
		if p.ID != id && strings.EqualFold(p.Nick, nick) {
			return errors.New("Someone in there already has that name")
		}
	}
	if p := s.player(id); p != nil {
		p.Nick = nick
		return nil
	}
	if len(s.Players) >= maxPlayers {
		return errors.New("That room is full")
	}
	p := &Player{ID: id, Num: s.num(), Nick: nick}
	if s.Phase == PhaseWriting {
		p.Playing, p.Answers = true, make([]string, len(s.Cats))
	}
	s.Players = append(s.Players, p)
	return nil
}

func (s *State) Leave(id string) {
	s.Players = slices.DeleteFunc(s.Players, func(p *Player) bool { return p.ID == id })
	s.finishIfAllDone()
}

// ---------- rounds ----------

func (s *State) StartRound(rng *rand.Rand, nowMs int64) error {
	switch {
	case s.Phase != PhaseSetup && s.Phase != PhaseScores, s.GameOver():
		return ErrPhase
	case len(s.Players) < minPlayers:
		return ErrFewPlayers
	}
	s.Round++
	s.Letter = s.drawLetter(rng)
	s.Cats = s.drawCats(rng)
	s.Vetoes = map[string][]int{}
	s.Review = 0
	for _, p := range s.Players {
		p.Playing, p.Done, p.RoundScore = true, false, 0
		p.Answers = make([]string, len(s.Cats))
	}
	s.Phase = PhaseWriting
	s.Deadline = 0
	if s.Settings.Timer > 0 {
		s.Deadline = nowMs + int64(s.Settings.Timer)*1000
	}
	return nil
}

// drawLetter avoids repeats until every letter has come up.
func (s *State) drawLetter(rng *rand.Rand) string {
	if len(s.UsedLetters) >= len(letters) {
		s.UsedLetters = ""
	}
	var left []string
	for _, l := range letters {
		if !strings.ContainsRune(s.UsedLetters, l) {
			left = append(left, string(l))
		}
	}
	l := left[rng.IntN(len(left))]
	s.UsedLetters += l
	return l
}

// drawCats picks the round's categories: unused house categories first, then
// the built-in list, in shuffled order.
func (s *State) drawCats(rng *rand.Rand) []string {
	pick := make([]string, 0, s.Settings.Cats)
	take := func(pool []string) {
		for _, i := range rng.Perm(len(pool)) {
			if len(pick) == s.Settings.Cats {
				return
			}
			if !slices.Contains(s.UsedCats, pool[i]) && !slices.Contains(pick, pool[i]) {
				pick = append(pick, pool[i])
			}
		}
	}
	house := make([]string, len(s.House))
	for i, h := range s.House {
		house[i] = h.Text
	}
	take(house)
	take(categories)
	if len(pick) < s.Settings.Cats { // been through everything: start over
		s.UsedCats = nil
		take(categories)
	}
	rng.Shuffle(len(pick), func(i, j int) { pick[i], pick[j] = pick[j], pick[i] })
	s.UsedCats = append(s.UsedCats, pick...)
	return pick
}

// Save stores a player's answers. round guards against a late save from the
// previous round landing in this one.
func (s *State) Save(p *Player, round int, answers []string) error {
	if s.Phase != PhaseWriting || round != s.Round {
		return ErrPhase
	}
	for i := range p.Answers {
		if i < len(answers) {
			p.Answers[i] = cleanText(answers[i], maxAnswerLen)
		}
	}
	return nil
}

func (s *State) SetDone(p *Player, done bool) error {
	if s.Phase != PhaseWriting {
		return ErrPhase
	}
	p.Done = done
	s.finishIfAllDone()
	return nil
}

func (s *State) finishIfAllDone() {
	ps := s.playing()
	if s.Phase == PhaseWriting && len(ps) > 0 && !slices.ContainsFunc(ps, func(p *Player) bool { return !p.Done }) {
		s.finishWriting()
	}
}

func (s *State) finishWriting() {
	s.Phase, s.Review, s.Deadline = PhaseReview, 0, 0
}

// Expire ends the writing phase once the buzzer (plus grace) has passed.
func (s *State) Expire(nowMs int64) bool {
	if s.Phase != PhaseWriting || !expired(s.Deadline, nowMs) {
		return false
	}
	s.finishWriting()
	return true
}

func expired(deadline, nowMs int64) bool { return deadline > 0 && nowMs > deadline+deadlineGrace }

// ---------- judging ----------

type Verdict string

const (
	VerdictOK     Verdict = "ok"
	VerdictBlank  Verdict = "blank"
	VerdictLetter Verdict = "letter" // wrong first letter
	VerdictRepeat Verdict = "repeat" // same player already used it this round
	VerdictDupe   Verdict = "dupe"   // someone else wrote it too
	VerdictVetoed Verdict = "vetoed" // the table voted it down
)

func (s *State) Judge(p *Player, cat int) Verdict {
	key := answerKey(p.answer(cat))
	switch {
	case key == "":
		return VerdictBlank
	case !strings.HasPrefix(key, strings.ToLower(s.Letter)):
		return VerdictLetter
	}
	for i := range cat {
		if answerKey(p.answer(i)) == key {
			return VerdictRepeat
		}
	}
	for _, o := range s.playing() {
		if o != p && answerKey(o.answer(cat)) == key {
			return VerdictDupe
		}
	}
	if votes, voters := s.VetoCount(p, cat); votes*2 > voters {
		return VerdictVetoed
	}
	return VerdictOK
}

func vetoKey(cat, num int) string { return strconv.Itoa(cat) + ":" + strconv.Itoa(num) }

// VetoCount returns the veto votes against p's answer and how many people
// could vote (everyone who took part, except p).
func (s *State) VetoCount(p *Player, cat int) (votes, voters int) {
	for _, o := range s.playing() {
		if o == p || !o.took() {
			continue
		}
		voters++
		if slices.Contains(s.Vetoes[vetoKey(cat, p.Num)], o.Num) {
			votes++
		}
	}
	return
}

// Veto toggles me's vote against a player's answer in the current category.
func (s *State) Veto(me *Player, cat, target int) error {
	if s.Phase != PhaseReview || cat != s.Review {
		return ErrPhase
	}
	if !me.took() {
		return ErrNotPlaying
	}
	p := s.byNum(target)
	if p == nil || !p.Playing {
		return ErrNoAnswer
	}
	if p == me {
		return ErrOwnAnswer
	}
	if v := s.Judge(p, cat); v != VerdictOK && v != VerdictVetoed {
		return ErrNoAnswer
	}
	k := vetoKey(cat, target)
	if i := slices.Index(s.Vetoes[k], me.Num); i >= 0 {
		s.Vetoes[k] = slices.Delete(s.Vetoes[k], i, i+1)
		return nil
	}
	if s.Vetoes == nil {
		s.Vetoes = map[string][]int{}
	}
	s.Vetoes[k] = append(s.Vetoes[k], me.Num)
	return nil
}

// Step moves the review forward or back. from is the category the player was
// looking at, so two people tapping Next together only advance once.
func (s *State) Step(from int, back bool) error {
	if s.Phase != PhaseReview || from != s.Review {
		return ErrPhase
	}
	switch {
	case back && s.Review > 0:
		s.Review--
	case !back && s.Review < len(s.Cats)-1:
		s.Review++
	case !back:
		for _, p := range s.playing() {
			p.RoundScore = 0
			for c := range s.Cats {
				if s.Judge(p, c) == VerdictOK {
					p.RoundScore++
				}
			}
			p.Score += p.RoundScore
		}
		s.Phase = PhaseScores
	}
	return nil
}

func (s *State) GameOver() bool { return s.Phase == PhaseScores && s.Round >= s.Settings.Rounds }

// Reset goes back to setup for a fresh game with the same people. Used letters
// and categories are remembered so a rematch doesn't repeat them.
func (s *State) Reset() {
	s.Phase, s.Round, s.Review, s.Deadline = PhaseSetup, 0, 0, 0
	s.Letter, s.Cats, s.Vetoes = "", nil, nil
	for _, p := range s.Players {
		p.Score, p.RoundScore, p.Playing, p.Done, p.Answers = 0, 0, false, false, nil
	}
}

func (s *State) AddHouse(by, text string) error {
	text = cleanText(text, maxCatLen)
	if text == "" {
		return errors.New("Write a category first")
	}
	if len(s.House) >= maxHouseCats {
		return errors.New("That's plenty of house categories")
	}
	same := func(t string) bool { return strings.EqualFold(t, text) }
	if slices.ContainsFunc(s.House, func(h HouseCat) bool { return same(h.Text) }) || slices.ContainsFunc(categories, same) {
		return errors.New("That one's already in the pile")
	}
	s.House = append(s.House, HouseCat{Num: s.num(), Text: text, By: by})
	return nil
}

// ---------- text ----------

func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max]))
	}
	return s
}

var foldAccents = strings.NewReplacer(
	"à", "a", "á", "a", "â", "a", "ã", "a", "ä", "a", "å", "a", "æ", "ae", "ç", "c",
	"è", "e", "é", "e", "ê", "e", "ë", "e", "ì", "i", "í", "i", "î", "i", "ï", "i", "ñ", "n",
	"ò", "o", "ó", "o", "ô", "o", "õ", "o", "ö", "o", "ø", "o", "ù", "u", "ú", "u", "û", "u", "ü", "u",
)

// answerKey is the form answers are compared in: lower case, no accents,
// punctuation or spaces, and no leading "a", "an" or "the".
func answerKey(s string) string {
	words := strings.Fields(foldAccents.Replace(strings.ToLower(s)))
	if len(words) > 1 && (words[0] == "a" || words[0] == "an" || words[0] == "the") {
		words = words[1:]
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, strings.Join(words, ""))
}

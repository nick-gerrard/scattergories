package main

import (
	"cmp"
	"fmt"
	"slices"
)

// RoomView is everything one player's page shows. Other people's answers only
// go in once the review reaches them, and player IDs (secret) never do.
type RoomView struct {
	AssetV  string
	Code    string
	Version int64
	Public  bool
	Phase   Phase
	Round   int
	Rounds  int
	Letter  string
	Me      PersonView
	People  []PersonView // join order

	// setup
	Options  []OptionView
	House    []HouseCat
	CanStart bool

	// writing
	Sheet    []LineView
	Deadline int64
	Now      int64
	DoneN    int
	PlayingN int

	// review
	Cat     int
	CatNum  int
	CatN    int
	CatText string
	Answers []AnswerView
	Last    bool

	// scores
	Standings []PersonView // best first
	Over      bool
	Winners   []string
}

type PersonView struct {
	Num, Score, RoundScore, Rank int
	Nick                         string
	You, Done, Playing           bool
}

type OptionView struct {
	Label, Name string
	Choices     []ChoiceView
}

type ChoiceView struct {
	Value int
	Label string
	On    bool
}

type LineView struct {
	I, Num       int
	Text, Answer string
}

type AnswerView struct {
	Num     int
	Nick    string
	You     bool
	Text    string
	Verdict Verdict
	Note    string
	CanVeto bool
	MyVeto  bool
	Votes   int
	Voters  int
}

var verdictNotes = map[Verdict]string{
	VerdictOK:     "+1",
	VerdictBlank:  "Nothing",
	VerdictLetter: "Wrong letter",
	VerdictRepeat: "Already used",
	VerdictDupe:   "Matched",
	VerdictVetoed: "Vetoed",
}

func timerLabel(n int) string {
	if n == 0 {
		return "Off"
	}
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

func option(label, name string, choices []int, cur int, show func(int) string) OptionView {
	o := OptionView{Label: label, Name: name}
	for _, c := range choices {
		o.Choices = append(o.Choices, ChoiceView{c, show(c), c == cur})
	}
	return o
}

// buildView returns nil when pid isn't in the room.
func buildView(rm *Room, pid, assetV string, nowMs int64) *RoomView {
	s := rm.State
	me := s.player(pid)
	if me == nil {
		return nil
	}
	v := &RoomView{
		AssetV: assetV, Code: rm.Code, Version: rm.Version, Public: rm.Public,
		Phase: s.Phase, Round: s.Round, Rounds: s.Settings.Rounds, Letter: s.Letter, Over: s.GameOver(),
	}
	for _, p := range s.Players {
		pv := PersonView{Num: p.Num, Score: p.Score, RoundScore: p.RoundScore, Nick: p.Nick, You: p == me, Done: p.Done, Playing: p.Playing}
		v.People = append(v.People, pv)
		if p == me {
			v.Me = pv
		}
		if p.Playing {
			v.PlayingN++
			if p.Done {
				v.DoneN++
			}
		}
	}

	switch s.Phase {
	case PhaseSetup:
		plain := func(n int) string { return fmt.Sprint(n) }
		v.Options = []OptionView{
			option("Timer", "timer", timerChoices, s.Settings.Timer, timerLabel),
			option("Categories", "cats", catChoices, s.Settings.Cats, plain),
			option("Rounds", "rounds", roundChoices, s.Settings.Rounds, plain),
		}
		v.House = s.House
		v.CanStart = len(s.Players) >= minPlayers
	case PhaseWriting:
		v.Deadline, v.Now = s.Deadline, nowMs
		for i, c := range s.Cats {
			v.Sheet = append(v.Sheet, LineView{I: i, Num: i + 1, Text: c, Answer: me.answer(i)})
		}
	case PhaseReview:
		v.Cat, v.CatNum, v.CatN, v.CatText = s.Review, s.Review+1, len(s.Cats), s.Cats[s.Review]
		v.Last = v.CatNum == v.CatN
		for _, p := range s.playing() {
			ver := s.Judge(p, s.Review)
			av := AnswerView{Num: p.Num, Nick: p.Nick, You: p == me, Text: p.answer(s.Review), Verdict: ver, Note: verdictNotes[ver]}
			if ver == VerdictOK || ver == VerdictVetoed {
				av.Votes, av.Voters = s.VetoCount(p, s.Review)
				av.CanVeto = p != me && me.took()
				av.MyVeto = slices.Contains(s.Vetoes[vetoKey(s.Review, p.Num)], me.Num)
			}
			v.Answers = append(v.Answers, av)
		}
	case PhaseScores:
		v.Standings = slices.Clone(v.People)
		slices.SortStableFunc(v.Standings, func(a, b PersonView) int { return cmp.Compare(b.Score, a.Score) })
		for i := range v.Standings {
			p := &v.Standings[i]
			p.Rank = i + 1
			if i > 0 && p.Score == v.Standings[i-1].Score {
				p.Rank = v.Standings[i-1].Rank
			}
			if p.Rank == 1 {
				v.Winners = append(v.Winners, p.Nick)
			}
		}
	}
	return v
}

type LobbyRow struct {
	Code, Status string
	Players      int
}

func buildLobby(rooms []*Room) []LobbyRow {
	var out []LobbyRow
	for _, rm := range rooms {
		if len(rm.State.Players) == 0 {
			continue
		}
		status := "Waiting to start"
		if rm.State.Round > 0 {
			status = fmt.Sprintf("Round %d of %d", rm.State.Round, rm.State.Settings.Rounds)
		}
		out = append(out, LobbyRow{rm.Code, status, len(rm.State.Players)})
	}
	return out
}

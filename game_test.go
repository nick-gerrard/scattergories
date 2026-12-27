package main

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func rng(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, seed+1)) }

// reviewing returns a room in review with letter B, one row of answers per player.
func reviewing(rows ...[]string) *State {
	s := NewState()
	for i, row := range rows {
		s.Join(string(rune('a'+i)), "P"+string(rune('1'+i)))
		s.Players[i].Playing, s.Players[i].Answers = true, row
		s.Cats = make([]string, len(row))
	}
	s.Phase, s.Round, s.Letter = PhaseReview, 1, "B"
	return s
}

func TestAnswerKey(t *testing.T) {
	for in, want := range map[string]string{
		"The Beatles": "beatles", "beatles!": "beatles", "A Bug's Life": "bugslife",
		"Beyoncé": "beyonce", "A": "a", "  ": "", "The": "the", "An Apple": "apple",
	} {
		if got := answerKey(in); got != want {
			t.Errorf("answerKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestVerdicts(t *testing.T) {
	s := reviewing(
		[]string{"Bear", "Banana", "bear"},
		[]string{"Cat", "the banana!", ""},
	)
	p, q := s.Players[0], s.Players[1]
	for _, c := range []struct {
		p    *Player
		cat  int
		want Verdict
	}{
		{p, 0, VerdictOK}, {q, 0, VerdictLetter},
		{p, 1, VerdictDupe}, {q, 1, VerdictDupe},
		{p, 2, VerdictRepeat}, {q, 2, VerdictBlank},
	} {
		if got := s.Judge(c.p, c.cat); got != c.want {
			t.Errorf("%s cat %d = %s, want %s", c.p.Nick, c.cat, got, c.want)
		}
	}
}

func TestVetoNeedsMajorityOfThoseWhoPlayed(t *testing.T) {
	s := reviewing([]string{"Bear"}, []string{"Bat"}, []string{"Bee"}, []string{"Boa"}, []string{""})
	target := s.Players[0]
	veto := func(i int) {
		t.Helper()
		if err := s.Veto(s.Players[i], 0, target.Num); err != nil {
			t.Fatal(err)
		}
	}
	veto(1)
	if s.Judge(target, 0) != VerdictOK {
		t.Fatal("1 of 3 should not be enough")
	}
	veto(2)
	if s.Judge(target, 0) != VerdictVetoed {
		t.Fatal("2 of 3 should veto")
	}
	veto(2) // toggles off
	if s.Judge(target, 0) != VerdictOK {
		t.Fatal("veto should be withdrawable")
	}
	if err := s.Veto(target, 0, target.Num); err != ErrOwnAnswer {
		t.Fatalf("own answer: %v", err)
	}
	if err := s.Veto(s.Players[4], 0, target.Num); err != ErrNotPlaying {
		t.Fatalf("someone who wrote nothing: %v", err)
	}
	if err := s.Veto(s.Players[1], 0, 999); err != ErrNoAnswer {
		t.Fatalf("unknown target: %v", err)
	}
}

func TestReviewScoresOnce(t *testing.T) {
	s := reviewing([]string{"Bear", "Bun"}, []string{"Bat", "Bun"})
	if err := s.Step(0, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Step(0, false); err != ErrPhase {
		t.Fatalf("second tap on the same category: %v", err)
	}
	if err := s.Step(1, false); err != nil {
		t.Fatal(err)
	}
	if s.Phase != PhaseScores || s.Players[0].Score != 1 || s.Players[1].Score != 1 {
		t.Fatalf("phase %s scores %d %d", s.Phase, s.Players[0].Score, s.Players[1].Score)
	}
	if err := s.Step(1, false); err != ErrPhase {
		t.Fatal("scored twice")
	}
}

func TestFullGameAndRematch(t *testing.T) {
	s := NewState()
	s.Join("a", "Ann")
	if err := s.StartRound(rng(1), 0); err != ErrFewPlayers {
		t.Fatalf("solo start: %v", err)
	}
	s.Join("b", "Bob")
	s.AddHouse("Ann", "Our house rule")
	seen := map[string]bool{}
	for r := 1; r <= 3; r++ {
		if err := s.StartRound(rng(uint64(r)), 0); err != nil {
			t.Fatal(err)
		}
		if r == 1 && !slices.Contains(s.Cats, "Our house rule") {
			t.Fatal("house category should come first")
		}
		if seen[s.Letter] || len(s.Cats) != 8 {
			t.Fatalf("round %d letter %s cats %d", r, s.Letter, len(s.Cats))
		}
		seen[s.Letter] = true
		for _, c := range s.Cats {
			if seen[c] {
				t.Fatalf("category repeated: %s", c)
			}
			seen[c] = true
		}
		s.SetDone(s.Players[0], true)
		if s.Phase != PhaseWriting {
			t.Fatal("ended before everyone was done")
		}
		s.SetDone(s.Players[1], true)
		for c := range s.Cats {
			if err := s.Step(c, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !s.GameOver() || s.StartRound(rng(9), 0) != ErrPhase {
		t.Fatal("game should be over")
	}
	s.Reset()
	if s.Phase != PhaseSetup || len(s.UsedLetters) != 3 {
		t.Fatal("rematch should keep used letters")
	}
}

func TestDrawsNeverRunDry(t *testing.T) {
	s := NewState()
	s.Settings.Cats = 12
	r := rng(5)
	for range 60 {
		if s.drawLetter(r) == "" {
			t.Fatal("no letter")
		}
		cats := s.drawCats(r)
		slices.Sort(cats)
		if len(slices.Compact(cats)) != 12 {
			t.Fatal("short or repeated draw")
		}
	}
}

func TestTimerGrace(t *testing.T) {
	s := NewState()
	s.Join("a", "Ann")
	s.Join("b", "Bob")
	s.StartRound(rng(1), 1000)
	if s.Expire(s.Deadline + deadlineGrace) {
		t.Fatal("expired inside the grace period")
	}
	if !s.Expire(s.Deadline+deadlineGrace+1) || s.Phase != PhaseReview {
		t.Fatal("did not expire")
	}
	if s.Save(s.Players[0], 1, []string{"late"}) != ErrPhase {
		t.Fatal("saved after the buzzer")
	}
}

func TestLeavingFinishesTheRound(t *testing.T) {
	s := NewState()
	for _, n := range []string{"a", "b", "c"} {
		s.Join(n, n)
	}
	s.StartRound(rng(1), 0)
	s.SetDone(s.Players[0], true)
	s.SetDone(s.Players[1], true)
	s.Leave("c")
	if s.Phase != PhaseReview {
		t.Fatal("round should end once the last holdout leaves")
	}
}

func TestBuiltInCategories(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range categories {
		k := strings.ToLower(c)
		if seen[k] || c != cleanText(c, maxCatLen) {
			t.Errorf("duplicate or untidy category %q", c)
		}
		seen[k] = true
	}
}

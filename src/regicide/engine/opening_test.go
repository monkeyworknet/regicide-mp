package engine

import (
	"strings"
	"testing"
)

// An authored opening is how a lesson states its board instead of hoping a seed deals the right hand.
// The tests here are the contract: the board is EXACTLY what was asked for, and a broken opening is
// refused rather than half-applied.
func TestOpeningBuildsTheExactBoard(t *testing.T) {
	op := &Opening{
		Enemy:       "JH",
		Castle:      []CardID{"JS", "QS"},
		Hand:        []CardID{"AC", "5S", "6D", "2C", "9S", "8H", "3H", "AD"},
		Tavern:      []CardID{"5H", "2S", "10S", "10D"},
		Discard:     []CardID{"3C", "4C"},
		JestersLeft: 2,
	}
	g, err := NewGameWithOpening(SetupOptions{
		Seed: "OPENING-1", Theme: "official", Rules: DefaultRules(), NumPlayers: 1, Opening: op,
	}, NewSeededRand("OPENING-1"))
	if err != nil {
		t.Fatalf("NewGameWithOpening: %v", err)
	}
	if g.Enemy.ID != "JH" {
		t.Errorf("enemy = %s, want JH", g.Enemy.ID)
	}
	if got := len(g.Players[0].Hand); got != 8 {
		t.Errorf("hand = %d cards, want 8", got)
	}
	if g.Players[0].Hand[0].ID != "AC" || g.Players[0].Hand[7].ID != "AD" {
		t.Errorf("hand order = %v, want the authored order", g.Players[0].Hand)
	}
	if len(g.Tavern) != 4 || g.Tavern[0].ID != "5H" || g.Tavern[3].ID != "10D" {
		t.Errorf("tavern = %v, want 5H 2S 10S 10D in that order", g.Tavern)
	}
	if len(g.Discard) != 2 || g.Discard[0].ID != "3C" {
		t.Errorf("discard = %v, want 3C on top", g.Discard)
	}
	if g.JestersLeft != 2 {
		t.Errorf("jesters = %d, want 2", g.JestersLeft)
	}
	if len(g.Castle) != 2 || g.Castle[0].ID != "JS" {
		t.Errorf("castle = %v, want JS next", g.Castle)
	}
	// The opening must not disturb the things a seed decides: a lesson is a named seed, still.
	if g.Seed != "OPENING-1" || g.SeedRandom {
		t.Errorf("seed = %q random = %v, want the named seed and SeedRandom false", g.Seed, g.SeedRandom)
	}
}

func TestOpeningRefusesBrokenBoards(t *testing.T) {
	base := func() *Opening {
		return &Opening{
			Enemy:       "JH",
			Castle:      []CardID{"JS"},
			Hand:        []CardID{"5S", "6D"},
			Tavern:      []CardID{"7C"},
			JestersLeft: 2,
		}
	}
	cases := map[string]func(o *Opening){
		"duplicate card":    func(o *Opening) { o.Hand = append(o.Hand, "5S") },
		"duplicate in deck": func(o *Opening) { o.Tavern = append(o.Tavern, "JH") },
		"unknown card":      func(o *Opening) { o.Hand[0] = CardID("11Z") },
		"hand too large":    func(o *Opening) { o.Hand = manyCards(MaxHandSize(1) + 1) },
		"too many jesters":  func(o *Opening) { o.JestersLeft = 3 },
		"negative jesters":  func(o *Opening) { o.JestersLeft = -1 },
		"no enemy":          func(o *Opening) { o.Enemy = "" },
	}
	for name, breakIt := range cases {
		op := base()
		breakIt(op)
		if _, err := NewGameWithOpening(SetupOptions{Seed: "OPENING-2", Rules: DefaultRules(), NumPlayers: 1, Opening: op}, NewSeededRand("OPENING-2")); err == nil {
			t.Errorf("%s: the opening was accepted", name)
		} else if !strings.Contains(err.Error(), "understand") && !strings.Contains(err.Error(), "card") && !strings.Contains(err.Error(), "hand") && !strings.Contains(err.Error(), "jester") {
			t.Errorf("%s: the error does not say what is wrong: %v", name, err)
		}
	}
}

// manyCards returns n distinct card ids, for the hand-size case.
func manyCards(n int) []CardID {
	out := make([]CardID, 0, n)
	ranks := []string{"2", "3", "4", "5", "6", "7", "8", "9", "10", "J", "Q", "K", "A"}
	suits := []string{"S", "H", "D", "C"}
	for _, r := range ranks {
		for _, s := range suits {
			if len(out) == n {
				return out
			}
			out = append(out, CardID(r+s))
		}
	}
	return out
}

// NewGame must keep working unchanged for everyone who does not use an opening.
func TestNewGameWithoutOpeningIsUnchanged(t *testing.T) {
	a := NewGame(SetupOptions{Seed: "SAME-SEED", Rules: DefaultRules(), NumPlayers: 1}, NewSeededRand("SAME-SEED"))
	b, err := NewGameWithOpening(SetupOptions{Seed: "SAME-SEED", Rules: DefaultRules(), NumPlayers: 1}, NewSeededRand("SAME-SEED"))
	if err != nil {
		t.Fatalf("NewGameWithOpening: %v", err)
	}
	if StateHash(a) != StateHash(b) {
		t.Fatal("the wrapper and the opening builder deal different games")
	}
}

// TestOpeningLogDescribesTheAuthoredBoard is F9's fixture. The log is what the History panel and the replay
// believe, so it must describe the board the player saw. With the opening applied after the setup events
// were logged, the reveal named the seeded royal and the setup note counted the seeded piles.
func TestOpeningLogDescribesTheAuthoredBoard(t *testing.T) {
	opening := &Opening{
		Enemy:       "JH",
		Castle:      []CardID{"QS"},
		Hand:        []CardID{"2H"},
		Tavern:      []CardID{"3C"},
		Discard:     nil,
		JestersLeft: 1,
	}
	g, err := NewGameWithOpening(SetupOptions{
		Seed: "OPLOG", Theme: "official", Rules: DefaultRules(), NumPlayers: 1, Opening: opening,
	}, NewSeededRand("OPLOG"))
	if err != nil {
		t.Fatalf("the engine refused the opening: %v", err)
	}
	if g.Enemy.ID != "JH" {
		t.Fatalf("enemy = %s, want the authored JH", g.Enemy.ID)
	}
	var revealed CardID
	var setupNote string
	for _, e := range g.Log {
		switch e.Type {
		case EvEnemyReveal:
			if len(e.Cards) > 0 {
				revealed = e.Cards[0]
			}
		case EvSetup:
			setupNote = e.Note
		}
	}
	if revealed != "JH" {
		t.Fatalf("the log reveals %q, but the board holds JH: the recorded deal is not the played one", revealed)
	}
	if setupNote != "castle 1, tavern 1" {
		t.Fatalf("the setup note says %q, want the authored counts (castle 1, tavern 1)", setupNote)
	}
}

// TestValidateOpeningChecksRanks is F12's fixture. Identities and duplicates were checked, ranks were not: a
// number card authored as the Enemy reads as 0 health, so the first play silently "defeated" it instead of
// the registry refusing the lesson at boot.
func TestValidateOpeningChecksRanks(t *testing.T) {
	valid := Opening{Enemy: "JH", Castle: []CardID{"QS"}, Hand: []CardID{"2H"}, Tavern: []CardID{"3C"}, JestersLeft: 1}
	if err := validateOpening(&valid, 1); err != nil {
		t.Fatalf("a valid authored opening was refused: %v", err)
	}
	bad := map[string]Opening{
		"a number as the enemy": {Enemy: "10S", Castle: []CardID{"QS"}, Hand: []CardID{"2H"}, Tavern: []CardID{"3C"}, JestersLeft: 1},
		"a pip in the castle":   {Enemy: "JH", Castle: []CardID{"9S"}, Hand: []CardID{"2H"}, Tavern: []CardID{"3C"}, JestersLeft: 1},
		"a royal in the hand":   {Enemy: "JH", Castle: []CardID{"QS"}, Hand: []CardID{"KH"}, Tavern: []CardID{"3C"}, JestersLeft: 1},
		"a royal in the tavern": {Enemy: "JH", Castle: []CardID{"QS"}, Hand: []CardID{"2H"}, Tavern: []CardID{"KD"}, JestersLeft: 1},
	}
	for name, o := range bad {
		if err := validateOpening(&o, 1); err == nil {
			t.Errorf("%s was accepted: the board would not be a Royal's castle", name)
		}
	}
}

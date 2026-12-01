package bot

import (
	"testing"

	"regicide/engine"
)

// TestLookaheadPlaysLegalGames: the search is only worth having if it never asks for
// something the rules refuse. This is the same promise every other policy keeps.
func TestLookaheadPlaysLegalGames(t *testing.T) {
	for _, cfg := range []LookaheadConfig{
		{Samples: 1, MaxSteps: 20},
		{Samples: 3, MaxSteps: 20},
	} {
		pol := Lookahead(cfg)
		for seats := 1; seats <= 4; seats++ {
			for seed := 0; seed < 6; seed++ {
				name := "LOOK-" + string(rune('A'+seed))
				res, subs, err := PlayStrict(name, seats, pol)
				if err != nil {
					t.Fatalf("samples %d seats %d: %v", cfg.Samples, seats, err)
				}
				if subs != 0 {
					t.Fatalf("samples %d seats %d: %d illegal actions", cfg.Samples, seats, subs)
				}
				if res.Steps == 0 {
					t.Fatalf("samples %d seats %d: no steps", cfg.Samples, seats)
				}
			}
		}
	}
}

// TestLookaheadIsDeterministic: a bench number is only useful if the same seed plays the
// same game, so the search may not use a clock or a process RNG.
func TestLookaheadIsDeterministic(t *testing.T) {
	pol := Lookahead(LookaheadConfig{Samples: 2, MaxSteps: 20})
	a, _, err := PlayStrict("LOOKDET", 3, pol)
	if err != nil {
		t.Fatalf("play: %v", err)
	}
	b, _, err := PlayStrict("LOOKDET", 3, pol)
	if err != nil {
		t.Fatalf("play: %v", err)
	}
	if a.Castles != b.Castles || a.Won != b.Won || a.Steps != b.Steps {
		t.Fatalf("two runs differed: %+v vs %+v", a, b)
	}
}

// TestLookaheadFallsBackWhenItCannotSearch: a payment, a Jester seat choice, or a position
// with one legal play must be answered by the shipped policy, not by a guess.
func TestLookaheadFallsBackWhenItCannotSearch(t *testing.T) {
	pol := Lookahead(LookaheadConfig{Samples: 2})
	obs := Observation{
		Phase:    engine.Step4Discard,
		Seat:     0,
		Seats:    3,
		Required: 6,
		Hand: []engine.Card{
			{ID: "2C", Rank: engine.Two, Suit: engine.Clubs},
			{ID: "9H", Rank: engine.Nine, Suit: engine.Hearts},
		},
		Enemy: engine.Card{ID: "QS", Rank: engine.Queen, Suit: engine.Spades},
	}
	if _, ok := pol(obs).(engine.PayDamage); !ok {
		t.Fatalf("a payment was not answered with a payment: %s", engine.ActionName(pol(obs)))
	}
}

// TestObservationCarriesThePublicPiles: the search rebuilds the table from the observation,
// so the observation has to carry what is face up. A count is not enough.
func TestObservationCarriesThePublicPiles(t *testing.T) {
	g := liveGame(t, "PILES", 3, 9)
	if len(g.Discard) == 0 {
		t.Skip("no discard in this position")
	}
	obs, ok := Observe(g, 0)
	if !ok {
		t.Fatal("observe refused")
	}
	if len(obs.DiscardCards) != len(g.Discard) {
		t.Fatalf("discard cards %d, want %d", len(obs.DiscardCards), len(g.Discard))
	}
	if obs.TurnNo != g.TurnNo {
		t.Fatalf("turn %d, want %d", obs.TurnNo, g.TurnNo)
	}
	// And the two constructors must agree: a policy sees the same thing either way.
	view := engine.SnapshotFor(g, engine.View{Seat: 0})
	viaView, ok := FromView(view)
	if !ok {
		t.Fatal("FromView refused")
	}
	if len(viaView.DiscardCards) != len(obs.DiscardCards) {
		t.Fatalf("FromView discard %d, Observe discard %d", len(viaView.DiscardCards), len(obs.DiscardCards))
	}
}

// TestViewFromObservationKeepsTheSeatAndTheRules pins the two bugs that made the first
// co-op search measurement a lie (found by two independent reviewers): the rebuilt view had
// ActiveSeat 0, so every sample was thrown away for any seat but the first, and it carried
// zero RuleOptions, so the search valued exact kills and Jester flips as if neither existed.
func TestViewFromObservationKeepsTheSeatAndTheRules(t *testing.T) {
	g := liveGame(t, "VIEWSEAT", 3, 9)
	obs, ok := Observe(g, 2)
	if !ok {
		t.Fatal("observe refused")
	}
	view, ok := viewFromObservation(obs)
	if !ok {
		t.Fatal("view refused")
	}
	if view.ActiveSeat != 2 {
		t.Fatalf("ActiveSeat = %d, want 2: the search would be skipped for this seat", view.ActiveSeat)
	}
	if view.Rules != g.Rules {
		t.Fatalf("rules = %+v, want %+v", view.Rules, g.Rules)
	}
	if view.Shield != g.Shield {
		t.Fatalf("shield = %d, want the raw bank %d", view.Shield, g.Shield)
	}
	world, ok := Determinise(view, 0)
	if !ok {
		t.Fatal("determinise refused")
	}
	if world.ActiveSeat != 2 {
		t.Fatalf("sampled world ActiveSeat = %d, want 2", world.ActiveSeat)
	}
	if world.Rules != g.Rules {
		t.Fatalf("sampled rules = %+v, want %+v", world.Rules, g.Rules)
	}
}

// TestUnpayablePenaltyPinsTheTableTerm: the term must charge for a seat that cannot cover
// the royal now face up, and must charge nothing when the table can pay. That is the whole
// claim behind the search being usable at a table at all.
func TestUnpayablePenaltyPinsTheTableTerm(t *testing.T) {
	king := engine.Card{ID: "KS", Rank: engine.King, Suit: engine.Spades}
	mk := func(hands ...[]engine.Card) engine.Game {
		g := engine.Game{Enemy: king, Phase: engine.Step1Await}
		for _, h := range hands {
			g.Players = append(g.Players, engine.Player{Hand: h})
		}
		return g
	}
	two := []engine.Card{{ID: "2C", Rank: engine.Two, Suit: engine.Clubs}}

	// Ark 20 against two seats holding a 2 each: 18 short, twice over.
	thin := unpayablePenalty(mk(two, two), 1)
	if thin != 36 {
		t.Fatalf("thin table penalty = %v, want 36", thin)
	}
	// A table that can pay costs nothing, however big the royal. Both seats must clear the
	// King's 20 on their own: a Queen is 15 and would be five short, which is the term doing
	// its job rather than a fixture that proves nothing.
	rich := unpayablePenalty(mk(
		[]engine.Card{{ID: "KH", Rank: engine.King, Suit: engine.Hearts}},
		[]engine.Card{
			{ID: "10D", Rank: engine.Ten, Suit: engine.Diamonds},
			{ID: "10C", Rank: engine.Ten, Suit: engine.Clubs},
		},
	), 1)
	if rich != 0 {
		t.Fatalf("a solvent table was charged %v", rich)
	}
	// Scale zero is the old fight-only score, and a finished game is never charged.
	if got := unpayablePenalty(mk(two, two), 0); got != 0 {
		t.Fatalf("scale 0 charged %v", got)
	}
	over := mk(two, two)
	over.Phase = engine.Lost
	if got := unpayablePenalty(over, 5); got != 0 {
		t.Fatalf("a finished game was charged %v", got)
	}
}

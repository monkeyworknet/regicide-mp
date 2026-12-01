package bot

import (
	"encoding/json"
	"fmt"
	"testing"

	"regicide/engine"
)

// playSome steps a game forward with the shipped policy so the tests run against real
// mid-game positions. Most determinisation bugs only show up once cards have moved between
// the hands, the discard, the attack area and the tavern.
func playSome(t *testing.T, seed string, seats, steps int) engine.Game {
	t.Helper()
	g := engine.NewGame(engine.SetupOptions{
		Seed: seed, Theme: "simple", Rules: engine.DefaultRules(), NumPlayers: seats,
	}, engine.NewSeededRand(seed))
	pol := DefaultPolicy()
	for i := 0; i < steps; i++ {
		if g.Phase == engine.Won || g.Phase == engine.Lost {
			break
		}
		actor := g.ActiveSeat
		if g.SeatChoice != nil {
			actor = g.SeatChoice.By
		}
		obs, ok := Observe(g, actor)
		if !ok {
			break
		}
		want := pol(obs)
		next, _, err := engine.Transition(g, want, engine.NewRandAt(g.Seed, g.RGNDraws))
		if err != nil {
			legal := engine.LegalActions(&g)
			if len(legal) == 0 {
				break
			}
			next, _, err = engine.Transition(g, legal[0], engine.NewRandAt(g.Seed, g.RGNDraws))
			if err != nil {
				break
			}
		}
		g = next
	}
	return g
}

// liveGame stops at the first position that is still in progress, so a test never asserts
// against a finished table.
func liveGame(t *testing.T, seed string, seats, steps int) engine.Game {
	t.Helper()
	g := playSome(t, seed, seats, steps)
	if g.Phase == engine.Won || g.Phase == engine.Lost {
		// Not a Skip: skipping the whole test because one seat count finished early is how
		// the four-seat case went unchecked. Walk back to the last live position instead.
		for back := steps; back > 0 && (g.Phase == engine.Won || g.Phase == engine.Lost); back-- {
			g = playSome(t, seed, seats, back-1)
		}
	}
	return g
}

// TestDeterminiseRoundTrips is the invariant the whole seam rests on: a sampled world,
// projected back for the same seat, must be identical to the projection it was built from.
// If this fails, a search is reasoning about a game the seat is not playing.
func TestDeterminiseRoundTrips(t *testing.T) {
	for seats := 1; seats <= 4; seats++ {
		for seed := 0; seed < 8; seed++ {
			for step := 0; step < 20; step += 2 {
				name := fmt.Sprintf("DET-%d-%d", seats, seed)
				g := playSome(t, name, seats, step)
				if g.Phase == engine.Won || g.Phase == engine.Lost {
					continue
				}
				for seat := 0; seat < seats; seat++ {
					view := engine.SnapshotFor(g, engine.View{Seat: seat})
					for sample := 0; sample < 3; sample++ {
						got, ok := Determinise(view, sample)
						if !ok {
							t.Fatalf("%s seats %d step %d seat %d sample %d: refused",
								name, seats, step, seat, sample)
						}
						back := engine.SnapshotFor(got, engine.View{Seat: seat})
						if diff := comparePublic(view, back); diff != "" {
							t.Fatalf("%s seats %d step %d seat %d sample %d: round trip differs at %s",
								name, seats, step, seat, sample, diff)
						}
					}
				}
			}
		}
	}
}

// TestDeterminiseConservesCards: every card the game was dealt appears exactly once across
// the hands, the tavern, the discard, the attack area, the castle and the royal on the table.
func TestDeterminiseConservesCards(t *testing.T) {
	for seats := 1; seats <= 4; seats++ {
		name := fmt.Sprintf("CONSERVE-%d", seats)
		g := liveGame(t, name, seats, 10)
		for seat := 0; seat < seats; seat++ {
			view := engine.SnapshotFor(g, engine.View{Seat: seat})
			got, ok := Determinise(view, 0)
			if !ok {
				t.Fatalf("seats %d seat %d: refused", seats, seat)
			}
			seen := map[engine.CardID]int{}
			count := func(cards []engine.Card) {
				for _, c := range cards {
					seen[c.ID]++
				}
			}
			for _, p := range got.Players {
				count(p.Hand)
			}
			count(got.Tavern)
			count(got.Discard)
			count(got.AttackArea)
			count(got.Castle)
			seen[got.Enemy.ID]++

			want := universe(seats)
			for _, c := range want {
				if seen[c.ID] != 1 {
					t.Fatalf("seats %d seat %d: card %s appears %d times", seats, seat, c.ID, seen[c.ID])
				}
			}
			if len(seen) != len(want) {
				t.Fatalf("seats %d seat %d: %d distinct cards, want %d", seats, seat, len(seen), len(want))
			}
		}
	}
}

// TestDeterminiseHandlesARecruitedRoyal is the bug that blocked this work: an exact kill
// places the royal on top of the tavern, in front of everyone, so it is public — but it is
// in neither the castle nor the discard. A determiner that counts only the castle and the
// discard deals that royal a second time, into the castle it has already left.
func TestDeterminiseHandlesARecruitedRoyal(t *testing.T) {
	found := false
	var g engine.Game
	for seed := 0; seed < 40 && !found; seed++ {
		name := fmt.Sprintf("RECRUIT-%d", seed)
		g = engine.NewGame(engine.SetupOptions{
			Seed: name, Theme: "simple", Rules: engine.DefaultRules(), NumPlayers: 2,
		}, engine.NewSeededRand(name))
		// A two-seat table with a hand crafted to land an exact kill is easier to force than
		// to wait for, so drive the engine until a recruit appears.
		for step := 0; step < 60 && g.Phase != engine.Won && g.Phase != engine.Lost; step++ {
			before := len(recruitedInLog(g.Log))
			actor := g.ActiveSeat
			if g.SeatChoice != nil {
				actor = g.SeatChoice.By
			}
			obs, ok := Observe(g, actor)
			if !ok {
				break
			}
			want := DefaultPolicy()(obs)
			next, _, err := engine.Transition(g, want, engine.NewRandAt(g.Seed, g.RGNDraws))
			if err != nil {
				legal := engine.LegalActions(&g)
				if len(legal) == 0 {
					break
				}
				next, _, err = engine.Transition(g, legal[0], engine.NewRandAt(g.Seed, g.RGNDraws))
				if err != nil {
					break
				}
			}
			g = next
			if len(recruitedInLog(g.Log)) > before {
				found = true
				break
			}
		}
	}
	if !found {
		t.Skip("no exact-kill recruit occurred in the sampled games")
	}
	if g.Phase == engine.Won || g.Phase == engine.Lost {
		t.Skip("the recruit ended the game")
	}
	for seat := 0; seat < 2; seat++ {
		view := engine.SnapshotFor(g, engine.View{Seat: seat})
		got, ok := Determinise(view, 0)
		if !ok {
			t.Fatalf("seat %d: refused on a position with a recruited royal", seat)
		}
		back := engine.SnapshotFor(got, engine.View{Seat: seat})
		if diff := comparePublic(view, back); diff != "" {
			t.Fatalf("seat %d: round trip differs at %s after a recruit", seat, diff)
		}
	}
}

func recruitedInLog(log []engine.Event) []engine.CardID {
	var out []engine.CardID
	for _, ev := range log {
		if ev.Type == engine.EvRecruit {
			out = append(out, ev.Cards...)
		}
	}
	return out
}

// TestDeterminiseKeepsTheWoundedRoyal is the reference implementation's first defect.
func TestDeterminiseKeepsTheWoundedRoyal(t *testing.T) {
	g := liveGame(t, "WOUNDED", 3, 9)
	if g.Damage == 0 {
		t.Skip("this position has no damage on the royal")
	}
	before := g.Enemy
	view := engine.SnapshotFor(g, engine.View{Seat: 0})
	got, ok := Determinise(view, 3)
	if !ok {
		t.Fatal("refused")
	}
	if got.Enemy.ID != before.ID || got.Damage != g.Damage {
		t.Fatalf("royal changed: %s/%d -> %s/%d", before.ID, g.Damage, got.Enemy.ID, got.Damage)
	}
}

// TestDeterminiseIsARefunctionOfTheView: the same view and index always give the same world,
// and different indices give different ones.
func TestDeterminiseIsARefunctionOfTheView(t *testing.T) {
	g := liveGame(t, "PURE", 3, 7)
	view := engine.SnapshotFor(g, engine.View{Seat: 0})
	a, ok := Determinise(view, 1)
	if !ok {
		t.Fatal("refused")
	}
	b, _ := Determinise(view, 1)
	if serialize(t, a) != serialize(t, b) {
		t.Fatal("the same view and index produced different worlds")
	}
	different := false
	for i := 2; i < 12; i++ {
		c, ok := Determinise(view, i)
		if !ok {
			continue
		}
		if serialize(t, c) != serialize(t, a) {
			different = true
			break
		}
	}
	if !different {
		// Not a failure: when every royal is accounted for, one world is the honest answer.
		// It is worth saying out loud, because "N samples" then buys nothing.
		t.Log("every sample index produced the same world; this position is fully determined")
	}
}

// TestDeterminiseIgnoresTheSeedField: a projection for a named seed publishes Seed, so a
// determiner that read it would be sampling from the answer key.
func TestDeterminiseIgnoresTheSeedField(t *testing.T) {
	g := liveGame(t, "SEEDLESS", 3, 6)
	view := engine.SnapshotFor(g, engine.View{Seat: 0})
	a, ok := Determinise(view, 0)
	if !ok {
		t.Fatal("refused")
	}
	view.Seed = "ZZZZ-ZZZZ-ZZZZ"
	view.SeedVisible = true
	b, ok := Determinise(view, 0)
	if !ok {
		t.Fatal("refused with a visible seed")
	}
	if serialize(t, a) != serialize(t, b) {
		t.Fatal("changing the seed field changed the sampled world")
	}
	if b.Seed != "" {
		t.Fatalf("the sample carries a seed: %q", b.Seed)
	}
}

// TestDeterminiseLeavesNoIllegalAction: the world is an ordinary Game, so the engine is the
// only source of actions and over-paying cannot appear.
func TestDeterminiseLeavesNoIllegalAction(t *testing.T) {
	for seats := 1; seats <= 4; seats++ {
		g := liveGame(t, fmt.Sprintf("LEGAL-DET-%d", seats), seats, 5)
		if g.Phase == engine.Won || g.Phase == engine.Lost {
			t.Logf("seats %d: no live position in this seed; skipping that seat count", seats)
			continue
		}
		view := engine.SnapshotFor(g, engine.View{Seat: 0})
		got, ok := Determinise(view, 0)
		if !ok {
			t.Fatalf("seats %d: refused", seats)
		}
		if got.Rules.AllowOverpayDiscard {
			continue
		}
		for _, a := range engine.LegalActions(&got) {
			if _, isEnd := a.(engine.EndPayment); isEnd {
				t.Fatalf("seats %d: a sampled world offers EndPayment with over-paying disabled", seats)
			}
		}
	}
}

func serialize(t *testing.T, g engine.Game) string {
	t.Helper()
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

// comparePublic names the first field of the projection that differs.
func comparePublic(a, b engine.ClientState) string {
	switch {
	case a.Phase != b.Phase:
		return "phase"
	case a.ActiveSeat != b.ActiveSeat:
		return "activeSeat"
	case a.Enemy.ID != b.Enemy.ID:
		return "enemy"
	case a.EnemyHealth != b.EnemyHealth:
		return "enemyHealth"
	case a.EnemyAttack != b.EnemyAttack:
		return "enemyAttack"
	case a.Damage != b.Damage:
		return "damage"
	case a.Shield != b.Shield:
		return "shield"
	case a.EffectiveShield != b.EffectiveShield:
		return "effectiveShield"
	case a.Incoming != b.Incoming:
		return "incoming"
	case a.TavernCount != b.TavernCount:
		return "tavernCount"
	case a.CastleCount != b.CastleCount:
		return "castleCount"
	case a.CastleSuits != b.CastleSuits:
		return "castleSuits"
	case a.NextSuits != b.NextSuits:
		return "nextSuits"
	case a.DiscardCount != b.DiscardCount:
		return "discardCount"
	case a.Step4Required != b.Step4Required:
		return "step4Required"
	case a.Step4Paid != b.Step4Paid:
		return "step4Paid"
	case a.JestersLeft != b.JestersLeft:
		return "jestersLeft"
	case len(a.Hand) != len(b.Hand):
		return "hand size"
	case len(a.Discard) != len(b.Discard):
		return "discard size"
	case len(a.AttackArea) != len(b.AttackArea):
		return "attack area size"
	}
	for i := range a.Hand {
		if a.Hand[i].ID != b.Hand[i].ID {
			return fmt.Sprintf("hand[%d]", i)
		}
	}
	for i := range a.Discard {
		if a.Discard[i].ID != b.Discard[i].ID {
			return fmt.Sprintf("discard[%d]", i)
		}
	}
	for i := range a.AttackArea {
		if a.AttackArea[i].ID != b.AttackArea[i].ID {
			return fmt.Sprintf("attackArea[%d]", i)
		}
	}
	for i := range a.Players {
		if i < len(b.Players) && a.Players[i].HandCount != b.Players[i].HandCount {
			return fmt.Sprintf("handCount[%d]", i)
		}
	}
	return ""
}

// TestDeterminisePreservesYieldState: yield legality is per seat and survives a turn (R-044),
// so a sampled world that dropped it would offer a move the real table refuses. The projection
// publishes the flag, so keeping it is not an information gain.
func TestDeterminisePreservesYieldState(t *testing.T) {
	g := engine.NewGame(engine.SetupOptions{
		Seed: "YIELDSTATE", Theme: "simple", Rules: engine.DefaultRules(), NumPlayers: 3,
	}, engine.NewSeededRand("YIELDSTATE"))
	// A three-seat game always allows a yield at step 1, so the fixture does not depend on
	// the deal. Mark one seat as having yielded last turn.
	g.Players[1].YieldedLastTurn = true
	view := engine.SnapshotFor(g, engine.View{Seat: 0})
	if len(view.Players) < 2 || !view.Players[1].Yielded {
		t.Skip("the projection does not carry the yield flag in this position")
	}
	got, ok := Determinise(view, 0)
	if !ok {
		t.Fatal("refused")
	}
	if !got.Players[1].YieldedLastTurn {
		t.Fatal("the sampled world lost a seat's yield state")
	}
	// And the actor's own yield legality must agree between the real game and the sample.
	realYields := 0
	for _, a := range engine.LegalActions(&g) {
		if _, isYield := a.(engine.Yield); isYield {
			realYields++
		}
	}
	sampleYields := 0
	for _, a := range engine.LegalActions(&got) {
		if _, isYield := a.(engine.Yield); isYield {
			sampleYields++
		}
	}
	if realYields != sampleYields {
		t.Fatalf("yield legality differs: real %d, sample %d", realYields, sampleYields)
	}
}

// TestDeterminiseSamplesCastleOrder: the engine shuffles the suits inside each rank block, so
// the head of a rank is genuinely unknown. A determiner that sorts by suit predicts the same
// royal order in every sample, which the round-trip test cannot see because the projection
// publishes only suit counts.
func TestDeterminiseSamplesCastleOrder(t *testing.T) {
	g := engine.NewGame(engine.SetupOptions{
		Seed: "CASTLEORDER", Theme: "simple", Rules: engine.DefaultRules(), NumPlayers: 4,
	}, engine.NewSeededRand("CASTLEORDER"))
	view := engine.SnapshotFor(g, engine.View{Seat: 0})
	if view.NextSuits[0]+view.NextSuits[1]+view.NextSuits[2]+view.NextSuits[3] < 2 {
		t.Skip("the top rank block has one royal, so its order cannot vary")
	}
	seen := map[engine.CardID]bool{}
	for i := 0; i < 24; i++ {
		w, ok := Determinise(view, i)
		if !ok {
			t.Fatalf("sample %d refused", i)
		}
		if len(w.Castle) == 0 {
			t.Fatal("no castle")
		}
		seen[w.Castle[0].ID] = true
	}
	if len(seen) < 2 {
		t.Fatalf("every sample predicted the same next royal: %v", seen)
	}
}

// TestLogTrimmed pins the boundary the refusal turns on. The first version checked
// `log[0].Turn > 1`, which missed a trim that keeps a tail inside turn 1: that log starts at
// turn 1, looks complete, and has already lost a recruit. Every complete log begins with the
// setup event at turn 0 (engine/history_test.go asserts the same invariant from the other
// side), so "starts at turn 0" is the test.
func TestLogTrimmed(t *testing.T) {
	cases := []struct {
		name string
		log  []engine.Event
		want bool
	}{
		{"no log at all", nil, false},
		{"complete", []engine.Event{
			{Turn: 0, Type: engine.EvSetup},
			{Turn: 1, Type: engine.EvPlay},
		}, false},
		{"trimmed to a tail inside turn 1", []engine.Event{
			{Turn: 1, Type: engine.EvPlay},
		}, true},
		{"trimmed to turn 5", []engine.Event{
			{Turn: 5, Type: engine.EvPlay},
		}, true},
	}
	for _, tc := range cases {
		if got := logTrimmed(tc.log); got != tc.want {
			t.Errorf("%s: logTrimmed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestDeterminiseRefusesATrimmedLog: the refusal has to reach a caller, not just a helper.
// A trimmed log can conceal a recruit, and a sampled castle that deals that royal a second
// time is a sample of a different game.
func TestDeterminiseRefusesATrimmedLog(t *testing.T) {
	g := engine.NewGame(engine.SetupOptions{
		Seed: "TRIM-REFUSE", Theme: "simple", Rules: engine.DefaultRules(), NumPlayers: 3,
	}, engine.NewSeededRand("TRIM-REFUSE"))
	view := engine.SnapshotFor(g, engine.View{Seat: 0})
	if _, ok := Determinise(view, 0); !ok {
		t.Fatal("a fresh complete log was refused")
	}
	// Cut the setup event, which is what the capture does when the co-op cap is reached.
	view.Log = view.Log[1:]
	if _, ok := Determinise(view, 0); ok {
		t.Fatal("a trimmed log was sampled; it can put a recruited royal back in the castle")
	}
}

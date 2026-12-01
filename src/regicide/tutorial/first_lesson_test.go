package tutorial

import (
	"testing"

	"regicide/engine"
)

// TestFirstLessonMatchesTheOperatorsTable is the gate for a hand-authored lesson.
//
// The operator wrote the moves and the deck order and asked for proof that the engine accepts the line
// and deals the cards in that order. The expected numbers below are theirs, checked by hand, and the
// test fails if the engine disagrees — which is how a claim in a lesson's narration becomes a fact
// rather than a sentence.
//
// It logs a table on success too (-v): the table is the review artefact, so a reviewer can hold it beside
// the lesson text.
func TestFirstLessonMatchesTheOperatorsTable(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	l, err := reg.Get("first-lesson")
	if err != nil {
		t.Fatalf("Get(first-lesson): %v", err)
	}
	if l.Opening == nil {
		t.Fatal("first-lesson has no opening: the seed would decide the board instead of the script")
	}
	g, err := engine.NewGameWithOpening(engine.SetupOptions{
		Seed: l.Seed, Theme: "official", Rules: l.Rules, NumPlayers: l.Seats, Opening: l.Opening,
	}, engine.NewSeededRand(l.Seed))
	if err != nil {
		t.Fatalf("the engine refused the authored opening: %v", err)
	}

	// What each non-tour step must produce, from the operator's script. Hand is the size AFTER the step.
	want := map[int]struct {
		action       string
		damage       int
		shield       int
		bill         int
		hand         int
		royal        string
		tavernTop    string
		discardHasRo bool
	}{
		6:  {"play 9S", 9, 9, 1, 7, "JH", "", false},
		7:  {"pay AC", 9, 9, 1, 6, "JH", "", false},
		8:  {"play 5S+AD", 15, 15, 0, 8, "JH", "", false},
		9:  {"play 5H", 0, 0, 0, 7, "JS", "JH", false},
		10: {"play 2C+2S", 8, 4, 10, 5, "JS", "", false},
		11: {"pay 10S", 8, 4, 10, 4, "JS", "", false},
		12: {"play 10D", 18, 4, 10, 8, "JS", "", false},
		13: {"pay 8C+3C", 18, 4, 10, 6, "JS", "", false},
		14: {"play 3H", 0, 0, 0, 5, "JC", "", true},
	}

	t.Logf("%-4s %-12s %-6s %-7s %-6s %-6s %-6s %-4s %s",
		"step", "action", "dmg", "shield", "bill", "paid", "hand", "royal", "piles")
	for _, st := range l.Steps {
		if st.Kind == "tour" {
			t.Logf("%-4d %-12s %-6d %-7d %-6d %-6d %-6d %-4s %s",
				st.Seq, "(look)", g.Damage, g.Shield, g.Step4Required, g.Step4Paid,
				len(g.Players[0].Hand), g.Enemy.ID, st.Focus)
			continue
		}
		act, err := actionFor(st)
		if err != nil {
			t.Fatalf("step %d (%s): %v", st.Seq, st.Expect, err)
		}
		next, events, err := engine.Transition(g, act, engine.NewRandAt(g.Seed, g.RGNDraws))
		if err != nil {
			t.Fatalf("step %d (%s) refused by the engine: %v", st.Seq, st.Expect, err)
		}
		// The lesson's own assert block is the contract: if this passes, what the strip says is what
		// the engine did. The printed table below is evidence, not the assertion.
		if err := AssertStep(st, g, next, events); err != nil {
			t.Fatal(err)
		}
		w, ok := want[st.Seq]
		if !ok {
			t.Fatalf("step %d (%s) has no row in the printed table", st.Seq, st.Expect)
		}
		// The action column is the operator's own script. It was carried in the table and never read, so a
		// row could disagree with the lesson and the suite stayed green (D6).
		if w.action != st.Expect {
			t.Fatalf("step %d: the lesson asks for %q, the operator's table says %q", st.Seq, st.Expect, w.action)
		}
		// The operator's own numbers, compared rather than printed. They were logged only, so the table
		// could drift and the suite stayed green -- "back to eight" was a claim nothing tested.
		if next.Damage != w.damage || next.Shield != w.shield || next.Step4Required != w.bill {
			t.Fatalf("step %d (%s): engine says damage %d shield %d bill %d, the operator's table says %d/%d/%d",
				st.Seq, st.Expect, next.Damage, next.Shield, next.Step4Required, w.damage, w.shield, w.bill)
		}
		if len(next.Players[0].Hand) != w.hand {
			t.Fatalf("step %d (%s): hand holds %d, the operator's table says %d", st.Seq, st.Expect, len(next.Players[0].Hand), w.hand)
		}
		if w.royal != "" && string(next.Enemy.ID) != w.royal {
			t.Fatalf("step %d (%s): royal is %q, the operator's table says %q", st.Seq, st.Expect, next.Enemy.ID, w.royal)
		}
		if w.tavernTop != "" && string(next.Tavern[0].ID) != w.tavernTop {
			t.Fatalf("step %d: exact kill should leave %s on top of the Tavern, found %s", st.Seq, w.tavernTop, next.Tavern[0].ID)
		}
		if w.discardHasRo {
			found := false
			for _, c := range next.Discard {
				if string(c.ID) == "JS" {
					found = true
				}
			}
			if !found {
				t.Fatalf("step %d: an overkill should send the royal to the Discard, and JS is not there", st.Seq)
			}
		}
		t.Logf("%-4d %-12s %-6d %-7d %-6d %-6d %-3d %-4s hand=%v tavernTop=%v discardTop=%v",
			st.Seq, st.Expect, next.Damage, next.Shield, next.Step4Required, next.Step4Paid,
			len(next.Players[0].Hand), next.Enemy.ID, idsIn(next.Players[0].Hand),
			topID(next.Tavern), topID(next.Discard))
		g = next
	}
	if g.Phase == engine.Lost {
		t.Fatalf("the lesson's own line lost the game: %s", g.LostReason)
	}
}

// idsIn renders a hand as ids so a reviewer can see what was drawn, not just how many.
func idsIn(cards []engine.Card) []string {
	out := make([]string, 0, len(cards))
	for _, c := range cards {
		out = append(out, string(c.ID))
	}
	return out
}

func topID(cards []engine.Card) string {
	if len(cards) == 0 {
		return "-"
	}
	return string(cards[0].ID)
}

// AssertStep is the lesson's contract with the engine, so it has to reject a claim that is not true.
// Without this test, gutting it to "return nil" left every suite green -- a guarantee with nothing
// behind it, which is exactly how the decorative version survived three reviews.
func TestAssertStepRejectsAWrongClaim(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	l, err := reg.Get("first-lesson")
	if err != nil {
		t.Fatal(err)
	}
	g, err := engine.NewGameWithOpening(engine.SetupOptions{
		Seed: l.Seed, Theme: "official", Rules: l.Rules, NumPlayers: l.Seats, Opening: l.Opening,
	}, engine.NewSeededRand(l.Seed))
	if err != nil {
		t.Fatalf("the engine refused the authored opening: %v", err)
	}

	// Walk every move step and require each claim of each step to be falsifiable.
	checked := 0
	for _, st := range l.Steps {
		if st.Kind == "tour" {
			continue
		}
		act, err := actionFor(st)
		if err != nil {
			t.Fatal(err)
		}
		next, events, err := engine.Transition(g, act, engine.NewRandAt(g.Seed, g.RGNDraws))
		if err != nil {
			t.Fatal(err)
		}
		if err := AssertStep(st, g, next, events); err != nil {
			t.Fatalf("the lesson's own claim was rejected: %v", err)
		}
		// Every claim it makes must be falsifiable: break them one by one and require an error.
		broken := 0
		for key, want := range st.Assert {
			tampered := st
			tampered.Assert = map[string]any{}
			for k, v := range st.Assert {
				tampered.Assert[k] = v
			}
			switch w := want.(type) {
			case int:
				tampered.Assert[key] = w + 7
			case float64:
				tampered.Assert[key] = w + 7
			case bool:
				tampered.Assert[key] = !w
			case string:
				// enemyMoves names the card the royal moved to. Skipping strings left that claim
				// unfalsified: the test above accepted it, but nothing proved a wrong move would be caught.
				tampered.Assert[key] = w + "-wrong"
			default:
				continue
			}
			if err := AssertStep(tampered, g, next, events); err == nil {
				t.Fatalf("step %d: assert %q accepted a false claim (%v)", st.Seq, key, tampered.Assert[key])
			}
			broken++
		}
		if broken == 0 {
			t.Fatalf("step %d carries no checkable claim to test", st.Seq)
		}
		g = next
		checked++
	}
	if checked == 0 {
		t.Fatal("the lesson has no move steps")
	}
}

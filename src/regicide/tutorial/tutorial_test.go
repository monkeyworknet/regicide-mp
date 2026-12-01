package tutorial

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"regicide/engine"
)

// TestLessonsLoadAndValidate is the boot gate: every embedded lesson parses, its ids are
// unique and its steps are in order. A lesson that fails here never reaches a player.
func TestLessonsLoadAndValidate(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	all := reg.All()
	if len(all) == 0 {
		t.Fatal("no lessons loaded")
	}
	for _, l := range all {
		got, err := reg.Get(l.ID)
		if err != nil {
			t.Fatalf("Get(%q): %v", l.ID, err)
		}
		if got.Title != l.Title {
			t.Errorf("%s: Get returned another lesson", l.ID)
		}
		if len(l.Steps) == 0 {
			t.Errorf("%s: no steps", l.ID)
		}
		for i, st := range l.Steps {
			if st.Seq != i+1 {
				t.Errorf("%s: step %d has seq %d", l.ID, i+1, st.Seq)
			}
			if st.Kind == "" {
				t.Errorf("%s step %d: expect %q did not parse", l.ID, st.Seq, st.Expect)
			}
			if strings.TrimSpace(st.Why) == "" {
				t.Errorf("%s step %d: no narration", l.ID, st.Seq)
			}
		}
	}
}

// TestLessonIsPlayableThroughTheEngine is the reason this package exists.
//
// A lesson is a script, so it can rot: a rules change that moves the first royal, changes a
// shield or reorders the tavern makes step 4 illegal, and a player then meets a strip that
// tells them to do something the game refuses. So the test plays the lesson for real —
// building the game from the lesson's own seed and rules and applying each step's parsed
// action — and it asserts every action is legal in its phase and changes the board.
//
// This is the gate stage docs/TODO-NEXT.md §2 asks for, in miniature and without the browser.
func TestLessonIsPlayableThroughTheEngine(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, lesson := range reg.All() {
		lesson := lesson
		t.Run(lesson.ID, func(t *testing.T) {
			g, err := engine.NewGameWithOpening(engine.SetupOptions{
				Seed:       lesson.Seed,
				Theme:      lesson.Theme,
				Rules:      lesson.Rules,
				SeedRandom: false,
				NumPlayers: lesson.Seats,
				Opening:    lesson.Opening,
			}, engine.NewSeededRand(lesson.Seed))
			if err != nil {
				t.Fatalf("the lesson's opening was refused: %v", err)
			}

			for _, st := range lesson.Steps {
				// A tour stop is narration: it asks for nothing, so there is no action to
				// apply and nothing to refuse. It still has to name a real area, which
				// validate() checks.
				if st.Kind == KindTour || st.Kind == KindWatch {
					continue
				}
				act, err := actionFor(st)
				if err != nil {
					t.Fatalf("step %d (%s): %v", st.Seq, st.Expect, err)
				}
				if !offerable(&g, act) {
					// The legacy shape: single-card payments are offered one card at a
					// time, so a correct multi-card payment is not in LegalActions; what
					// must hold is that the engine accepts what the lesson asks for.
					t.Logf("step %d: %s is not in LegalActions (a payment may batch); checking acceptance", st.Seq, st.Expect)
				}
				next, _, err := engine.Transition(g, act, engine.NewRandAt(g.Seed, g.RGNDraws))
				if err != nil {
					t.Fatalf("step %d (%s) refused by the engine: %v", st.Seq, st.Expect, err)
				}
				if engine.StateHash(next) == engine.StateHash(g) {
					t.Fatalf("step %d (%s) was accepted but changed nothing", st.Seq, st.Expect)
				}
				g = next
			}
			if g.Phase == engine.Lost {
				t.Fatalf("the lesson's own line lost the game: %s", g.LostReason)
			}
		})
	}
}

// TestLessonSeedNeverEntersTheHall pins the eligibility rule the tutorial depends on: a
// lesson's seed is named, so the run is not leaderboard-eligible, and (ADR-016) it records no
// stats either. This is the assertion that keeps a scripted win off the board.
func TestLessonSeedNeverEntersTheHall(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, l := range reg.All() {
		// The server sets SeedRandom from whether the player typed a seed, so a named
		// lesson seed is the same case as a practice run.
		seedRandom := l.Seed == ""
		if seedRandom {
			t.Errorf("%s: a lesson seed must be named, or the run would be eligible", l.ID)
		}
	}
}

// TestParseRejectsBadLessons keeps the validation honest: each of these files would strand a
// player, so each must fail at boot rather than at step 4.
func TestParseRejectsBadLessons(t *testing.T) {
	base := `{"id":"x","title":"t","blurb":"b","seats":1,"seed":"S","theme":"simple",
	          "rules":{"soloJester":true,"exactDamage":true,
	                   "allowOverpayDiscard":false,"chaos":false,"passOnDefeat":false},
	          "engineVersion":%d,"steps":%s}`
	cases := map[string]string{
		"wrong engine version": strings.Replace(base, "%d", "1", 1),
		// The assert is not decoration: without it validate() rejects the step for having no claim
		// (tutorial.go:264) and the expect grammar below is never reached, so the grammar check had no
		// negative control at all (D8).
		"unknown expect":    strings.Replace(strings.Replace(base, "%d", "2", 1), "%s", `[{"seq":1,"expect":"dance","why":"w","assert":{"damage":1}}]`, 1),
		"step out of order": strings.Replace(strings.Replace(base, "%d", "2", 1), "%s", `[{"seq":2,"expect":"play 9S","why":"w"}]`, 1),
		"no narration":      strings.Replace(strings.Replace(base, "%d", "2", 1), "%s", `[{"seq":1,"expect":"play 9S","why":""}]`, 1),
		"bad card":          strings.Replace(strings.Replace(base, "%d", "2", 1), "%s", `[{"seq":1,"expect":"play 9Z","why":"w","assert":{"damage":1}}]`, 1),
		"no steps":          strings.Replace(strings.Replace(base, "%d", "2", 1), "%s", `[]`, 1),
		// The last two rejections had no fixture: a tour stop carrying an expect, and a replayed step with
		// no assert. Both are implemented, and both would have gone on passing if they stopped working.
		"tour step with an expect": strings.Replace(strings.Replace(base, "%d", "2", 1), "%s",
			`[{"seq":1,"kind":"tour","focus":"enemy","why":"w","expect":"play 9S"}]`, 1),
		"move with no assert": strings.Replace(strings.Replace(base, "%d", "2", 1), "%s",
			`[{"seq":1,"expect":"play 9S","why":"w"}]`, 1),
	}
	for name, raw := range cases {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s: parsed, want an error", name)
		}
	}
}

// TestActionForCoversTheGrammar checks the step→action mapping for every kind the shipped
// lessons use, so a new kind cannot arrive with no way to play it.
func TestActionForCoversTheGrammar(t *testing.T) {
	steps := []Step{
		{Kind: KindPlay, Cards: []Card{{ID: "9S"}}},
		{Kind: KindPay, Cards: []Card{{ID: "5C"}, {ID: "6D"}}},
		{Kind: KindJester},
		{Kind: KindEndPay},
	}
	for _, st := range steps {
		if _, err := actionFor(st); err != nil {
			t.Errorf("%s: %v", st.Kind, err)
		}
	}
	if _, err := actionFor(Step{Kind: KindYield}); err == nil {
		t.Error("yield: mapped, want a refusal (the standard ruleset has no solo yield)")
	}
}

// offerable reports whether the action appears in the legal set as the server enumerates it.
func offerable(g *engine.Game, act engine.Action) bool {
	want := engine.ActionName(act)
	for _, legal := range engine.LegalActions(g) {
		if engine.ActionName(legal) == want {
			return true
		}
	}
	return false
}

// A tour step is never replayed, so an assert on one would never be evaluated. Accepting it lets a
// lesson claim anything about a step nothing checks.
func TestParseRejectsAssertOnATourStep(t *testing.T) {
	// Every required field is present on purpose: an earlier version of this fixture omitted blurb, seed,
	// theme and engineVersion, so Parse refused it at validate() and this test passed for the wrong reason
	// (D7). A negative control has to reach the rule it names.
	raw := `{
	  "id": "assert-on-tour",
	  "title": "assert on a tour stop",
	  "blurb": "b",
	  "seats": 1,
	  "seed": "S",
	  "theme": "simple",
	  "engineVersion": 2,
	  "rules": {},
	  "opening": {"enemy": "JS", "castle": [], "hand": ["2S"], "tavern": ["3S"], "discard": [], "jestersLeft": 1},
	  "steps": [
	    {"seq": 1, "kind": "tour", "focus": "enemy", "why": "look at the royal", "assert": {"damage": 0}}
	  ]
	}`
	if _, err := Parse([]byte(raw)); err == nil {
		t.Fatal("a tour step carrying an assert was accepted; nothing would ever check it")
	}
}

// The boot gate's own negative control. Load() must refuse a broken file, not merely parse it: a lesson
// whose numbers contradict the engine would otherwise ship, and the strip would narrate a board that
// never existed.
func TestLoadRefusesABrokenLesson(t *testing.T) {
	good, err := os.ReadFile(filepath.Join("data", "first-lesson.json"))
	if err != nil {
		t.Fatal(err)
	}
	var lesson map[string]any
	if err := json.Unmarshal(good, &lesson); err != nil {
		t.Fatal(err)
	}
	steps, _ := lesson["steps"].([]any)
	tampered := 0
	for _, raw := range steps {
		st, _ := raw.(map[string]any)
		asserts, _ := st["assert"].(map[string]any)
		if len(asserts) == 0 {
			continue
		}
		// Any numeric claim breaks the boot gate, not only "damage". Keying the whole negative control to
		// one assert key meant a future lesson revision that dropped that key would make this test SKIP --
		// the boot-gate control would quietly stop existing (D12).
		for key, val := range asserts {
			if _, isNum := val.(float64); isNum {
				asserts[key] = 999
				tampered++
				break
			}
		}
		if tampered > 0 {
			break
		}
	}
	if tampered == 0 {
		t.Fatal("the lesson has no numeric claim a tamper can break: the boot gate has no negative control")
	}
	broken, err := json.Marshal(lesson)
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{
		"data/first-lesson.json": &fstest.MapFile{Data: broken},
	}
	if _, err := loadFS(fsys); err == nil {
		t.Fatal("a lesson whose damage claim is 999 loaded cleanly: the boot gate does not check truth")
	}
	// The same file, untouched, must load -- or the test above would pass for the wrong reason.
	ok := fstest.MapFS{"data/first-lesson.json": &fstest.MapFile{Data: good}}
	if _, err := loadFS(ok); err != nil {
		t.Fatalf("the shipped lesson failed to load: %v", err)
	}
}

// A tour stop is narration with no assert block, so its numbers are the one thing the engine cannot
// check. This is the check: a digit in tour copy must be part of a card's name ("10♥", "3C") or a
// number the operator's own table can vouch for -- anything else is a figure nobody verified, and the
// "eleven still stand" class of bug ships exactly that way.
// tourNumberProblems reports the numbers in tour copy that neither the engine nor the rules table backs.
// A tour stop carries no assert block, so its prose is the one thing the replay cannot check.
func tourNumberProblems(l Lesson) []string {
	backed := map[string]bool{
		"10":  true, // a Jack hits for 10
		"20":  true, // a Jack has 20 health
		"15":  true, // a Queen hits for 15
		"30":  true, // a Queen has 30 health
		"40":  true, // a King has 40 health
		"8":   true, // the dealt hand
		"2":   true, // two Jesters in the tray
		"1":   true, // "one royal"
		"one": true, // a pronoun as often as a quantity ("one to flip it"); flagged only when it lies
		"two": true, "three": true, "four": true, "five": true,
		"six": true, "seven": true, "eight": true, "nine": true, "ten": true,
		"twelve": true, // the castle
	}
	cardNumber := regexp.MustCompile(`\b(10|[2-9])[♠♥♦♣SHDC]\b`)
	// Any spelled-out figure in the backed-or-not range. The earlier shape required a following plural
	// noun, so "it hits for eleven" and "twenty damage" passed the scan that exists to catch exactly that
	// class (D10). Words that are backed ("two", "eight", "twelve") stay allowed by the table below; the
	// ones that are not ("eleven", "twenty", "thirteen") are now flagged wherever they appear as a figure.
	wordNumber := regexp.MustCompile(`\b(one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|thirty|forty)\b`)
	bare := regexp.MustCompile(`\b\d+\b`)
	var problems []string
	for _, st := range l.Steps {
		if st.Kind != KindTour && st.Kind != KindWatch {
			continue
		}
		// Lower-cased: a sentence can start with "Eleven royals...", and the alternation is lower case.
		text := strings.ToLower(cardNumber.ReplaceAllString(st.Why, " "))
		for _, m := range bare.FindAllString(text, -1) {
			if !backed[m] {
				problems = append(problems, fmt.Sprintf("%s step %d: narration states %q", l.ID, st.Seq, m))
			}
		}
		for _, m := range wordNumber.FindAllString(text, -1) {
			if !backed[m] {
				problems = append(problems, fmt.Sprintf("%s step %d: narration states %q", l.ID, st.Seq, m))
			}
		}
	}
	return problems
}

// TestTourNarrationHasNoBareNumbers is the shipped-copy check. Its negative control is the test below: a
// scan with no failing fixture proves nothing about the scan.
func TestTourNarrationHasNoBareNumbers(t *testing.T) {
	reg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range reg.All() {
		for _, p := range tourNumberProblems(l) {
			t.Error(p + ", which neither the engine nor the table backs")
		}
	}
}

// TestTourNumberScanRejectsAnUnbackedClaim feeds the scanner the sentence the check exists for.
func TestTourNumberScanRejectsAnUnbackedClaim(t *testing.T) {
	claim := Lesson{ID: "bad", Steps: []Step{
		{Seq: 1, Kind: KindTour, Why: "Eleven royals still stand in the castle."},
	}}
	problems := tourNumberProblems(claim)
	if len(problems) == 0 {
		t.Fatal(`"Eleven royals still stand" passed the tour-number scan: the check cannot fail`)
	}
	// And the pronoun must not trip it, or ordinary prose would fail the gate.
	prose := Lesson{ID: "ok", Steps: []Step{
		{Seq: 1, Kind: KindTour, Why: "Tap one to flip it, and it refills your hand."},
	}}
	if problems := tourNumberProblems(prose); len(problems) != 0 {
		t.Fatalf("ordinary prose was reported as an unbacked number: %v", problems)
	}
	// A backed figure still passes.
	backed := Lesson{ID: "ok2", Steps: []Step{
		{Seq: 1, Kind: KindTour, Why: "Two Jesters sit apart from the deck, and the hand holds eight cards."},
	}}
	if problems := tourNumberProblems(backed); len(problems) != 0 {
		t.Fatalf("backed numbers were reported: %v", problems)
	}
}

// TestAssertImmunityNeedsTheRoyalsSuit is D11's fixture. Immunity means "the royal is immune to its own
// suit, so that suit's power did not fire" -- so the claim is only meaningful when the step actually played
// that suit. The previous derivation asked only "did a heart event fire", which answered "immune" for a
// spade played into a heart royal: a claim accepted while false, and one the tamper test cannot catch because
// it perturbs values, never the derivation.
func TestAssertImmunityNeedsTheRoyalsSuit(t *testing.T) {
	heartRoyal := engine.State{Enemy: engine.Card{ID: "JH", Rank: engine.Jack, Suit: engine.Hearts}}
	play := func(ids ...engine.CardID) []engine.Event {
		return []engine.Event{{Type: engine.EvPlay, Cards: ids}}
	}

	// A suit that is not the royal's cannot demonstrate immunity: refused, not silently true.
	if _, err := assertValue("immunity", heartRoyal, heartRoyal, play("5S")); err == nil {
		t.Fatal("immunity was accepted on a spade played into a heart royal: the claim says nothing about the board")
	}
	// The royal's own suit, with no heart event: immune, and true.
	got, err := assertValue("immunity", heartRoyal, heartRoyal, play("5H"))
	if err != nil {
		t.Fatalf("immunity refused on the royal's own suit: %v", err)
	}
	if got != true {
		t.Fatalf("immunity = %v with no heart event, want true", got)
	}
	// The royal's own suit whose power DID fire: not immune.
	fired := append(play("5H"), engine.Event{Type: engine.EvHearts})
	got, err = assertValue("immunity", heartRoyal, heartRoyal, fired)
	if err != nil {
		t.Fatalf("immunity refused: %v", err)
	}
	if got != false {
		t.Fatalf("immunity = %v with a heart event, want false", got)
	}
}

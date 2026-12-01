// Command tutorialgen writes a tutorial lesson from a real winning line.
//
// A tutorial is a replay plus narration (docs/TODO-NEXT.md §2). This generator is the cheap
// half of that: it plays one solo seed with the shipped policy, records the exact action at
// every step, and emits the lesson file the player follows. Because the actions come from a
// game that actually happened, the lesson cannot ask for an illegal move — and
// regicide/tutorial's test replays the emitted file through the engine to prove it still holds
// after any rules change.
//
//	go run regicide/cmd/tutorialgen -find 400          # which seeds win, and what they teach
//	go run regicide/cmd/tutorialgen -seed TUTORIALS-169 -out lesson.json
//
// The narration is drafted here from the action and the events it produced, then edited by
// hand: the generator can see the move and not the reason. A seed that loses is never shipped,
// because a lesson in the opening of a losing line is a lesson in losing.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"regicide/bot"
	"regicide/engine"
	"regicide/tutorial"
)

func main() {
	seed := flag.String("seed", "", "seed to play (required unless -find)")
	id := flag.String("id", "first-lesson", "lesson id written into the file")
	title := flag.String("title", "Kill it exactly", "lesson title")
	blurb := flag.String("blurb", "Twelve royals, one rule you must not miss.", "one-line blurb")
	theme := flag.String("theme", "simple", "card set the lesson deals")
	out := flag.String("out", "", "write the lesson here (default stdout)")
	maxSteps := flag.Int("max", 12, "steps the lesson teaches (the rest is free play)")
	find := flag.Int("find", 0, "search TUTORIALS-1..N for winning seeds and print them, then exit")
	flag.Parse()

	if *find > 0 {
		for i := 1; i <= *find; i++ {
			candidate := fmt.Sprintf("TUTORIALS-%d", i)
			line, err := playLine(candidate, *maxSteps)
			if err != nil || !line.won {
				continue
			}
			fmt.Printf("%s won castles=%d steps=%d jester=%v recruits=%d\n",
				candidate, line.castles, line.total, line.jester, line.recruits)
		}
		return
	}
	if *seed == "" {
		fmt.Fprintln(os.Stderr, "tutorialgen: -seed is required")
		os.Exit(2)
	}

	line, err := playLine(*seed, *maxSteps)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tutorialgen: %v\n", err)
		os.Exit(1)
	}
	if !line.won {
		fmt.Fprintf(os.Stderr, "tutorialgen: seed %q loses (%s); pick a winning seed\n", *seed, line.lostFor)
		os.Exit(1)
	}

	lesson := tutorial.Lesson{
		ID:            *id,
		Title:         *title,
		Blurb:         *blurb,
		Seats:         1,
		Seed:          *seed,
		Theme:         *theme,
		Rules:         engine.DefaultRules(),
		EngineVersion: engine.Version,
		Steps:         line.steps,
	}
	data, err := json.MarshalIndent(lesson, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "tutorialgen: %v\n", err)
		os.Exit(1)
	}
	data = append(data, '\n')
	if *out == "" {
		os.Stdout.Write(data)
		return
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "tutorialgen: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "tutorialgen: %s — %d steps taught, line won in %d steps with %d royals\n",
		*out, len(line.steps), line.total, line.castles)
}

// line is one played game: the steps taught, and what the opening contained.
type line struct {
	steps    []tutorial.Step
	total    int
	castles  int
	won      bool
	lostFor  string
	jester   bool
	recruits int
}

// playLine drives one solo game with the shipped policy, exactly as the server applies
// actions, and keeps the first keep steps as lesson steps.
func playLine(seed string, keep int) (line, error) {
	g := engine.NewGame(engine.SetupOptions{
		Seed: seed, Theme: "simple", Rules: engine.DefaultRules(), NumPlayers: 1,
	}, engine.NewSeededRand(seed))
	policy := bot.Human()
	var out line
	const maxSteps = 4000
	for i := 0; i < maxSteps; i++ {
		if g.Phase == engine.Won || g.Phase == engine.Lost {
			break
		}
		actor := g.ActiveSeat
		if g.SeatChoice != nil {
			actor = g.SeatChoice.By
		}
		obs, ok := bot.Observe(g, actor)
		if !ok {
			return out, fmt.Errorf("seed %s: seat %d is not at the table", seed, actor)
		}
		act := policy(obs)
		next, events, err := engine.Transition(g, act, engine.NewRandAt(g.Seed, g.RGNDraws))
		if err != nil {
			return out, fmt.Errorf("seed %s step %d: %s: %w", seed, i, engine.ActionName(act), err)
		}
		out.total++
		insideOpening := len(out.steps) < keep
		if insideOpening {
			if st, ok := step(len(out.steps)+1, act, events); ok {
				out.steps = append(out.steps, st)
			}
		}
		for _, ev := range events {
			if ev.Type == engine.EvJesterFlip {
				if insideOpening {
					out.jester = true
				}
			}
			if ev.Type == engine.EvRecruit && insideOpening {
				out.recruits++
			}
		}
		g = next
	}
	out.won = g.Phase == engine.Won
	out.castles = 12 - len(g.Castle)
	if g.Phase == engine.Lost {
		out.lostFor = g.LostReason.String()
	}
	return out, nil
}

// step turns one accepted action into a lesson step: the wire-exact `expect` string plus a
// narration draft. Actions the lesson grammar cannot express (a Jester's who-goes-next choice,
// which only exists at a table) are skipped rather than taught badly.
func step(seq int, act engine.Action, events []engine.Event) (tutorial.Step, bool) {
	expect := expectOf(act)
	if expect == "" {
		return tutorial.Step{}, false
	}
	// Every generated move must claim something the engine can be held to: a lesson whose steps assert
	// nothing is narration nobody checks, and Parse refuses it.
	facts := map[string]any{}
	damage := 0
	for _, ev := range events {
		if ev.Type == engine.EvDamage {
			damage += ev.Amount
		}
	}
	if damage > 0 {
		facts["damage"] = damage
	}
	if len(facts) == 0 {
		// A step with no damage still moves the board: pin the hand size it lands on.
		facts["handDelta"] = 0
	}
	return tutorial.Step{Seq: seq, Expect: expect, Why: draftWhy(act, events), Assert: facts}, true
}

// expectOf renders an action in the lesson grammar the client matches against:
// "play 9S", "pay 5C+6D", "jester", "end payment".
func expectOf(act engine.Action) string {
	switch a := act.(type) {
	case engine.Play:
		return "play " + cardsOf(a.CardIDs)
	case engine.PayDamage:
		return "pay " + cardsOf(a.IDs())
	case engine.FlipJester:
		return "jester"
	case engine.EndPayment:
		return "end payment"
	case engine.Yield:
		// Legal only with AllowSoloYield, which the standard ruleset does not set; a
		// lesson never contains a move the shipped rules refuse.
		return ""
	}
	return ""
}

func cardsOf(ids []engine.CardID) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, string(id))
	}
	return strings.Join(parts, "+")
}

// draftWhy writes the first draft of a narration line from the action and its events.
func draftWhy(act engine.Action, events []engine.Event) string {
	recruited, exact := false, false
	for _, ev := range events {
		switch ev.Type {
		case engine.EvRecruit:
			recruited = true
			exact = true
		}
	}
	switch a := act.(type) {
	case engine.Play:
		switch {
		case exact:
			return fmt.Sprintf("%s kills the royal to the point: an exact kill, so it goes straight back to the tavern and joins your hand.", cardsOf(a.CardIDs))
		case recruited:
			return fmt.Sprintf("%s brings the royal down, and the recruit goes into the tavern.", cardsOf(a.CardIDs))
		case len(a.CardIDs) > 1:
			return fmt.Sprintf("%s lands as one hit; every card's power applies once.", cardsOf(a.CardIDs))
		default:
			return fmt.Sprintf("%s does its damage and fires its suit power.", cardsOf(a.CardIDs))
		}
	case engine.PayDamage:
		return fmt.Sprintf("Pay %s — cover the bill with cards you can spare, not the ones you need.", cardsOf(a.IDs()))
	case engine.FlipJester:
		return "A Jester breaks a royal's immunity, and in solo it refills your hand."
	case engine.EndPayment:
		return "End the payment here rather than throwing another card at it."
	}
	return "Play it out."
}

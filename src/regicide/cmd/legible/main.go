// legible measures one moment in the shipped policy's games: a seat that plays, leaves
// the royal alive, and another seat finishes it. A7 wants to put that on the history
// line ("left it at 4 — Ana finished it"), and this tool is the gate in front of that
// work: if the moment does not happen, the line would never print and the feature would
// be dead code. docs/TODO-NEXT.md A7, docs/PLAN-1.1.1.md A7.1.
//
// The corpus is one replay file per game (cmd/coopbench -corpus). Every game is rebuilt
// from its seed and replayed action by action, so the events analysed are the ones the
// engine produced, not a summary.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"regicide/engine"
	"regicide/replay"
)

type pending struct {
	seat   int
	health int
	at     int // action index that left the royal alive
}

func main() {
	dir := flag.String("corpus", "", "directory of replay files (one per game)")
	seats := flag.Int("seats", 0, "only games dealt to this many seats (0 = all)")
	// A royal usually takes several turns to kill, so "someone left it alive and a later
	// seat finished it" is 18 times a game and describes ordinary play, not a decision.
	// The window is what makes the moment mean something: 1 = the very next action kills
	// it (the next seat finished what this one started), 0 = any later action.
	window := flag.Int("window", 1, "how many actions later the kill may land (1 = the next action, 0 = any)")
	verbose := flag.Bool("v", false, "print every moment")
	flag.Parse()
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "legible: -corpus is required")
		os.Exit(2)
	}

	files, err := filepath.Glob(filepath.Join(*dir, "*.jsonl"))
	if err != nil || len(files) == 0 {
		fmt.Fprintf(os.Stderr, "legible: no replay files in %s\n", *dir)
		os.Exit(2)
	}
	sort.Strings(files)

	var (
		games, skipped, broken int
		actions, played        int
		moments, gamesWith     int
		bySeat                 = map[int]int{}
		totalActions           int
	)

	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			broken++
			continue
		}
		r, err := replay.Read(f)
		f.Close()
		if err != nil {
			broken++
			continue
		}
		if *seats != 0 && r.Header.NumPlayers != *seats {
			skipped++
			continue
		}
		game, err := r.Build()
		if err != nil {
			broken++
			continue
		}
		games++
		rng := engine.NewRandAt(game.Seed, game.RGNDraws)
		left := map[engine.CardID][]pending{}
		gameMoments := 0
		for idx, step := range r.Steps {
			act, err := engine.UnmarshalAction(step.Action)
			if err != nil {
				broken++
				break
			}
			before := game
			actor := before.ActiveSeat
			if before.SeatChoice != nil {
				actor = before.SeatChoice.By
			}
			royal := before.Enemy.ID
			next, events, err := engine.Transition(game, act, rng)
			if err != nil {
				broken++
				break
			}
			actions++
			playedNow := false
			killed := false
			for _, ev := range events {
				switch ev.Type {
				case engine.EvPlay:
					if len(ev.Cards) > 0 {
						playedNow = true
					}
				case engine.EvDefeat:
					if len(ev.Cards) > 0 && ev.Cards[0] == royal {
						killed = true
					}
				}
			}
			if playedNow {
				played++
				// Health left on this royal after the play. A royal that died is not a
				// "left it" moment; the kill is the other half of the story.
				if !killed && next.Enemy.ID == royal {
					left[royal] = append(left[royal], pending{seat: actor, health: next.EnemyHealth() - next.Damage, at: idx})
				}
			}
			if killed {
				for _, p := range left[royal] {
					if p.seat == actor {
						continue
					}
					// window counts the actions between leaving it and the kill: 1 means the
					// kill was the very next action, which is the cooperative moment A7
					// describes ("left it at 4 — Ana finished it").
					if *window > 0 && idx-p.at > *window {
						continue
					}
					moments++
					gameMoments++
					bySeat[p.seat]++
					if *verbose {
						fmt.Printf("%s: seat %d left %s at %d, seat %d finished it %d action(s) later\n",
							filepath.Base(path), p.seat, royal, p.health, actor, idx-p.at)
					}
				}
				delete(left, royal)
			}
			game = next
		}
		totalActions += len(r.Steps)
		if gameMoments > 0 {
			gamesWith++
		}
	}

	fmt.Printf("corpus        %s\n", *dir)
	fmt.Printf("games         %d (%d skipped by -seats, %d unreadable)\n", games, skipped, broken)
	fmt.Printf("actions       %d (%d with a play)\n", actions, played)
	fmt.Printf("moments       %d games with at least one: %d (%.1f%%)\n", moments, gamesWith, pct(gamesWith, games))
	if moments > 0 {
		fmt.Printf("per game      %.2f   per 100 actions %.2f\n", float64(moments)/float64(games), 100*float64(moments)/float64(actions))
		for seat := 0; seat < 8; seat++ {
			if n := bySeat[seat]; n > 0 {
				fmt.Printf("left by seat  %d: %d\n", seat, n)
			}
		}
	}
}

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return 100 * float64(a) / float64(b)
}

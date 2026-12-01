// coopbench measures the co-op bot against seeds, offline and fast.
//
//	go run regicide/cmd/coopbench -n 200 -seats 3 -policy greedy
//
// It reports the numbers the plan asks for — win rate, royals cleared, turns, and the
// reason a game was lost — so a policy change is a measurement instead of an opinion.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"regicide/bot"
	"regicide/engine"
)

func main() {
	n := flag.Int("n", 200, "games to play")
	seats := flag.Int("seats", 3, "players at the table")
	policyName := flag.String("policy", "greedy", "greedy | random")
	seedBase := flag.String("seed", "BENCH", "seed prefix")
	verbose := flag.Bool("v", false, "print every game")
	// Corpus generation: one verified replay per game, and optionally one combined
	// training file (state + legal + chosen + outcome per decision). See
	// docs/REPLAY-FORMAT.md.
	corpusDir := flag.String("corpus", "", "write one verified replay per game to this directory")
	trainingFile := flag.String("training", "", "write a combined training corpus (JSONL) to this file")
	// Measurement hygiene. A substituted action means the policy asked for something the
	// rules refuse, so the game that was played is not the game the policy wanted; a run
	// with any substitution cannot be a baseline (docs/BENCH.md).
	strict := flag.Bool("strict", false, "exit non-zero if the policy proposed an action the rules refused")
	jsonOut := flag.String("json", "", "write a machine-readable summary, including per-seed rows, to this path")
	mixPolicy := flag.String("mix", "", "policy for every seat except seat 0 (mixed-table benches)")
	// The perfect-information ceiling probe. It exists to answer "is the bot limited by what
	// it cannot see, or by what it does with what it sees?" — and the answer decides whether
	// the next work is the determiniser or the search.
	oracle := flag.Bool("oracle", false, "BENCH ONLY: let search policies see the true game (measures the hidden-information ceiling)")
	flag.Parse()

	bot.UseOracle(*oracle)

	policies, err := policiesFor(*policyName, *mixPolicy, *seats)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	// The training file is opened once; each game's verified decisions are appended.
	var training *os.File
	var enc *json.Encoder
	decisions := 0
	if *trainingFile != "" {
		if err := os.MkdirAll(filepathDir(*trainingFile), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var err error
		training, err = os.Create(*trainingFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		defer training.Close()
		enc = json.NewEncoder(training)
	}

	start := time.Now()
	tally := bot.Tally{}
	castleSpread := make([]int, 0, *n)
	perSeed := make([]seedRow, 0, *n)
	failures := 0
	recorded := 0
	for i := 0; i < *n; i++ {
		seed := fmt.Sprintf("%s-%d", *seedBase, i)
		var actions []engine.Action
		res, subs, err := bot.PlayTableStrict(seed, policies)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", seed, err)
			failures++
			continue
		}
		// Replay the same game for the corpus and the training rows. The bench itself
		// never records, so a measurement run costs nothing when neither is asked for.
		if *corpusDir != "" || *trainingFile != "" {
			actions, err = replayActions(seed, policies)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s: replay: %v\n", seed, err)
				failures++
				continue
			}
		}
		if subs > 0 {
			fmt.Fprintf(os.Stderr, "%s: %d illegal actions were substituted\n", seed, subs)
		}
		if *corpusDir != "" || *trainingFile != "" {
			dir := *corpusDir
			if dir == "" {
				dir = os.TempDir()
			}
			path, recs, err := recordGame(dir, seed, *seats, actions)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s: corpus: %v\n", seed, err)
				failures++
				continue
			}
			recorded++
			if enc != nil {
				for j := range recs {
					if err := enc.Encode(&recs[j]); err != nil {
						fmt.Fprintf(os.Stderr, "%s: training: %v\n", seed, err)
						failures++
						break
					}
					decisions++
				}
			}
			if *verbose && path != "" {
				fmt.Printf("%-16s corpus %s (%d steps)\n", seed, path, len(actions))
			}
		}
		tally.Add(res)
		castleSpread = append(castleSpread, res.Castles)
		perSeed = append(perSeed, seedRow{
			Seed: seed, Won: res.Won, Castles: res.Castles,
			Turns: res.Turns, LostFor: res.LostFor, Subs: res.Subs,
		})
		if *verbose {
			fmt.Printf("%-16s castles %2d turns %3d won %v lost %s\n", seed, res.Castles, res.Turns, res.Won, res.LostFor)
		}
	}
	if failures > 0 {
		os.Exit(1)
	}
	dur := time.Since(start)
	sort.Ints(castleSpread)
	median := 0
	if len(castleSpread) > 0 {
		median = castleSpread[len(castleSpread)/2]
	}
	fmt.Printf("policy %s, %d seats, %d games in %s\n", *policyName, tally.Games, *seats, dur.Round(time.Millisecond))
	fmt.Printf("  wins            %6.1f %%\n", tally.WinRate()*100)
	fmt.Printf("  royals cleared  %6.2f / 12 (median %d)\n", tally.CastlesPerGame(), median)
	fmt.Printf("  turns           %6.1f (max %d)\n", tally.TurnsPerGame(), tally.MaxTurns)
	fmt.Printf("  substitutions   %6d\n", tally.Subs)
	if *corpusDir != "" || *trainingFile != "" {
		fmt.Printf("  corpus          %6d game(s), %d decisions\n", recorded, decisions)
		if *corpusDir != "" {
			fmt.Printf("  replay dir      %s\n", *corpusDir)
		}
		if *trainingFile != "" {
			fmt.Printf("  training        %s\n", *trainingFile)
		}
	}
	for _, reason := range sortedKeys(tally.LostFor) {
		fmt.Printf("  lost: %-14s %4d\n", reason, tally.LostFor[reason])
	}

	// Written only when the run is fit to publish. The strict exit used to come after this,
	// leaving a complete summary behind for a run that had just failed its own integrity
	// check, and a caller that ignored the exit status would file it as a measurement.
	writeSummary := *jsonOut != "" && !(*strict && tally.Subs > 0)
	if writeSummary {
		sum := summary{
			Policy: *policyName, Mix: *mixPolicy, Seats: *seats, N: *n,
			SeedPrefix: *seedBase, Games: tally.Games, Wins: tally.Wins,
			WinRate: tally.WinRate(), Royals: tally.CastlesPerGame(),
			Turns: tally.TurnsPerGame(), MaxTurns: tally.MaxTurns,
			LostFor: tally.LostFor, Subs: tally.Subs,
			DurationMs: dur.Milliseconds(), Oracle: *oracle, PerSeed: perSeed,
		}
		if err := writeJSON(*jsonOut, sum); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("  summary         %s\n", *jsonOut)
	}

	if *strict && tally.Subs > 0 {
		fmt.Fprintf(os.Stderr, "strict: %d substituted actions; this run cannot be a baseline\n", tally.Subs)
		os.Exit(1)
	}
}

// policiesFor builds one policy per seat. A mix policy fills every seat but the first,
// which is how a candidate is measured beside a full table of regulars.
func policiesFor(name, mix string, seats int) ([]bot.Policy, error) {
	first, err := lookupPolicy(name)
	if err != nil {
		return nil, err
	}
	out := make([]bot.Policy, seats)
	for i := range out {
		out[i] = first
	}
	if mix != "" {
		rest, err := lookupPolicy(mix)
		if err != nil {
			return nil, err
		}
		for i := 1; i < seats; i++ {
			out[i] = rest
		}
	}
	return out, nil
}

func lookupPolicy(name string) (bot.Policy, error) {
	if name == "random" {
		return bot.Random(rand.New(rand.NewSource(1))), nil
	}
	if p, ok := bot.Policies()[name]; ok {
		return p, nil
	}
	names := []string{"random"}
	for name := range bot.Policies() {
		names = append(names, name)
	}
	sort.Strings(names)
	return nil, fmt.Errorf("unknown policy %q (choose %s)", name, strings.Join(names, ", "))
}

// replayActions re-runs a seed and records every action, for corpus and training output.
func replayActions(seed string, policies []bot.Policy) ([]engine.Action, error) {
	var actions []engine.Action
	_, _, err := bot.PlayTableWithStrict(seed, policies, func(_ engine.Game, act engine.Action) {
		actions = append(actions, act)
	})
	return actions, err
}

func filepathDir(p string) string {
	d := filepath.Dir(p)
	if d == "." {
		return "."
	}
	return d
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

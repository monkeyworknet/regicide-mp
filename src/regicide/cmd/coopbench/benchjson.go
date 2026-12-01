package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// seedRow is one game, kept so a later run can be compared against this one on the same
// seeds (a paired comparison, which is far more sensitive than two independent rates).
type seedRow struct {
	Seed    string `json:"seed"`
	Won     bool   `json:"won"`
	Castles int    `json:"castles"`
	Turns   int    `json:"turns"`
	LostFor string `json:"lostFor,omitempty"`
	Subs    int    `json:"subs"`
}

// summary is the machine-readable form of one bench run. scripts/bench.sh collects these
// into docs/bench/baseline.json and docs/BOT-RESULTS.md.
type summary struct {
	Policy     string         `json:"policy"`
	Mix        string         `json:"mix,omitempty"`
	Seats      int            `json:"seats"`
	N          int            `json:"n"`
	SeedPrefix string         `json:"seedPrefix"`
	Games      int            `json:"games"`
	Wins       int            `json:"wins"`
	WinRate    float64        `json:"winRate"`
	Royals     float64        `json:"royals"`
	Turns      float64        `json:"turns"`
	MaxTurns   int            `json:"maxTurns"`
	LostFor    map[string]int `json:"lostFor"`
	Subs       int            `json:"subs"`
	DurationMs int64          `json:"durationMs"`
	// Oracle records that this run let search policies see the true game. It is written into
	// the data so no report can quietly file a clairvoyant run beside a real one.
	Oracle  bool      `json:"oracle,omitempty"`
	PerSeed []seedRow `json:"perSeed"`
}

func writeJSON(path string, v any) error {
	if d := filepath.Dir(path); d != "." && d != "" {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

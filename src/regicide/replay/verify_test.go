package replay

import (
	"testing"

	"regicide/engine"
)

// TestBuildAppliesTheAuthoredOpening is F8's fixture. A lesson records a replay like any other game, but its
// board comes from the lesson, not the seed; without the opening in the header Build rebuilt the seeded deal
// and every lesson replay failed its own hashes.
func TestBuildAppliesTheAuthoredOpening(t *testing.T) {
	opening := &engine.Opening{
		Enemy:       "JH",
		Castle:      []engine.CardID{"QS"},
		Hand:        []engine.CardID{"2H"},
		Tavern:      []engine.CardID{"3C"},
		JestersLeft: 1,
	}
	r := &Replay{Header: &Header{
		Format: Format, Version: Version, Engine: engine.Version,
		Mode: "solo", Seed: "SEEDED-DEAL", SeedRandom: false, Theme: "official",
		Rules: engine.DefaultRules(), NumPlayers: 1,
		Players: []Player{{Seat: 0, Name: "player"}},
		Opening: opening,
	}}
	g, err := r.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if g.Enemy.ID != "JH" {
		t.Fatalf("rebuilt enemy = %s, want the authored JH: the opening was dropped", g.Enemy.ID)
	}
	if len(g.Players[0].Hand) != 1 {
		t.Fatalf("rebuilt hand holds %d cards, want the authored 1", len(g.Players[0].Hand))
	}
	// A header without an opening still builds from the seed, so version-1 files keep working.
	copyHeader := *r.Header
	copyHeader.Opening = nil
	plain := &Replay{Header: &copyHeader}
	if _, err := plain.Build(); err != nil {
		t.Fatalf("a replay with no opening must still build: %v", err)
	}
}

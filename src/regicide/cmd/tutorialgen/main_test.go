package main

import (
	"encoding/json"
	"testing"

	"regicide/engine"
	"regicide/tutorial"
)

// TestGeneratedLineParsesAsALesson is the contract between the generator and the loader.
//
// The generator emits a file the server validates at boot, so a change to either side that the
// other does not know about would ship a lesson that fails to load — or worse, loads with steps
// that cannot be replayed. Generating a real seed and parsing it back is the cheap proof.
func TestGeneratedLineParsesAsALesson(t *testing.T) {
	line, err := playLine("TUTORIALS-169", 12)
	if err != nil {
		t.Fatalf("playLine: %v", err)
	}
	if !line.won {
		t.Fatalf("the reference seed stopped winning: %s", line.lostFor)
	}
	if len(line.steps) == 0 {
		t.Fatal("no steps generated")
	}
	raw, err := json.Marshal(tutorial.Lesson{
		ID: "generated", Title: "generated", Blurb: "generated", Seats: 1,
		Seed: "TUTORIALS-169", Theme: "simple", Rules: engine.DefaultRules(),
		EngineVersion: engine.Version, Steps: line.steps,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	lesson, err := tutorial.Parse(raw)
	if err != nil {
		t.Fatalf("tutorial.Parse refused the generator's own output: %v", err)
	}
	// The parsed form is what the wire carries, and the numbers must be contiguous: a skipped
	// action that reused a seq would fail here.
	for i, st := range lesson.Steps {
		if st.Seq != i+1 {
			t.Fatalf("step %d has seq %d", i+1, st.Seq)
		}
		if st.Kind == "" {
			t.Fatalf("step %d (%s) did not parse", st.Seq, st.Expect)
		}
	}
}

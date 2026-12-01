package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"regicide/bot"
)

// stripComments removes // and /* */ comments before a source scan.
//
// These tests search the server package for identifiers, and a comment that merely mentions
// one ("only bot.DefaultPolicy() may be seated") is not a use. Without this, documenting the
// rule would break the test that enforces it — the fastest way to get a guard deleted.
var (
	lineComment  = regexp.MustCompile(`(?m)//.*$`)
	blockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
)

func stripComments(src []byte) string {
	s := blockComment.ReplaceAllString(string(src), "")
	return lineComment.ReplaceAllString(s, "")
}

// TestTheServerCannotConstructTheRetiredPolicy pins 1.0.0's one-bot rule at the seam that
// actually matters. bot.LegacyPolicy exists so the bench can still measure the bot 0.9.x
// shipped; the server must never reach for it, because a bot seat is a seat and the table
// has no way to ask which policy it got.
//
// The check reads the package's own sources. That is deliberately blunt: a behavioural test
// would only catch a re-enable on the seeds it happens to run, and this is a rule about what
// code may exist, not about what one game does.
func TestTheServerCannotConstructTheRetiredPolicy(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	// The retired policy, and the bench-only search. ADR-014 says no server path constructs
	// either; this list is what makes that sentence true rather than aspirational.
	banned := []string{
		"HumanEngine()", "LegacyPolicy()", "humanEngineWeights()",
		"Lookahead(", "Determinise(", "OracleWorld",
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		code := stripComments(src)
		for _, b := range banned {
			if strings.Contains(code, b) {
				t.Errorf("%s reaches %s; only bot.DefaultPolicy() may be seated, and the search is bench-only", name, b)
			}
		}
	}
}

// TestTheSeatedBotIsTheShippedPolicy is the other half: the one policy the server does
// construct is the shipped one. It compares against the exported constructor rather than a
// weight literal, so retuning the bot cannot break this test for the wrong reason.
func TestTheSeatedBotIsTheShippedPolicy(t *testing.T) {
	if bot.DefaultPolicy() == nil {
		t.Fatal("DefaultPolicy returned nil")
	}
	// A policy is a function value, so identity is not available; the useful assertion is
	// that the symbol the server calls is the symbol the bot package exports for seating.
	// The source check above covers the absence of the retired one; this covers the presence
	// of the right one in the file that seats bots.
	src, err := os.ReadFile("room_bots.go")
	if err != nil {
		t.Fatalf("read room_bots.go: %v", err)
	}
	if !strings.Contains(stripComments(src), "bot.DefaultPolicy()") {
		t.Fatal("room_bots.go no longer seats bot.DefaultPolicy()")
	}
}

// TestNoLadderInAnyProjection pins the removal at the wire: a client cannot be told a
// strength that no longer exists. It would be easy to reintroduce the field on the view
// struct and leave the seat book alone, so this reads the projection source rather than a
// single response.
func TestNoLadderInAnyProjection(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		code := stripComments(src)
		for _, banned := range []string{"BotLevel", "botLevel", "bot.Level"} {
			if strings.Contains(code, banned) {
				t.Errorf("%s still carries the ladder: %s", name, banned)
			}
		}
	}
}

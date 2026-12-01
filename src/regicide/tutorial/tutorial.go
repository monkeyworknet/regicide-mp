// Package tutorial carries the scripted lessons: a named seed, a card set, and the line of
// play a lesson follows.
//
// A tutorial is a replay plus narration (docs/TODO-NEXT.md §2). The file on disk holds the
// readable form — `"expect": "play 9S"` — and this package is the ONLY parser of that grammar;
// the wire carries the parsed form, so the client never re-implements it. That is deliberate:
// two parsers over one file drift, and the drift shows up as a lesson that silently stops
// advancing.
//
// Loading is a boot-time operation and it fails loudly. A malformed lesson is a build defect,
// not a runtime state: shipping a lesson whose step 4 is illegal would strand every new player
// in it, and the replay test (tutorial_test.go) is what proves it does not.
package tutorial

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"regicide/engine"
)

//go:embed data/*.json
var files embed.FS

// Kind is the action a step expects, in the engine's own wire vocabulary.
const (
	KindPlay   = "play"
	KindPay    = "pay_damage"
	KindYield  = "yield"
	KindJester = "flip_jester"
	KindEndPay = "end_payment"
	// KindTour shows one area of the board and asks for no action; KindWatch is the same
	// thing after a move. Both are narration, not moves.
	KindTour      = "tour"
	KindWatch     = "watch"
	kindAllowance = 20 // steps a lesson may hold; a longer one is a game, not a lesson
)

// Card is one card named by a step, parsed from its short id ("9S", "10H", "AH").
type Card struct {
	ID string `json:"id"`
}

// Step is one instruction. Seq is 1-based and strictly increasing; Kind and Cards are the
// parsed form of the file's Expect string.
type Step struct {
	Seq     int            `json:"seq"`
	Chapter int            `json:"chapter,omitempty"`
	Kind    string         `json:"kind,omitempty"`
	Focus   string         `json:"focus,omitempty"`
	Expect  string         `json:"expect,omitempty"`
	Why     string         `json:"why,omitempty"`
	Assert  map[string]any `json:"assert,omitempty"`
	Cards   []Card         `json:"cards,omitempty"`
}

// Lesson is one scripted game.
type Lesson struct {
	Format        int                `json:"format"`
	ID            string             `json:"id"`
	Title         string             `json:"title"`
	Blurb         string             `json:"blurb"`
	Seats         int                `json:"seats"`
	Seed          string             `json:"seed"`
	Theme         string             `json:"theme"`
	ThemeInherit  bool               `json:"themeInherit,omitempty"`
	Rules         engine.RuleOptions `json:"rules"`
	Chapters      []string           `json:"chapters,omitempty"`
	EngineVersion int                `json:"engineVersion"`
	Steps         []Step             `json:"steps"`
	Opening       *engine.Opening    `json:"opening,omitempty"`
}

// Registry is the loaded set of lessons, in a stable order.
type Registry struct {
	lessons []Lesson
	byID    map[string]int
}

// ErrUnknownLesson is returned for an id that is not in the registry.
var ErrUnknownLesson = errors.New("no such lesson")

// Load reads the embedded lessons and validates every one of them.
func Load() (*Registry, error) { return loadFS(files) }

// loadFS exists so the tests can feed a broken file without touching the embed.
func loadFS(fsys fs.FS) (*Registry, error) {
	names, err := fs.Glob(fsys, "data/*.json")
	if err != nil {
		return nil, fmt.Errorf("tutorial: listing lessons: %w", err)
	}
	sort.Strings(names)
	reg := &Registry{byID: map[string]int{}}
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("tutorial: reading %s: %w", name, err)
		}
		lesson, err := Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("tutorial: %s: %w", name, err)
		}
		// Replay every lesson once at load: a lesson whose assert block contradicts the engine would
		// otherwise ship, and the strip would narrate numbers the board never produced. Parse checks
		// shape; this checks truth.
		if err := assertLessonReplays(lesson); err != nil {
			return nil, fmt.Errorf("tutorial: %s: %w", name, err)
		}
		if err := reg.add(lesson); err != nil {
			return nil, fmt.Errorf("tutorial: %s: %w", name, err)
		}
	}
	if len(reg.lessons) == 0 {
		return nil, errors.New("tutorial: no lessons embedded")
	}
	return reg, nil
}

// assertLessonReplays plays a lesson through the engine and holds every assert block to what the engine
// actually did. It is the boot-time half of the guarantee: Parse says the file is well-formed, this says
// it is true.
func assertLessonReplays(l Lesson) error {
	seed := l.Seed
	if strings.TrimSpace(seed) == "" {
		seed = "LESSON-REPLAY"
	}
	g, err := engine.NewGameWithOpening(engine.SetupOptions{
		Seed: seed, Theme: l.Theme, Rules: l.Rules, NumPlayers: l.Seats, Opening: l.Opening,
	}, engine.NewSeededRand(seed))
	if err != nil {
		return fmt.Errorf("the engine refused the opening: %w", err)
	}
	for _, st := range l.Steps {
		if st.Kind == KindTour || st.Kind == KindWatch {
			continue
		}
		act, err := actionFor(st)
		if err != nil {
			return fmt.Errorf("step %d (%s): %w", st.Seq, st.Expect, err)
		}
		next, events, err := engine.Transition(g, act, engine.NewRandAt(g.Seed, g.RGNDraws))
		if err != nil {
			return fmt.Errorf("step %d (%s) refused by the engine: %w", st.Seq, st.Expect, err)
		}
		if err := AssertStep(st, g, next, events); err != nil {
			return err
		}
		g = next
	}
	return nil
}

func (r *Registry) add(l Lesson) error {
	if _, dup := r.byID[l.ID]; dup {
		return fmt.Errorf("duplicate lesson id %q", l.ID)
	}
	if got := path.Base(l.ID); got != l.ID || strings.ContainsAny(l.ID, `/\`) {
		return fmt.Errorf("lesson id %q must be a plain name", l.ID)
	}
	r.byID[l.ID] = len(r.lessons)
	r.lessons = append(r.lessons, l)
	return nil
}

// All returns every lesson, in file order.
func (r *Registry) All() []Lesson {
	if r == nil {
		return nil
	}
	out := make([]Lesson, len(r.lessons))
	copy(out, r.lessons)
	return out
}

// Get returns one lesson by id.
func (r *Registry) Get(id string) (Lesson, error) {
	if r == nil {
		return Lesson{}, ErrUnknownLesson
	}
	i, ok := r.byID[id]
	if !ok {
		return Lesson{}, ErrUnknownLesson
	}
	return r.lessons[i], nil
}

// Parse reads one lesson file and validates it, including the expect grammar.
func Parse(raw []byte) (Lesson, error) {
	var l Lesson
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		return Lesson{}, fmt.Errorf("parsing: %w", err)
	}
	if err := l.validate(); err != nil {
		return Lesson{}, err
	}
	for i := range l.Steps {
		// A tour stop shows the board and asks for nothing: it carries a focus and narration, no
		// expect string. Anything else must parse, or the step cannot be replayed and does not
		// belong in a lesson.
		if l.Steps[i].Kind == KindTour || l.Steps[i].Kind == KindWatch {
			if strings.TrimSpace(l.Steps[i].Expect) != "" {
				return Lesson{}, fmt.Errorf("step %d: a %s step cannot carry an expect", l.Steps[i].Seq, l.Steps[i].Kind)
			}
			continue
		}
		parsed, err := parseExpect(l.Steps[i].Expect)
		if err != nil {
			return Lesson{}, fmt.Errorf("step %d: %w", l.Steps[i].Seq, err)
		}
		l.Steps[i].Kind = parsed.Kind
		l.Steps[i].Cards = parsed.Cards
	}
	return l, nil
}

func (l Lesson) validate() error {
	switch {
	case strings.TrimSpace(l.ID) == "":
		return errors.New("id is empty")
	case strings.TrimSpace(l.Title) == "":
		return errors.New("title is empty")
	case strings.TrimSpace(l.Blurb) == "":
		return errors.New("blurb is empty")
	case l.Seats < 1 || l.Seats > 4:
		return fmt.Errorf("seats %d is outside 1-4", l.Seats)
	case strings.TrimSpace(l.Seed) == "":
		return errors.New("seed is empty")
	case !engine.ValidSeed(l.Seed):
		return fmt.Errorf("seed %q is not a valid seed", l.Seed)
	case !l.ThemeInherit && strings.TrimSpace(l.Theme) == "":
		return errors.New("theme is empty")
	case l.EngineVersion != engine.Version:
		// A lesson is a replay, and a rules change invalidates replays — the same rule
		// that makes Store.load reject an old session rather than replay it new.
		return fmt.Errorf("engineVersion %d, this build is %d", l.EngineVersion, engine.Version)
	case len(l.Steps) == 0:
		return errors.New("no steps")
	case len(l.Steps) > kindAllowance:
		return fmt.Errorf("%d steps is more than a lesson holds (%d)", len(l.Steps), kindAllowance)
	}
	allowedFocus := map[string]bool{"enemy": true, "tavern": true, "discard": true, "jesters": true, "hand": true, "actions": true, "bill": true}
	for i, st := range l.Steps {
		if st.Seq != i+1 {
			return fmt.Errorf("step %d has seq %d", i+1, st.Seq)
		}
		if strings.TrimSpace(st.Why) == "" {
			return fmt.Errorf("step %d has no narration", st.Seq)
		}
		if st.Focus != "" && !allowedFocus[st.Focus] {
			return fmt.Errorf("step %d: unknown focus %q", st.Seq, st.Focus)
		}
		// A tour stop exists to point at something, and the number scan relies on that area being named
		// (its prose is the one thing the replay cannot check). An empty focus loads a stop that highlights
		// nothing, which is not a teaching step -- so it is refused at boot.
		if (st.Kind == KindTour || st.Kind == KindWatch) && st.Focus == "" {
			return fmt.Errorf("step %d: a %s step must name a focus", st.Seq, st.Kind)
		}
		// A tour or watch step is never replayed, so an assert on one would be data no test ever
		// evaluates: accept it and a lesson can claim anything about a step nobody checks.
		// A step that is replayed must claim something: a move with no assert is narration nothing
		// checks, and the strip would say whatever the author typed.
		if len(st.Assert) == 0 && st.Kind != KindTour && st.Kind != KindWatch {
			return fmt.Errorf("step %d: a %s step must assert at least one fact", st.Seq, st.Kind)
		}
		if len(st.Assert) > 0 && (st.Kind == KindTour || st.Kind == KindWatch) {
			return fmt.Errorf("step %d: a %s step cannot carry an assert", st.Seq, st.Kind)
		}
		for k := range st.Assert {
			switch k {
			case "damage", "doubled", "shieldDelta", "bill", "immunity", "immunityCancelled", "enemyMoves", "recruited", "handDelta", "tavernDelta", "discardDelta", "step4Paid":
			default:
				return fmt.Errorf("step %d: unknown assert key %q", st.Seq, k)
			}
		}
	}
	return nil
}

// parseExpect turns "play 9S+9H" into a kind and cards. It is the single implementation of the
// grammar; the client matches against what Parse produced.
func parseExpect(s string) (Step, error) {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) == 0 {
		return Step{}, errors.New("expect is empty")
	}
	switch {
	case len(fields) == 1 && fields[0] == "yield":
		return Step{Kind: KindYield}, nil
	case len(fields) == 1 && fields[0] == "jester":
		return Step{Kind: KindJester}, nil
	case len(fields) == 2 && fields[0] == "end" && fields[1] == "payment":
		return Step{Kind: KindEndPay}, nil
	case len(fields) == 2 && (fields[0] == "play" || fields[0] == "pay"):
		cards, err := parseCards(fields[1])
		if err != nil {
			return Step{}, err
		}
		kind := KindPlay
		if fields[0] == "pay" {
			kind = KindPay
		}
		return Step{Kind: kind, Cards: cards}, nil
	}
	return Step{}, fmt.Errorf("cannot read expect %q (want \"play 9S\", \"pay 5C+6D\", \"yield\", \"jester\" or \"end payment\")", s)
}

func parseCards(s string) ([]Card, error) {
	parts := strings.Split(s, "+")
	out := make([]Card, 0, len(parts))
	for _, p := range parts {
		p = strings.ToUpper(strings.TrimSpace(p))
		if p == "" {
			return nil, fmt.Errorf("empty card in %q", s)
		}
		if !validCardID(p) {
			return nil, fmt.Errorf("card %q is not a card id (want 9S, 10H, AS, KD)", p)
		}
		out = append(out, Card{ID: p})
	}
	if len(out) == 0 {
		return nil, errors.New("no cards")
	}
	return out, nil
}

// validCardID checks the engine's printable card ids: a rank label plus a suit letter
// ("AS", "10H", "KD"). Jesters are "J1"/"J2" and are never named by a scripted step, because a
// step that spends a Jester is a step with a consequence the lesson has to explain.
func validCardID(id string) bool {
	if len(id) < 2 || len(id) > 3 {
		return false
	}
	suit := id[len(id)-1]
	switch suit {
	case 'C', 'D', 'H', 'S':
	default:
		return false
	}
	switch id[:len(id)-1] {
	case "A", "2", "3", "4", "5", "6", "7", "8", "9", "10", "J", "Q", "K":
		return true
	}
	return false
}

// CardsOf is the short-id list a step names, for comparisons outside this package.
func (st Step) CardsOf() []string {
	out := make([]string, 0, len(st.Cards))
	for _, c := range st.Cards {
		out = append(out, c.ID)
	}
	return out
}

// ActionFor turns a step into the engine action it expects. It is exported because the
// server applies the same mapping when a lesson is replayed by a test, and because the
// client's matcher must agree with it: one mapping, two callers.
func ActionFor(st Step) (engine.Action, error) { return actionFor(st) }

// AssertStep checks a step's asserts against what the engine actually did. Absent keys assert nothing.
//
// This is the function that makes a lesson's numbers true rather than decorative: the replay calls it for
// every step, so a `why` that claims "11 paid" or "shield 15" fails the build at boot when the engine
// disagrees. It used to validate only the key NAMES and return nil -- three reviewers found that the
// assert blocks were dead data, which is worse than having none.
func AssertStep(step Step, before, after engine.State, events []engine.Event) error {
	for k, want := range step.Assert {
		got, err := assertValue(k, before, after, events)
		if err != nil {
			return fmt.Errorf("step %d: %w", step.Seq, err)
		}
		if got != want && !(isNumber(want) && isNumber(got) && num(want) == num(got)) {
			return fmt.Errorf("step %d: assert %s: lesson claims %v, the engine says %v", step.Seq, k, want, got)
		}
	}
	return nil
}

// assertValue reads one assert key off the two states. Damage and shield are the ENGINE's totals for the
// current royal, so a claim of "damage 9" means the total after the play, not a delta -- except for the
// keys whose names say delta.
func assertValue(key string, before, after engine.State, events []engine.Event) (any, error) {
	switch key {
	case "damage":
		// The damage THIS step dealt, from the event the engine logged -- not the running total, and not
		// a state delta (a kill resets the counter, so a delta would read 0).
		total := 0
		for _, e := range events {
			if e.Type == engine.EvDamage {
				total += e.Amount
			}
		}
		return total, nil
	case "shieldDelta":
		return after.Shield - before.Shield, nil
	case "bill":
		return after.Step4Required, nil
	case "step4Paid":
		return after.Step4Paid, nil
	case "handDelta":
		return handSize(after, 0) - handSize(before, 0), nil
	case "tavernDelta":
		return len(after.Tavern) - len(before.Tavern), nil
	case "discardDelta":
		return len(after.Discard) - len(before.Discard), nil
	case "doubled":
		// A club doubled this play iff the engine's damage is exactly twice the cards' value.
		for _, e := range events {
			if e.Type == engine.EvDamage {
				return e.Amount == 2*playValue(step0Cards(events)) && e.Amount > 0, nil
			}
		}
		return false, nil
	case "recruited":
		for _, e := range events {
			if e.Type == engine.EvRecruit {
				return true, nil
			}
		}
		return false, nil
	case "enemyMoves":
		// "tavern" only happens on an exact kill; anything else that removes the royal sends it to the discard.
		moved := string(before.Enemy.ID) != string(after.Enemy.ID) || len(after.Discard) > len(before.Discard)
		if !moved {
			return "", nil
		}
		exact := false
		for _, e := range events {
			if e.Type == engine.EvDefeat && strings.Contains(e.Note, "exact") {
				exact = true
			}
		}
		if exact {
			return "tavern", nil
		}
		return "discard", nil
	case "immunity":
		// The royal is immune to ITS OWN suit: play that suit and its power does not fire. So the claim is
		// only meaningful when a card of the royal's suit was actually played -- and that is the bug this
		// replaces: asking "did the royal's suit power fire" alone answered "immune" for a spade played into
		// a heart royal, where no heart event could ever fire. A claim that can pass while false is worse
		// than no claim, so an immunity assert on a step that does not play the royal's suit is an error.
		played := suitsPlayed(events)
		if !played[before.Enemy.Suit] {
			return nil, fmt.Errorf("assert immunity: no card of the royal's suit (%s) was played, so immunity did not apply", before.Enemy.Suit)
		}
		return !powerFired(before.Enemy.Suit, events), nil
	case "immunityCancelled":
		return after.ImmunityCancelled, nil
	}
	return nil, fmt.Errorf("assert %s: unknown key", key)
}

func handSize(s engine.State, seat int) int {
	if seat < len(s.Players) {
		return len(s.Players[seat].Hand)
	}
	return 0
}

func damageAdded(before, after engine.State) int {
	// A defeat cascade resets Damage, so a kill reports the damage it dealt as the drop to zero.
	if after.Damage < before.Damage {
		return 0
	}
	return after.Damage - before.Damage
}

func playValue(cards []engine.Card) int {
	total := 0
	for _, c := range cards {
		total += idValue(string(c.ID))
	}
	return total
}

// idValue reads a card id the way the engine values a play: ace 1, numbers face value, jack 10, queen 15,
// king 20. The ids in events are enough; a Card zero value would value every card at nothing.
func idValue(id string) int {
	id = strings.ToUpper(strings.TrimSpace(id))
	if len(id) < 2 {
		return 0
	}
	rank := id[:len(id)-1]
	switch rank {
	case "A":
		return 1
	case "J":
		return 10
	case "Q":
		return 15
	case "K":
		return 20
	case "JOKER":
		return 0
	}
	n := 0
	for _, r := range rank {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// step0Cards pulls the played cards out of the play event, which is how the assert knows what was played.
func step0Cards(events []engine.Event) []engine.Card {
	for _, e := range events {
		if e.Type == engine.EvPlay {
			out := make([]engine.Card, 0, len(e.Cards))
			for _, id := range e.Cards {
				out = append(out, engine.Card{ID: id})
			}
			return out
		}
	}
	return nil
}

// suitsPlayed is the set of suits the step actually played, from the engine's own events.
func suitsPlayed(events []engine.Event) map[engine.Suit]bool {
	out := map[engine.Suit]bool{}
	for _, e := range events {
		if e.Type != engine.EvPlay {
			continue
		}
		for _, id := range e.Cards {
			if suit, ok := suitOfID(id); ok {
				out[suit] = true
			}
		}
	}
	return out
}

// suitOfID reads the suit from a wire card id: the last character of a pip or court card ("9S", "10H",
// "AC"). A Jester ("J1"/"J2") has none.
func suitOfID(id engine.CardID) (engine.Suit, bool) {
	s := string(id)
	if s == "" {
		return engine.NoSuit, false
	}
	switch s[len(s)-1] {
	case 'C':
		return engine.Clubs, true
	case 'D':
		return engine.Diamonds, true
	case 'H':
		return engine.Hearts, true
	case 'S':
		return engine.Spades, true
	}
	return engine.NoSuit, false
}

func powerFired(suit engine.Suit, events []engine.Event) bool {
	for _, e := range events {
		switch suit {
		case engine.Spades:
			if e.Type == engine.EvShield {
				return true
			}
		case engine.Clubs:
			if e.Type == engine.EvDamage {
				return true
			}
		case engine.Hearts:
			if e.Type == engine.EvHearts {
				return true
			}
		case engine.Diamonds:
			if e.Type == engine.EvDraw {
				return true
			}
		}
	}
	return false
}

func isNumber(v any) bool {
	switch v.(type) {
	case int, int64, float64, json.Number:
		return true
	}
	return false
}

func num(v any) float64 {
	switch n := v.(type) {
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case float64:
		return n
	case json.Number:
		f, _ := n.Float64()
		return f
	}
	return 0
}

func actionFor(st Step) (engine.Action, error) {
	ids := make([]engine.CardID, 0, len(st.Cards))
	for _, c := range st.Cards {
		ids = append(ids, engine.CardID(c.ID))
	}
	switch st.Kind {
	case KindPlay:
		if len(ids) == 0 {
			return nil, errors.New("a play step names no cards")
		}
		return engine.Play{CardIDs: ids}, nil
	case KindPay:
		if len(ids) == 0 {
			return nil, errors.New("a payment step names no cards")
		}
		return engine.PayDamage{CardIDs: ids}, nil
	case KindJester:
		return engine.FlipJester{}, nil
	case KindEndPay:
		return engine.EndPayment{}, nil
	case KindYield:
		// Legal only under AllowSoloYield, which the standard ruleset does not set: a
		// lesson never teaches a move the shipped rules refuse.
		return nil, errors.New("yield is not available under the standard rules")
	}
	return nil, fmt.Errorf("step kind %q has no action", st.Kind)
}

// Matches reports whether an accepted action is the one the step asks for.
//
// The comparison is kind plus a card SET: the engine applies a payment in the order the ids
// arrive, but which card pays first is not the lesson, and forcing a fixed order would make a
// correct move look wrong. This is the server-side twin of web/tutorial.js matchesStep — the
// server decides, because the server is the only party that knows what the engine accepted.
func Matches(st Step, act engine.Action) bool {
	if act == nil {
		return false
	}
	if engine.ActionName(act) != st.Kind {
		return false
	}
	want := st.CardsOf()
	switch a := act.(type) {
	case engine.Play:
		return sameCards(want, a.CardIDs)
	case engine.PayDamage:
		return sameCards(want, a.IDs())
	}
	return len(want) == 0
}

func sameCards(want []string, got []engine.CardID) bool {
	if len(want) != len(got) {
		return false
	}
	seen := map[string]int{}
	for _, w := range want {
		seen[w]++
	}
	for _, g := range got {
		seen[string(g)]--
		if seen[string(g)] < 0 {
			return false
		}
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}

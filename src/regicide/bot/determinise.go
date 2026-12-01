package bot

import (
	"hash/fnv"
	"sort"

	"regicide/engine"
)

// Determinise rebuilds a plausible full game from one seat's projection.
//
// This is the single technique worth taking from the reference implementation this plan was
// measured against (ch1nq/regicide): if a policy can only see part of the table, give it
// many complete worlds that are all consistent with what it *can* see, and let it reason
// over the worlds. It is the difference between a bot that shrugs at an unseen tavern and
// one that can ask what is likely to be in there.
//
// The input is a projection and nothing else. A Game would be a cheat, and an Observation
// is lossy by design (it carries no tavern order), so the seam is ClientState, which carries
// the public discard list, the seat rail and the event log. Lookahead builds one from an
// Observation; that path now carries the log too, so the recruit handling below is reachable
// from the only caller rather than inert.
//
// sample is an index, not a seed: the same view and the same index always produce the same
// world, so a search is reproducible and a bench number means something. The randomness is
// keyed from a hash of the public view, never from the game's seed — a projection for a
// named seed exposes Seed and SeedVisible, and a determiner that read them would be
// sampling from the answer key.
//
// Three defects of the reference implementation are guarded here:
//
//   - It dropped the wounded current royal from every sample, because it compared royals by
//     full struct equality after a shuffle. Here the royal is copied verbatim.
//   - It seeded from the process RNG, so runs could not be reproduced. Here a sample is a
//     pure function of (view, index).
//   - It let its agent over-pay in step 4, which the rules forbid. The world returned here
//     is an ordinary Game, so engine.LegalActions is the only source of actions.
func Determinise(st engine.ClientState, sample int) (engine.Game, bool) {
	if st.NumPlayers < 1 || st.NumPlayers > 4 {
		return engine.Game{}, false
	}
	if st.ViewerSeat < 0 || st.ViewerSeat >= st.NumPlayers {
		return engine.Game{}, false
	}
	if st.Enemy == nil {
		return engine.Game{}, false
	}
	if st.Rules.Chaos {
		// Chaos shuffles the twelve royals into one deck, so the ramp that makes the castle
		// reconstructable does not exist. Refuse rather than sample a castle from an
		// assumption the game is not making.
		return engine.Game{}, false
	}
	if logTrimmed(st.Log) {
		// The recruit history is the only record of which royals left the castle by exact
		// kill, and it lives in the log. Once the co-op cap has dropped early events, a
		// recruited royal can no longer be told apart from one still face down, and the
		// sampler would occasionally put it back in the castle (3 of 356 positions with the
		// event removed, review F5). Refusing is the honest answer: the caller falls back to
		// the shipped policy instead of searching a world that may be wrong. A guess here
		// would be a mechanism with no measurement behind it.
		return engine.Game{}, false
	}

	// Everything the seat can actually see, by card ID.
	known := map[engine.CardID]engine.Card{}
	remember := func(cards []engine.CardView) {
		for _, cv := range cards {
			known[cv.ID] = cardFromView(cv)
		}
	}
	remember(st.Hand)
	remember(st.Discard)
	remember(st.AttackArea)

	// The royal on the table is copied exactly. Rebuilding it from a deck would be the
	// reference implementation's first defect: a wounded royal is not equal to a fresh one,
	// and a sample where the fight is against a different royal is not a sample of this game.
	enemy := cardFromView(*st.Enemy)
	known[enemy.ID] = enemy

	// A royal recruited by an exact kill sits on top of the tavern, and that is public: the
	// players watch the card go there. It is therefore neither a card the castle might
	// still hold nor a card whose identity is unknown, and the event log names it. A
	// recruit that has since been drawn into somebody's hand is already in `known`.
	recruited := recruitedRoyals(st)
	for id := range recruited {
		if _, visible := known[id]; visible {
			delete(recruited, id)
		}
	}

	castle, ok := sampleCastle(st, known, recruited, sample)
	if !ok {
		return engine.Game{}, false
	}
	for _, c := range castle {
		known[c.ID] = c
	}

	// What is left must be exactly the other hands plus the tavern. The recruited royals are
	// deliberately not in `known`: they live in the tavern or in a hand, so they belong to
	// that pool. If the count does not add up, the projection and the deck disagree and no
	// honest sample exists; refusing beats inventing cards, because a sample that quietly
	// loses one makes the search reason about a deck the real game does not have.
	residual := make([]engine.Card, 0, 64)
	for _, c := range universe(st.NumPlayers) {
		if _, seen := known[c.ID]; seen {
			continue
		}
		residual = append(residual, c)
	}
	handsTotal := 0
	for i, p := range st.Players {
		if i == st.ViewerSeat || i >= st.NumPlayers {
			continue
		}
		handsTotal += p.HandCount
	}
	if st.NumPlayers == 1 {
		// A solo projection carries no seat rail: there are no other hands.
		handsTotal = 0
	}
	if len(residual) != handsTotal+st.TavernCount {
		return engine.Game{}, false
	}

	shuffleDeterministic(residual, st, sample)

	// A recruited royal still on top of the tavern is the next card drawn, and its identity
	// is public, so it goes back on top after the shuffle. Only the most recent recruit can
	// be in that position; an older one has been drawn or buried underneath.
	base := cursorAfterHands(st)
	if top, ok := newestRecruit(st, recruited); ok {
		for i := base; i < len(residual); i++ {
			if residual[i].ID == top.ID {
				copy(residual[base+1:i+1], residual[base:i])
				residual[base] = top
				break
			}
		}
	}

	players := make([]engine.Player, st.NumPlayers)
	cursor := 0
	for seat := 0; seat < st.NumPlayers; seat++ {
		// Yield legality is per seat and survives across turns (R-044), so a sample that
		// dropped it would offer a yield the real table refuses, or refuse one it allows.
		if seat < len(st.Players) {
			players[seat].YieldedLastTurn = st.Players[seat].Yielded
		}
		if seat == st.ViewerSeat {
			players[seat].Hand = cardsFromViews(st.Hand)
			continue
		}
		n := 0
		if seat < len(st.Players) {
			n = st.Players[seat].HandCount
		}
		if cursor+n > len(residual) {
			return engine.Game{}, false
		}
		players[seat].Hand = append([]engine.Card(nil), residual[cursor:cursor+n]...)
		cursor += n
	}
	tavern := append([]engine.Card(nil), residual[cursor:]...)

	g := engine.Game{
		Version:           st.Version,
		Rules:             st.Rules,
		Theme:             st.Theme,
		Jokers:            append([]string(nil), st.Jokers...),
		Players:           players,
		ActiveSeat:        st.ActiveSeat,
		Castle:            castle,
		Enemy:             enemy,
		Damage:            st.Damage,
		Shield:            st.Shield,
		ImmunityCancelled: st.ImmunityCancelled,
		Tavern:            tavern,
		Discard:           cardsFromViews(st.Discard),
		AttackArea:        cardsFromViews(st.AttackArea),
		MaxHand:           st.MaxHand,
		JestersLeft:       st.JestersLeft,
		JestersUsed:       st.JestersUsed,
		Step4Required:     st.Step4Required,
		Step4Paid:         st.Step4Paid,
		Phase:             phaseOfName(st.Phase),
		TurnNo:            st.TurnNo,
		// The seed is not part of the world a policy may reason about. Leaving it empty
		// keeps a sample from being reproduced through a field the seat was never promised.
		Seed: "",
		// SeedRandom says "the server chose the seed", and it is what gates leaderboard
		// eligibility. A sample with SeedRandom false and Seed "" reads as a NAMED seed,
		// i.e. eligible — the exact opposite of what blanking the seed is for. It is not a
		// live leak today (a sample never leaves the bot), so this closes a trap rather than
		// a bug (review F2, 1.0.0).
		SeedRandom: true,
		// The projection carries the history, so the sample carries it too. No rule reads
		// Game.Log today; the point is that a future one does not silently differ between
		// the real table and the sampled one (review F3, 1.0.0).
		Log: append([]engine.Event(nil), st.Log...),
	}
	if st.PendingSeatChoice != nil {
		g.SeatChoice = &engine.SeatChoice{
			By:   st.PendingSeatChoice.By,
			Next: append([]int(nil), st.PendingSeatChoice.Next...),
		}
	}
	return g, true
}

// cursorAfterHands is where the tavern begins in the residual pool: after every other seat's
// hand. It is used to put a recruited royal back on top of the tavern.
func cursorAfterHands(st engine.ClientState) int {
	total := 0
	for i, p := range st.Players {
		if i == st.ViewerSeat || i >= st.NumPlayers {
			continue
		}
		total += p.HandCount
	}
	return total
}

// universe is every card the game was dealt, before anything was played: the tavern (2-10,
// the Aces, and one or two Jesters) and the twelve royals.
func universe(numPlayers int) []engine.Card {
	suits := []engine.Suit{engine.Clubs, engine.Diamonds, engine.Hearts, engine.Spades}
	cards := make([]engine.Card, 0, 54)
	for r := engine.Ace; r <= engine.Ten; r++ {
		for _, s := range suits {
			cards = append(cards, engine.NewCard(r, s))
		}
	}
	for i := 0; i < engine.JestersInTavern(numPlayers); i++ {
		id := engine.CardID("J2")
		if i == 0 {
			id = "J1"
		}
		cards = append(cards, engine.Card{ID: id, Rank: engine.Joker, Suit: engine.NoSuit})
	}
	for _, r := range []engine.Rank{engine.Jack, engine.Queen, engine.King} {
		for _, s := range suits {
			cards = append(cards, engine.NewCard(r, s))
		}
	}
	return cards
}

// logTrimmed reports whether the projection's event log has lost its earliest events.
//
// A complete log always begins with the setup event at turn 0 — every game logs one — so any
// log that starts at turn 1 or later has been cut. The first version of this checked
// `Turn > 1`, which missed exactly the dangerous case: a trim that keeps a tail inside
// turn 1 has a first event at turn 1 and looks complete while an earlier recruit is gone.
func logTrimmed(log []engine.Event) bool {
	return len(log) > 0 && log[0].Turn != 0
}

// recruitedRoyals collects the royals the log says were recruited by an exact kill. The
// recruit is public information — the card is placed on top of the tavern where everyone can
// see it — so the determiner is entitled to know the identity, which is what stops a
// recruited royal being dealt back into the castle it has already left.
func recruitedRoyals(st engine.ClientState) map[engine.CardID]bool {
	out := map[engine.CardID]bool{}
	for _, ev := range st.Log {
		if ev.Type != engine.EvRecruit {
			continue
		}
		for _, id := range ev.Cards {
			out[id] = true
		}
	}
	return out
}

// newestRecruit returns the last royal recruited, which is the only one that can still be on
// top of the tavern.
func newestRecruit(st engine.ClientState, recruited map[engine.CardID]bool) (engine.Card, bool) {
	if len(recruited) == 0 {
		return engine.Card{}, false
	}
	for i := len(st.Log) - 1; i >= 0; i-- {
		ev := st.Log[i]
		if ev.Type != engine.EvRecruit || len(ev.Cards) == 0 {
			continue
		}
		id := ev.Cards[0]
		if !recruited[id] {
			return engine.Card{}, false
		}
		for _, c := range universe(st.NumPlayers) {
			if c.ID == id {
				return c, true
			}
		}
		return engine.Card{}, false
	}
	return engine.Card{}, false
}

// sampleCastle rebuilds the castle from the royals that are still unaccounted for.
//
// The castle is a pinned ramp — four Jacks, then four Queens, then four Kings — with the low
// end on top. Twelve royals exist, and the projection names every one the seat can see: the
// royal on the table, anything in the public discard or the attack area, and anything in its
// own hand. What is left is the castle plus whatever is in the tavern or another hand, and
// the published suit histogram (CastleSuits) and top-block histogram (NextSuits) pin which
// of those leftover royals are actually face down.
//
// Enumerating the consistent castles is cheap — at most a few hundred subsets of twelve
// cards — and it is what keeps the sampler honest when the histograms pin only part of the
// arrangement. A recruit is preferred out of the castle (it is public and sits on top of the
// tavern). A TRIMMED log is refused outright before this runs: with the history cut, a
// recruited royal cannot be told apart from one still face down, and guessing put it back in
// the castle in 3 of 356 positions.
func sampleCastle(st engine.ClientState, known map[engine.CardID]engine.Card, recruited map[engine.CardID]bool, sample int) ([]engine.Card, bool) {
	suits := []engine.Suit{engine.Clubs, engine.Diamonds, engine.Hearts, engine.Spades}

	// Every royal the seat has not already been shown, in a fixed order so the enumeration
	// and the choice are both reproducible.
	candidates := make([]engine.Card, 0, 12)
	for _, rank := range []engine.Rank{engine.Jack, engine.Queen, engine.King} {
		for _, suit := range suits {
			c := engine.NewCard(rank, suit)
			if _, seen := known[c.ID]; seen {
				continue
			}
			candidates = append(candidates, c)
		}
	}
	if st.CastleCount == 0 {
		return nil, true
	}
	if st.CastleCount > len(candidates) {
		return nil, false
	}

	valid := make([][]engine.Card, 0, 8)
	withRecruits := make([][]engine.Card, 0, 8)
	var walk func(start int, picked []engine.Card)
	walk = func(start int, picked []engine.Card) {
		if len(picked) == st.CastleCount {
			if castleMatches(st, picked) {
				clone := append([]engine.Card(nil), picked...)
				if containsAny(clone, recruited) {
					withRecruits = append(withRecruits, clone)
				} else {
					valid = append(valid, clone)
				}
			}
			return
		}
		for i := start; i < len(candidates); i++ {
			walk(i+1, append(picked, candidates[i]))
		}
	}
	walk(0, nil)

	pick := valid
	if len(pick) == 0 {
		// The log did not cover the recruit, or several arrangements are consistent: any
		// castle that satisfies the published counts is an honest sample.
		pick = withRecruits
	}
	if len(pick) == 0 {
		return nil, false
	}
	// The sample index chooses among the arrangements the published counts allow. That set
	// is usually a single castle — with no recruit every royal is accounted for and the
	// counts pin the rest — so the index mostly varies the hidden hands. It matters when a
	// recruit has been drawn into a hidden hand, because then two arrangements fit.
	chosen := pick[(deterministicIndex(st, len(pick))+sample)%len(pick)]
	return orderCastle(chosen, suits, st, sample), true
}

// castleMatches reports whether a candidate set could be the face-down castle: the published
// per-suit totals match, the ranks present form the tail of the ramp, and the suit mix of the
// lowest rank present matches NextSuits.
func castleMatches(st engine.ClientState, castle []engine.Card) bool {
	suits := []engine.Suit{engine.Clubs, engine.Diamonds, engine.Hearts, engine.Spades}
	totals := [4]int{}
	for _, c := range castle {
		for i, s := range suits {
			if c.Suit == s {
				totals[i]++
			}
		}
	}
	if totals != st.CastleSuits {
		return false
	}
	// The ramp: once a rank is absent, no higher rank may be present.
	seen := map[engine.Rank]bool{}
	lowest := engine.King
	for _, c := range castle {
		seen[c.Rank] = true
		if c.Rank < lowest {
			lowest = c.Rank
		}
	}
	switch lowest {
	case engine.Jack:
		// all three ranks may appear
	case engine.Queen:
		if seen[engine.Jack] {
			return false
		}
	case engine.King:
		if seen[engine.Jack] || seen[engine.Queen] {
			return false
		}
	default:
		return false
	}
	top := [4]int{}
	for _, c := range castle {
		if c.Rank != lowest {
			continue
		}
		for i, s := range suits {
			if c.Suit == s {
				top[i]++
			}
		}
	}
	return top == st.NextSuits
}

// orderCastle puts a castle in reveal order: the lowest rank on top, and the order *inside* a
// rank shuffled per sample.
//
// The engine shuffles the suits within each rank when it builds the castle
// (engine/game.go buildCastle), so the head of a rank block is genuinely unknown. Sorting by
// suit instead made every "sample" predict the same hidden royal order, which is not a sample
// of anything — the round-trip test cannot see it, because the projection publishes only the
// suit counts.
func orderCastle(cards []engine.Card, suits []engine.Suit, st engine.ClientState, sample int) []engine.Card {
	out := rampOrder(cards, suits)
	// Shuffle each rank block in place, with the sample mixed into the key.
	start := 0
	for start < len(out) {
		end := start
		for end < len(out) && out[end].Rank == out[start].Rank {
			end++
		}
		block := out[start:end]
		if len(block) > 1 {
			state := castleKey(st, sample) + uint64(start+1)
			next := func() uint64 {
				state ^= state >> 12
				state ^= state << 25
				state ^= state >> 27
				return state * 2685821657736338717
			}
			for i := len(block) - 1; i > 0; i-- {
				j := int(next() % uint64(i+1))
				block[i], block[j] = block[j], block[i]
			}
		}
		start = end
	}
	return out
}

// castleKey is the per-(view, sample) seed the castle ordering uses.
func castleKey(st engine.ClientState, sample int) uint64 {
	h := fnv.New64a()
	h.Write([]byte("castle"))
	h.Write([]byte(st.Enemy.ID))
	var b [8]byte
	for _, v := range []int{sample, st.CastleCount, st.TurnNo, len(st.Discard)} {
		u := uint64(v)
		for i := 0; i < 8; i++ {
			b[i] = byte(u >> (8 * i))
		}
		h.Write(b[:])
	}
	out := h.Sum64()
	if out == 0 {
		return 0x9E3779B97F4A7C15
	}
	return out
}

// rampOrder sorts a castle so the next card to reveal comes first: lowest rank at the top,
// and suit order within a rank.
func rampOrder(cards []engine.Card, suits []engine.Suit) []engine.Card {
	out := append([]engine.Card(nil), cards...)
	rankIndex := func(r engine.Rank) int {
		switch r {
		case engine.Jack:
			return 0
		case engine.Queen:
			return 1
		}
		return 2
	}
	suitIndex := func(s engine.Suit) int {
		for i, x := range suits {
			if x == s {
				return i
			}
		}
		return len(suits)
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := rankIndex(out[i].Rank), rankIndex(out[j].Rank)
		if ri != rj {
			return ri < rj
		}
		return suitIndex(out[i].Suit) < suitIndex(out[j].Suit)
	})
	return out
}

func containsAny(cards []engine.Card, set map[engine.CardID]bool) bool {
	for _, c := range cards {
		if set[c.ID] {
			return true
		}
	}
	return false
}

// deterministicIndex picks one of n consistent arrangements from the public view, so the
// choice is stable for a given view and sample.
func deterministicIndex(st engine.ClientState, n int) int {
	if n <= 1 {
		return 0
	}
	h := fnv.New32a()
	h.Write([]byte(st.Enemy.ID))
	var b [8]byte
	for i, v := range []int{st.TurnNo, st.CastleCount, st.TavernCount, len(st.Discard)} {
		u := uint64(v)
		for k := 0; k < 8; k++ {
			b[k] = byte(u >> (8 * k))
		}
		h.Write(b[:])
		_ = i
	}
	return int(h.Sum32() % uint32(n))
}

// shuffleDeterministic permutes the residual pool with a key derived from the public view
// and the sample index, so a sample is a pure function of what the seat knows.
func shuffleDeterministic(cards []engine.Card, st engine.ClientState, sample int) {
	h := fnv.New64a()
	writeInt := func(v int) {
		var b [8]byte
		u := uint64(v)
		for i := 0; i < 8; i++ {
			b[i] = byte(u >> (8 * i))
		}
		h.Write(b[:])
	}
	writeInt(sample)
	writeInt(st.NumPlayers)
	writeInt(st.ViewerSeat)
	writeInt(st.TurnNo)
	writeInt(st.TavernCount)
	writeInt(st.Damage)
	writeInt(st.DiscardCount)
	writeInt(st.CastleCount)
	h.Write([]byte(st.Enemy.ID))
	// The hand is public to its owner, so it belongs in the key; sorting keeps the key
	// independent of the order the client happened to render the cards in.
	hand := make([]string, 0, len(st.Hand))
	for _, c := range st.Hand {
		hand = append(hand, string(c.ID))
	}
	sort.Strings(hand)
	for _, id := range hand {
		h.Write([]byte(id))
	}
	for _, c := range st.Discard {
		h.Write([]byte(c.ID))
	}

	state64 := h.Sum64()
	if state64 == 0 {
		state64 = 0x9E3779B97F4A7C15
	}
	// xorshift64*: cheap, deterministic, and plenty for shuffling about fifty cards.
	next := func() uint64 {
		state64 ^= state64 >> 12
		state64 ^= state64 << 25
		state64 ^= state64 >> 27
		return state64 * 2685821657736338717
	}
	for i := len(cards) - 1; i > 0; i-- {
		j := int(next() % uint64(i+1))
		cards[i], cards[j] = cards[j], cards[i]
	}
}

func cardFromView(cv engine.CardView) engine.Card {
	return engine.Card{ID: cv.ID, Rank: engine.Rank(cv.Rank), Suit: suitFromName(cv.Suit)}
}

func cardsFromViews(views []engine.CardView) []engine.Card {
	if len(views) == 0 {
		// nil, not an empty slice: Observe builds its copies with append(nil, ...), and the
		// two observation constructors have to agree field for field or a test that compares
		// them fails on the very first position of every game.
		return nil
	}
	out := make([]engine.Card, 0, len(views))
	for _, cv := range views {
		out = append(out, cardFromView(cv))
	}
	return out
}

func suitFromName(name string) engine.Suit {
	switch name {
	case "clubs":
		return engine.Clubs
	case "diamonds":
		return engine.Diamonds
	case "hearts":
		return engine.Hearts
	case "spades":
		return engine.Spades
	}
	return engine.NoSuit
}

// phaseOfName is the inverse of Phase.String.
func phaseOfName(name string) engine.Phase {
	for _, p := range []engine.Phase{
		engine.Step1Await, engine.Step4Pre, engine.Step4Discard, engine.Won, engine.Lost,
	} {
		if p.String() == name {
			return p
		}
	}
	return engine.Step1Await
}

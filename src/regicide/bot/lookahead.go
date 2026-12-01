package bot

import (
	"regicide/engine"
)

// Lookahead is BENCH ONLY since 1.0.0: no server path may construct it, and a test pins
// that. It was the hint's engine and the -oracle probe's vehicle, and both of those are
// what it is retained for — it answers a question the weighted evaluator cannot, and the
// answer it gave (a solo gain, a co-op regression) is a recorded result, not a shipped
// behaviour (docs/PLAN-BOTS-1.0.md).
//
// It answers one question the weighted evaluator cannot: given several plays that all look
// reasonable now, which one leaves the table in a better place when the fight is over?
//
// It is deliberately narrow. For each candidate play it samples a few worlds from the seat's
// own projection (Determinise), plays the candidate in each, finishes the current fight with
// the cheap policy, and scores what the fight cost. Averaging over worlds is what turns an
// unseen tavern into a decision: the same play is good in some worlds and bad in others, and
// the mean is the honest answer.
//
// Scoped to one fight on purpose. A rollout to the end of the game would be more accurate and
// far more expensive; a fight is the horizon over which the card budget is actually decided,
// and it keeps a decision inside a budget a live table can afford.
type LookaheadConfig struct {
	// Samples is how many worlds to average over. One means "the world I can see", which is
	// a useful ablation and is what the tests pin.
	Samples int
	// MaxSteps caps a rollout, so a pathological position cannot spin.
	MaxSteps int
	// Base is the policy that finishes the fight inside each rollout. Nil means the shipped
	// policy, which is what keeps this a search over the existing judgement rather than a
	// second opinion that can drift.
	Base Policy
	// UnpayableSeat prices the bill the table faces *after* the fight ends. A fight-scoped
	// score stops at the kill and rewards it, without ever asking whether the seat that
	// finished the royal can pay for the next one — which is how a search that looks better
	// solo makes a table worse. Zero keeps the old fight-only score, so this is measurable
	// both ways.
	UnpayableSeat float64
}

// Lookahead builds the search policy. It falls back to the base policy wherever a search
// would be pointless or unaffordable: a payment, a Jester choice, or a position with a
// single legal play.
func Lookahead(cfg LookaheadConfig) Policy {
	if cfg.Samples < 1 {
		cfg.Samples = 1
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 40
	}
	base := cfg.Base
	if base == nil {
		base = DefaultPolicy()
	}
	shipped := DefaultPolicy()

	return func(obs Observation) engine.Action {
		// The search only applies at step 1, where the choice is a play rather than a
		// forced payment or a seat to hand the turn to. Everywhere else the tuned policy is
		// both cheaper and better informed about the thing being asked.
		if obs.Phase != engine.Step1Await || len(obs.Choices) > 0 {
			return shipped(obs)
		}
		candidates := plays(obs)
		if len(candidates) < 2 {
			return shipped(obs)
		}

		best := candidate{}
		// The view is what the search is built from, so rebuild it from the observation the
		// policy was given rather than from anything wider.
		view, ok := viewFromObservation(obs)
		if !ok {
			return shipped(obs)
		}

		for _, play := range candidates {
			act := engine.Action(play)
			total := 0.0
			samples := 0
			for s := 0; s < cfg.Samples; s++ {
				var world engine.Game
				var ok bool
				if oracleEnabled() {
					// Bench-only ceiling probe: sample the real game rather than a
					// determinisation, so the same search can be measured with perfect
					// information (bot.OracleWorld).
					world, ok = OracleWorld()
				} else {
					world, ok = Determinise(view, s)
				}
				if !ok {
					continue
				}
				// No ActiveSeat guard here. It used to sit at this point, but
				// viewFromObservation builds the sample as THIS seat's turn by construction,
				// so the guard could never fire on the determinised path — dead code that
				// read as a safety property. The invariant it was reaching for is real and
				// belongs at the caller: a policy is asked for the acting seat, and the
				// oracle probe hands over the actor's game. See TestLookaheadEvaluatesThe
				// ActingSeat.
				score, ok := rolloutFight(world, act, base, cfg.MaxSteps, cfg.UnpayableSeat)
				if !ok {
					continue
				}
				total += score
				samples++
			}
			if samples == 0 {
				continue
			}
			mean := total / float64(samples)
			// Ties go to the earlier candidate, and the candidate order comes from the
			// enumerator, so a decision is reproducible.
			if best.set == false || mean > best.score {
				best = candidate{act: act, score: mean, set: true}
			}
		}
		if !best.set {
			return shipped(obs)
		}
		return best.act
	}
}

type candidate struct {
	act   engine.Action
	score float64
	set   bool
}

// rolloutFight plays act, then finishes the current fight with base, and scores the result.
//
// The score is the table's card economy, which is what the bench says kills runs: a royal
// that falls with cards still in hand is worth more than one that falls after emptying them,
// because the tavern never reshuffles.
func rolloutFight(world engine.Game, act engine.Action, base Policy, maxSteps int, cfgUnpayableSeat float64) (float64, bool) {
	startEnemy := world.Enemy.ID
	startRoyals := len(world.Castle)
	rng := engine.NewRandAt(world.Seed, world.RGNDraws)
	next, _, err := engine.Transition(world, act, rng)
	if err != nil {
		return 0, false
	}
	g := next

	for step := 0; step < maxSteps; step++ {
		if g.Phase == engine.Won || g.Phase == engine.Lost {
			break
		}
		// The fight is over as soon as a different royal is face up, or the castle shrinks.
		if len(g.Castle) != startRoyals {
			break
		}
		actor := g.ActiveSeat
		if g.SeatChoice != nil {
			actor = g.SeatChoice.By
		}
		obs, ok := Observe(g, actor)
		if !ok {
			break
		}
		want := base(obs)
		after, _, err := engine.Transition(g, want, engine.NewRandAt(g.Seed, g.RGNDraws))
		if err != nil {
			legal := engine.LegalActions(&g)
			if len(legal) == 0 {
				break
			}
			after, _, err = engine.Transition(g, legal[0], engine.NewRandAt(g.Seed, g.RGNDraws))
			if err != nil {
				break
			}
		}
		g = after
	}

	score := 0.0
	switch g.Phase {
	case engine.Won:
		score += 1000
	case engine.Lost:
		score -= 1000
	}
	// Royals cleared is the primary measure and worth far more than anything else.
	score += float64(startRoyals-len(g.Castle)) * 200
	// Still on the same royal: damage already dealt is progress that carries over.
	if g.Enemy.ID == startEnemy && len(g.Castle) == startRoyals {
		score += float64(g.Damage)
		// A big attack still incoming is a bill the table has to find cards for.
		score -= float64(g.EnemyAttack()) * 0.5
	}
	// Cards in hand and cards left in the tavern are the resource that runs out.
	for _, p := range g.Players {
		for _, c := range p.Hand {
			score += float64(c.DiscardValue()) * 0.6
		}
	}
	score += float64(len(g.Tavern)) * 0.2

	// The table-level term. A kill reveals the next royal, and that royal's attack is a bill
	// somebody has to find cards for out of what is left in their hand. Charging the score for
	// every seat that cannot cover it is the only part of this rollout that can see the thing
	// that actually loses co-op games: not damage, but a table out of cards.
	if cfgUnpayableSeat > 0 && len(g.Castle) != startRoyals {
		score -= unpayablePenalty(g, cfgUnpayableSeat)
	}
	return score, true
}

// unpayablePenalty is the table-level term: every seat that cannot cover the royal now face
// up costs the score, in points of shortfall. It is the only part of a fight-scoped rollout
// that can see what actually loses co-op games — a table out of cards rather than out of
// health — and it is a separate function so it can be tested without staging a whole fight.
func unpayablePenalty(g engine.Game, scale float64) float64 {
	if scale <= 0 || g.Enemy.ID == "" {
		return 0
	}
	if g.Phase == engine.Won || g.Phase == engine.Lost {
		return 0
	}
	// EffectiveShield, not the raw bank: a spades royal's spades are banked but not yet
	// applied, and charging the table for a bill it does not owe is a different term
	// (review F11, 1.0.0).
	incoming := g.EnemyAttack() - g.EffectiveShield()
	if incoming <= 0 {
		return 0
	}
	penalty := 0.0
	for _, p := range g.Players {
		hand := 0
		for _, c := range p.Hand {
			hand += c.DiscardValue()
		}
		if short := incoming - hand; short > 0 {
			penalty += float64(short) * scale
		}
	}
	return penalty
}

// viewFromObservation rebuilds the seat's projection from the observation alone.
//
// What it can carry, it carries: the whole discard and attack piles (both face up), the
// castle's suit histogram, the seat rail's hand counts and yield flags. What it cannot carry
// is the TAVERN ORDER, which is hidden by the rules — so the determiner samples it, and the
// discard's own order is taken as the shuffled order hearts would produce.
//
// It used to leave the discard empty and rely on the determiner refusing; that is no longer
// what the code does, and the comment that said so outlived the fix (review F12, 1.0.0).
func viewFromObservation(obs Observation) (engine.ClientState, bool) {
	hand := make([]engine.CardView, 0, len(obs.Hand))
	for _, c := range obs.Hand {
		hand = append(hand, engine.CardView{ID: c.ID, Rank: int(c.Rank), Suit: suitName(c.Suit)})
	}
	rules := obs.Rules
	if rules == (engine.RuleOptions{}) {
		// A policy built from a hand-made Observation in a test carries no rules; the
		// default set is the honest assumption there, and every real path fills it in.
		rules = engine.DefaultRules()
	}
	view := engine.ClientState{
		Phase:       obs.Phase.String(),
		TurnNo:      obs.TurnNo,
		NumPlayers:  obs.Seats,
		MaxHand:     obs.MaxHand,
		ViewerSeat:  obs.Seat,
		Hand:        hand,
		EnemyAttack: obs.Attack,
		EnemyHealth: obs.Health + obs.Damage,
		Damage:      obs.Damage,
		// Observation.Shield is the EFFECTIVE shield (a spades royal's banked spades do not
		// count yet); the engine field is the raw bank. Copying the effective value here made
		// the sampled world's effective shield 0, so a shielded fight was re-priced as an
		// unshielded one.
		Shield:            obs.RawShield,
		ImmunityCancelled: obs.ImmunityCancelled,
		TavernCount:       obs.Tavern,
		CastleCount:       obs.Castle,
		CastleSuits:       obs.CastleSuits,
		NextSuits:         obs.NextSuits,
		DiscardCount:      obs.Discard,
		Step4Required:     obs.Required + obs.Paid,
		Step4Paid:         obs.Paid,
		JestersLeft:       obs.JestersLeft,
		Discard:           cardViews(obs.DiscardCards),
		AttackArea:        cardViews(obs.AttackCards),
		// Without this every sampled world is seat 0's turn, and the caller's guard then
		// throws the sample away for every other seat: the search silently became a no-op
		// for two thirds of a three-seat table. That is why the first co-op measurement
		// showed the search making a table worse.
		ActiveSeat: obs.Seat,
		Rules:      rules,
		// The history travels too: without it the determiner cannot see a recruit and can
		// sample a royal back into the castle it has already left (review, 1.0.0).
		Log: obs.Log,
	}
	if obs.Enemy.ID != "" {
		view.Enemy = &engine.CardView{ID: obs.Enemy.ID, Rank: int(obs.Enemy.Rank), Suit: suitName(obs.Enemy.Suit)}
	}
	// A hand count per seat is public, so the rail is rebuilt from it — and so is the
	// yield flag, without which the sampled table offers a Yield that R-044 refuses.
	if obs.Seats > 1 {
		for i := 0; i < obs.Seats; i++ {
			count := 0
			if i < len(obs.HandCounts) {
				count = obs.HandCounts[i]
			}
			yielded := false
			if i < len(obs.Yielded) {
				yielded = obs.Yielded[i]
			}
			view.Players = append(view.Players, engine.SeatView{Seat: i, HandCount: count, Yielded: yielded})
		}
	}
	return view, true
}

func cardViews(cards []engine.Card) []engine.CardView {
	out := make([]engine.CardView, 0, len(cards))
	for _, c := range cards {
		out = append(out, engine.CardView{ID: c.ID, Rank: int(c.Rank), Suit: suitName(c.Suit)})
	}
	return out
}

func suitName(s engine.Suit) string {
	switch s {
	case engine.Clubs:
		return "clubs"
	case engine.Diamonds:
		return "diamonds"
	case engine.Hearts:
		return "hearts"
	case engine.Spades:
		return "spades"
	}
	return ""
}

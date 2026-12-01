package bot

// Personas are named weightings of the same greedy search. They exist so a difference
// in playing style is a measurement on the fixed seed suite, not an anecdote: run
// coopbench -policy cautious -n 500 -seats 3 against the greedy baseline.
//
// The names describe what the weights buy, not a character:
//   - cautious   keeps cards in hand and avoids spending the last one
//   - economist  spends the least total value per turn and hoards the tavern
//   - guardian   overvalues spades, whose shield pays every turn against the royal
//   - unlocker   plays a Jester to cancel immunity instead of ignoring it
//
// The search, the legal-action mask and the observation are identical, so a win-rate
// difference is attributable to the weights.
func Cautious() Policy {
	return GreedyWith(Weights{
		Kill: 22, Shield: 0.8, Heal: 0.7, Draw: 6.0,
		RoyalInPlay: 0.7, Overkill: 0.25, HandDeep: 0.3, Tavern: 0.1,
		Unlock: 12,
	})
}

func Economist() Policy {
	return GreedyWith(Weights{
		Kill: 24, Shield: 0.55, Heal: 0.6, Draw: 6.5,
		RoyalInPlay: 0.7, Overkill: 0.3, HandDeep: 0.35, Tavern: 0.15,
		Unlock: 10,
	})
}

func Guardian() Policy {
	return GreedyWith(Weights{
		Kill: 24, Shield: 1.1, Heal: 0.7, Draw: 5.0,
		RoyalInPlay: 0.55, Overkill: 0.15, HandDeep: 0.15, Tavern: 0.06,
		Unlock: 12,
	})
}

func Unlocker() Policy {
	return GreedyWith(Weights{
		Kill: 28, Shield: 0.6, Heal: 0.5, Draw: 5.0,
		RoyalInPlay: 0.4, Overkill: 0.15, HandDeep: 0.1, Tavern: 0.05,
		Unlock: 30,
	})
}

// Human follows the operator's stated strategy: hearts are the weakest cards, so they
// pay first; then clubs; spades are worth keeping for their shield; diamonds are the
// most important cards in the game and an Ace is the last thing spent. It also avoids
// spending hearts as damage, which is the same judgement from the other side.
func humanWeights() Weights {
	w := DefaultWeights()
	w.Draw = 8
	w.HandDeep = 0.2
	w.HeartPlay = 0.6
	w.HealDiamonds = 2.5
	w.Unlock = 15
	w.PayHeart, w.PayClub, w.PaySpade, w.PayDiamond, w.PayAce = 0.5, 0.9, 1.2, 2.5, 3.0
	w.BlockedPay = true
	return w
}

func Human() Policy { return GreedyWith(humanWeights()) }

// HumanNoCombos is Human plus a preference against multi-card plays. The operator
// rarely plays combos; this measures whether that instinct costs or saves.
func HumanNoCombos() Policy {
	w := DefaultWeights()
	w.Draw = 8
	w.HandDeep = 0.2
	w.HeartPlay = 0.6
	w.HealDiamonds = 2.5
	w.Unlock = 15
	w.ComboPenalty = 4
	w.PayHeart, w.PayClub, w.PaySpade, w.PayDiamond, w.PayAce = 0.5, 0.9, 1.2, 2.5, 3.0
	return GreedyWith(w)
}

// HumanPay is the payment half of Human alone: hearts first, diamonds and Aces last.
func HumanPay() Policy {
	w := DefaultWeights()
	w.PayHeart, w.PayClub, w.PaySpade, w.PayDiamond, w.PayAce = 0.5, 0.9, 1.2, 2.5, 3.0
	return GreedyWith(w)
}

// HumanHeart is the "don't spend hearts as damage" half alone.
func HumanHeart() Policy {
	w := DefaultWeights()
	w.HeartPlay = 0.6
	return GreedyWith(w)
}

// HumanDraw is the "diamonds are the most important cards" half alone.
func HumanDraw() Policy {
	w := DefaultWeights()
	w.Draw = 8
	return GreedyWith(w)
}

// HumanTuned leans harder on the three levers the ablation found: diamonds, payment
// order, and not spending hearts as damage.
func humanTunedWeights() Weights {
	w := humanWeights()
	w.Draw = 11
	w.HandDeep = 0.25
	w.HeartPlay = 1.0
	w.Unlock = 18
	w.PayHeart, w.PayClub, w.PaySpade, w.PayDiamond, w.PayAce = 0.35, 0.9, 1.3, 3.5, 4.5
	return w
}

func HumanTuned() Policy { return GreedyWith(humanTunedWeights()) }

// HumanJoker is HumanTuned that treats a diamond royal as the best Jester target:
// opening diamonds turns the rest of the hand into draws, which is the operator's
// stated use for a Joker.
func HumanJoker() Policy {
	w := humanTunedWeights()
	// Hold the Jester unless the royal is a diamond and the hand can actually draw:
	// a low base keeps it off clubs/spades/hearts, the per-point bonus waits for a
	// diamond hand instead of spending the Jester into an empty draw engine.
	w.Unlock = 10
	w.DiamondUnlock = 4.0
	return GreedyWith(w)
}

// HumanHedge is HumanTuned plus the castle hedge: it avoids ending a turn holding the
// suit that is most likely to be the next royal, and values a hand with power in more
// than one suit.
func HumanHedge() Policy {
	w := humanTunedWeights()
	w.BlockPenalty = 2
	w.Diversity = 1
	return GreedyWith(w)
}

// HumanHedge2 leans harder on the same idea, for the ablation.
func HumanHedge2() Policy {
	w := humanTunedWeights()
	w.BlockPenalty = 4
	w.Diversity = 2
	return GreedyWith(w)
}

// HumanTuned2 leans further into draw and payment protection, to find the edge of the
// human strategy.
func HumanTuned2() Policy {
	w := humanTunedWeights()
	w.Draw = 14
	w.HandDeep = 0.3
	w.HeartPlay = 1.2
	w.Unlock = 20
	w.PayHeart, w.PayClub, w.PaySpade, w.PayDiamond, w.PayAce = 0.25, 0.85, 1.4, 5.0, 6.0
	return GreedyWith(w)
}

// HumanTuned3 is the conservative edge: less draw, milder payment order.
func HumanTuned3() Policy {
	w := humanTunedWeights()
	w.Draw = 9
	w.HeartPlay = 0.8
	w.PayHeart, w.PayClub, w.PaySpade, w.PayDiamond, w.PayAce = 0.45, 0.95, 1.2, 2.5, 3.5
	return GreedyWith(w)
}

// HumanHearts prices recovering diamonds from the discard more aggressively: hearts
// are the tool that puts the draw engine back under the tavern.
func HumanHearts() Policy {
	w := humanTunedWeights()
	w.HealDiamonds = 12
	return GreedyWith(w)
}

// HumanCapacity replaces the per-diamond-card draw proxy with the cards the diamond
// actually draws, capped by every seat's hand limit: a big diamond into full hands is
// worth less than a small one, and the big one can be saved.
func HumanCapacity() Policy {
	w := humanTunedWeights()
	// The sweep peaked here: 7.62 royals on the tuning seeds, 7.53 on fresh ones.
	w.Draw = 0
	w.DrawCards = 2.3
	w.DrawSelf = 3.2
	return GreedyWith(w)
}

func humanCapacityWeights() Weights {
	w := humanTunedWeights()
	w.Draw = 0
	w.DrawCards = 2.3
	w.DrawSelf = 3.2
	return w
}

// HumanPlan is the best line: capacity-aware draws, an exact-kill price (the royal
// goes on top of the tavern) and a safe-turn delay (a fully shielded royal is a free
// setup turn for draws and hearts).
func HumanPlan() Policy {
	w := humanCapacityWeights()
	w.ExactKill = 22
	w.DelayKill = 45
	return GreedyWith(w)
}

func humanPlanWeights() Weights {
	w := humanCapacityWeights()
	w.ExactKill = 22
	w.DelayKill = 45
	return w
}

// HumanBestOf keeps only the commandments that survive the bench: exact kills, safe
// setup, full enumeration, capacity draws, 5-combos, spades first, parity and the
// diamond-royal burst. It drops the diamond guard, the next-royal hedge and the
// heart-face penalty, which lost or were neutral in isolation.
func humanBestOfWeights() Weights {
	w := humanPlanWeights()
	w.BurstRoyal = 0.5
	w.ComboFive = 6
	w.SpadeEarly = 0.4
	w.Parity = 2
	return w
}

func HumanBestOf() Policy { return GreedyWith(humanBestOfWeights()) }

// BaseWeights exposes a named policy's weights so a tuning tool can start from the
// shipped line and change one knob. The named policies stay the source of truth; this
// is the same construction they use, not a copy.
func BaseWeights(name string) (Weights, bool) {
	switch name {
	case "greedy":
		return DefaultWeights(), true
	case "human":
		return humanWeights(), true
	case "human-tuned":
		return humanTunedWeights(), true
	case "human-capacity":
		return humanCapacityWeights(), true
	case "human-plan":
		return humanPlanWeights(), true
	case "human-bestof":
		return humanBestOfWeights(), true
	case "human-engine":
		return humanEngineWeights(), true
	case "human-coop":
		return humanCoopWeights(), true
	}
	return Weights{}, false
}

// humanCoopWeights is the co-op profile found by a coordinate sweep on the payment failure
// mode (docs/PLAN-BOTS-1.0.md §P4b): the table does not lose to damage, it loses to a hand
// that cannot pay, and the only cards that come back are diamond draws and hearts.
//
// The set grew over several sweeps: the draw weights first (HUMANCHECK +2.1 points,
// LOOKPROBE +1.4 at three seats, on prefixes that took no part in the sweep), then shield and
// spade timing, then the diamond terms, and finally KillHandoff. Each addition had to
// replicate on a prefix it was not tuned on; docs/PLAN-BOTS-1.0.md §P4b records the order.
func humanCoopWeights() Weights {
	w := humanEngineWeights()
	// Round 1 of the climb: cards drawn, and each drawn card as payment capacity.
	w.DrawSelf = 5.968  // 3.73 * 1.6
	w.DrawCover = 11.04 // 6 * 1.6
	// Round 2: a shield is worth far more than the old weight said, because it removes from
	// the bill without spending a card, and the bill is what kills a table. An early spade is
	// worth slightly less than one held back, which is the same judgement from the other side.
	w.Shield = 1.342     // 0.49 * 2.74
	w.SpadeEarly = 1.476 // 0.62 * 2.38
	// Round 3: an Animal Companion spent as payment is worth more than its one point, because
	// an Ace is a combo waiting to happen and the policy was undervaluing it at the table.
	w.PayAce = 5.175 // 4.5 * 1.15
	// Round 4, and the biggest single step of the climb. Taking a kill cancels that royal's
	// payment, which tempts every seat to finish it — including the seat with the emptiest
	// hand, which then faces the next royal unable to pay. This charges a kill for leaving the
	// killer thinner than a seat that could have finished instead. Proposed by a reviewer, and
	// it replicated on five prefix/seat combinations where the weights alone had plateaued.
	w.KillHandoff = 20
	// Round 5, from a parallel experiment: a diamond kept in hand is worth something, and so is
	// opening a diamond royal's blocked suit, because diamonds are the draw engine and the draw
	// is what pays the next bill. Both were zero.
	w.DiamondRest = 0.5
	w.DiamondUnlock = 1.4
	return w
}

// HumanEngine is the retired bot. It is the draw-engine line that 0.6–0.9 shipped: a
// diamond that draws into the bill is worth more than its damage, and the suit powers
// resolve at the play's total value. The weights below were tuned on the fixed CAPCHECK
// suite and validated on three unseen 2,000-seed prefixes and at 2/3/4 seats.
//
// Since 1.0.0 it is DISABLED: no server path may construct it. It stays in
// bot.Policies() so any claim about "the old bot" remains reproducible against the same
// seeds, which is why Policies() and not a delete is the correct retirement.
func humanEngineWeights() Weights {
	w := humanBestOfWeights()
	w.Shield = 0.49
	w.SpadeEarly = 0.62
	w.PaySpade = 1.0
	w.PayHeart = 0.53
	w.PayClub = 0.82
	w.PayOverpay = 1.56
	w.Overkill = 0.68
	w.DrawSelf = 3.73
	w.HandDeep = 0.28
	w.DrawCover = 6
	// Hearts are the only card-return engine once the tavern thins; a modest lift in
	// both the moved-card value and the diamond recovery paid on three unseen prefixes
	// and at 2 seats.
	w.Heal = 0.65
	w.HealDiamonds = 3.5
	w.HeartPlay = 0.8
	return w
}

func HumanEngine() Policy { return GreedyWith(humanEngineWeights()) }

// LegacyPolicy is the bot 0.9.x played. Disabled: it exists to be measured against, not to
// be seated. TestTheServerCannotConstructTheRetiredPolicy pins that the server never
// returns it, by reading the server package's own sources.
func LegacyPolicy() Policy { return HumanEngine() }

// DefaultPolicy is what every bot seat plays. 1.0.0 ships one bot and no ladder, so this is
// the only policy the server can construct: the co-op profile the King rung carried, which
// measures 41.5 % at three seats against the retired policy's 26.8 % on the same prefixes.
func DefaultPolicy() Policy { return GreedyWith(humanCoopWeights()) }

// Policies is the comparison set the bench knows by name. Greedy is the baseline;
// Random is the floor.
func Policies() map[string]Policy {
	return map[string]Policy{
		// The search and its one-world ablation. Bench only since 1.0.0: they are here so a
		// measurement tool can compare them with the shipped policy and the retired one.
		"lookahead":      Lookahead(LookaheadConfig{Samples: 3, MaxSteps: 24}),
		"lookahead1":     Lookahead(LookaheadConfig{Samples: 1, MaxSteps: 24}),
		"greedy":         Greedy,
		"cautious":       Cautious(),
		"economist":      Economist(),
		"guardian":       Guardian(),
		"unlocker":       Unlocker(),
		"human":          Human(),
		"human-nocombos": HumanNoCombos(),
		"human-pay":      HumanPay(),
		"human-heart":    HumanHeart(),
		"human-draw":     HumanDraw(),
		"human-tuned":    HumanTuned(),
		"human-joker":    HumanJoker(),
		"human-hedge":    HumanHedge(),
		"human-hedge2":   HumanHedge2(),
		"human-hearts":   HumanHearts(),
		"human-capacity": HumanCapacity(),
		"human-plan":     HumanPlan(),
		"human-bestof":   HumanBestOf(),
		"human-engine":   HumanEngine(),
		// The shipped policy, by its weight-set name. The legality matrix runs over this map,
		// so without this entry the matrix would cover every policy except the one that ships.
		"human-coop":   GreedyWith(humanCoopWeights()),
		"human-tuned2": HumanTuned2(),
		"human-tuned3": HumanTuned3(),
	}
}

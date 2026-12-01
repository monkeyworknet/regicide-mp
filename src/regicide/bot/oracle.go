package bot

import (
	"regicide/engine"
)

// OracleWorld, when set, makes the search sample the *true* game instead of a
// determinisation of the seat's projection. It exists for one measurement: how much does
// hidden information actually cost?
//
// It is a bench-only hook and must never be set by the server. A policy that used it in
// play would be reading the tavern order and the other hands, which is the one thing this
// package promises not to do — and every number it produced would be a lie about the bot.
//
// The measurement it enables: run the same search with and without it on the same seeds. If
// the oracle is barely better, hidden information is not what is limiting the bot, and the
// work belongs in the search or the evaluation. If it is much better, the determiniser is.
var OracleWorld func() (engine.Game, bool)

// oracleEnabled reports whether the bench has switched the oracle on.
func oracleEnabled() bool { return OracleWorld != nil }

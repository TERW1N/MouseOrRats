// Package v11 freezes the bot from b0d66d8 for paired simulator control runs.
// The wire types are shared with the engine. The V1.1 risk policy is not.
package v11

import "datsescape/internal/game"

func Hazard(w *game.World, p game.Point, cap int) bool {
	tr, known := w.TrapsKnown[p]
	return cap == 0 && w.BallDangerHard[p] > 0 || known && w.TurnNo >= tr.ActiveAgainTurn
}

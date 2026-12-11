package sim

import (
	"context"
	"testing"

	"datsescape/internal/game"
)

// The engine knows the entire room, including the door. The bot sees ordinary
// floor in its arena and learns room membership only from observed starts.
func liveRoom(t *testing.T, x, y, turn int, positions []point) (*Engine, *bot) {
	t.Helper()
	a := newArena(823)
	for dx := 0; dx < 3; dx++ {
		for dy := -1; dy <= 1; dy++ {
			q := point{x + dx, y + dy}
			a.carve(q)
			a.group[a.index(q)] = 1
		}
	}
	door := point{x + 3, y}
	a.carve(door)
	a.group[a.index(door)] = 1
	for dx := 4; dx <= 28; dx++ {
		a.carve(point{x + dx, y})
		if dx >= 8 {
			a.carve(point{x + dx, y - 1})
		}
	}
	e := newEngine(a, 42, 900, []string{"our-0"}, 1, DefaultRules())
	e.turn = turn
	for i, q := range positions {
		mouse(e, i, q, game.Up)
	}
	e.teams[0].start = turn
	b := &bot{cfg: boardConfig(game.DefaultConfig(), a.size)}
	if turn > 1 {
		prev := game.Snapshot{RoundID: e.roundID, Size: &[2]int{a.size, a.size}, TurnNo: turn - 1}
		b.tracker.Update(prev, virtualTime(turn-1), virtualTime(901), b.cfg)
	}
	return e, b
}

func runRoomExit(t *testing.T, e *Engine, b *bot, through int) {
	t.Helper()
	for e.turn <= through {
		d, notes, _ := b.decide(context.Background(), e, 0, e.Snapshot(0))
		if len(notes) != 0 {
			t.Fatal(e.turn, notes)
		}
		e.Step([]game.Command{d.Command})
		left := 0
		for _, u := range e.units {
			if !u.live || u.HP != 100 {
				t.Fatal("damage in spawn", e.turn, u)
			}
			if e.board.spawn(u.Position) == 0 {
				left++
			}
		}
		if e.teams[0].Invalid != 0 {
			t.Fatal("invalid command", e.turn)
		}
		for _, move := range e.teams[0].moves {
			if move.Reason == "spawn" {
				t.Fatal("attempted to reenter the room", e.turn, move)
			}
		}
		if left == 5 {
			t.Logf("5/5 outside after %d moves, all at 100 HP", e.turn-e.teams[0].start)
			return
		}
	}
	t.Fatalf("room still occupied after turn %d: %v", through, e.units)
}

func Test18524T722SpawnFloorSpawn(t *testing.T) {
	e, b := liveRoom(t, 70, 203, 722, []point{{70, 204}, {70, 202}, {72, 204}, {71, 203}, {73, 203}})
	s := e.Snapshot(0)
	b.tracker.Update(s, virtualTime(e.turn), virtualTime(901), b.cfg)
	if b.tracker.World.Grid[point{72, 203}].Kind != game.Floor || b.tracker.World.Grid[point{73, 203}].Kind != game.Spawn {
		t.Fatal("missing floor gap before the occupied door")
	}
	runRoomExit(t, e, b, 724)
}

func Test18525RearFloorExit(t *testing.T) {
	e, b := liveRoom(t, 34, 545, 1, []point{{36, 544}, {36, 546}, {35, 546}, {35, 545}, {36, 545}})
	b.tracker.Update(e.Snapshot(0), virtualTime(1), virtualTime(901), b.cfg)
	// Replay a first command into the three unmarked rear cells, as can
	// happen after a deadline fallback. Count that turn in the four-turn limit.
	cmd := game.Command{RoundID: e.roundID, TurnNo: 1, Mice: []game.MouseAction{
		move(&e.units[0], point{35, 544}, point{34, 544}),
		move(&e.units[2], point{34, 546}), move(&e.units[3], point{34, 545}),
	}}
	b.tracker.Remember(cmd)
	e.Step([]game.Command{cmd})
	b.tracker.Update(e.Snapshot(0), virtualTime(2), virtualTime(901), b.cfg)
	for _, i := range []int{0, 2, 3} {
		u := e.units[i]
		if u.Position[0] != 34 || b.tracker.World.Grid[u.Position].Kind != game.Floor || b.tracker.World.MouseSpawn[u.ID] != game.SpawnInside {
			t.Fatal("rear floor setup", u)
		}
	}
	runRoomExit(t, e, b, 4)
}

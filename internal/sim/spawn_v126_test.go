package sim

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

func Test18530T127Room215(t *testing.T) {
	f, err := os.Open("../../logs/18530-9d16a8_20261211T233003.027055000Z.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	a := newArena(823)
	var birth game.Snapshot
	err = record.Read(f, func(entry record.Entry) error {
		if entry.TurnNo > 141 {
			return io.EOF
		}
		if entry.Kind != "arena" || entry.TurnNo < 127 || !entry.OK() {
			return nil
		}
		var s game.Snapshot
		if err := json.Unmarshal(entry.RawResp, &s); err != nil {
			return err
		}
		if entry.TurnNo == 127 {
			birth = s
		}
		// Later observations supply the simulator's floor only. The bot
		// gets the actual birth frame, then only its own simulated vision.
		for _, q := range s.Cells {
			a.carve(q)
			if q[0] >= 18 && q[0] <= 20 && q[1] >= 317 && q[1] <= 319 ||
				q[1] == 318 && q[0] >= 21 && q[0] <= 26 {
				a.group[a.index(q)] = 215
			}
		}
		return nil
	})
	if !errors.Is(err, io.EOF) || len(birth.Mice) != 5 {
		t.Fatal("missing T127", err)
	}
	starts := map[point]bool{{18, 317}: true, {19, 318}: true, {23, 318}: true, {25, 318}: true, {26, 318}: true}
	e := newEngine(a, 42, 900, []string{"our-0"}, 1, DefaultRules())
	e.roundID, e.turn = birth.RoundID, 127
	for i, m := range birth.Mice {
		if !starts[m.Position] {
			t.Fatal("unexpected birth cell", m)
		}
		delete(starts, m.Position)
		u := mouse(e, i, m.Position, m.Facing)
		delete(e.ids, u.ID)
		u.Mouse, e.ids[m.ID] = m, i
	}
	e.teams[0].start = e.turn
	b := &bot{cfg: boardConfig(game.DefaultConfig(), a.size)}
	b.tracker.Update(game.Snapshot{RoundID: e.roundID, TurnNo: 126, Size: birth.Size}, virtualTime(126), virtualTime(901), b.cfg)
	s := birth
	exits := make(map[string]point)
	for e.turn <= 141 {
		d, notes, _ := b.decide(context.Background(), e, 0, s)
		if len(notes) != 0 {
			t.Fatal(e.turn, notes)
		}
		if e.turn == 127 {
			w := &b.tracker.World
			g := w.MouseSpawnGroup[s.Mice[0].ID]
			for _, m := range s.Mice {
				if g == 0 || w.Grid[m.Position].SpawnGroup != g || w.MouseSpawnGroup[m.ID] != g || w.MouseSpawn[m.ID] != game.SpawnInside {
					t.Fatal("split room at birth", w.MouseSpawnGroup)
				}
			}
		}
		e.Step([]game.Command{d.Command})
		for _, u := range e.units {
			if !u.live || u.HP != 100 || e.teams[0].Invalid != 0 {
				t.Fatal("failed room exit", e.turn, u)
			}
			if _, seen := exits[u.ID]; !seen && u.Position[0] >= 27 && a.spawn(u.Position) == 0 {
				exits[u.ID] = u.Position
			}
		}
		for _, move := range e.teams[0].moves {
			if move.Reason == "spawn" {
				t.Fatal("reentered room", e.turn, move)
			}
		}
		if len(exits) == 5 {
			t.Logf("T127 → T%d: 5/5 reached x >= 27 with 100 HP: %v", e.turn, exits)
			return
		}
		s = e.Snapshot(0)
	}
	t.Fatal("failed to leave room 215", e.units)
}

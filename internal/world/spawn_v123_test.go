package world

import (
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

func TestSpawnStateMarksOnlyConfirmedCells(t *testing.T) {
	var tr Tracker
	start, warp, hit, blocked := point{3, 80}, point{7, 80}, point{7, 81}, point{8, 81}
	s := game.Snapshot{RoundID: "r", Size: &[2]int{161, 161}, TurnNo: 1, Mice: []game.Mouse{mouse("a", start, 0)}}
	frame(&tr, s)
	w := &tr.World
	group := w.MouseSpawnGroup["a"]
	if w.MouseSpawn["a"] != game.SpawnInside || group == 0 || w.MouseSpawnStart["a"] != start || w.Grid[start].Kind != game.Spawn {
		t.Fatal("start", w.MouseSpawn)
	}
	s.TurnNo = 4
	s.Mice[0].Position = warp
	s.Moves = []game.MoveResult{{MouseID: "a", Reason: "teleport", Position: &warp}}
	frame(&tr, s)
	s.TurnNo++
	s.Mice[0].Position = hit
	s.Mice[0].HP = 25
	s.Moves = []game.MoveResult{{MouseID: "a", Reason: "trap", Position: &hit}}
	frame(&tr, s)
	stamp := func(turn int) string { return at.Add(time.Duration(turn) * time.Second).Format(time.RFC3339Nano) }
	tr.ApplyLogs([]api.LogMessage{{Time: stamp(5), Message: "mouse a hit by rolling ball, damage 75 (HP 25/100)"}})
	if w.MouseSpawn["a"] != game.SpawnInside || w.Grid[warp].Kind != game.Floor || w.Grid[hit].Kind != game.Floor {
		t.Fatal("gap, warp or ball marked floor", tr.Spawns)
	}
	s.TurnNo++
	s.Moves = nil
	frame(&tr, s)
	damage := api.LogMessage{Time: stamp(6), Message: "mouse a took spawn damage 10 (HP 15/100)"}
	tr.ApplyLogs([]api.LogMessage{damage})
	if w.Grid[hit].Kind != game.Spawn || w.Grid[hit].SpawnGroup != group || w.MouseSpawnStart["a"] != start {
		t.Fatal("spawn damage", w.Grid[hit])
	}
	tr.Remember(game.Command{RoundID: "r", TurnNo: 6, Mice: []game.MouseAction{{ID: "a", Path: []point{blocked}}}})
	s.TurnNo++
	s.Moves = []game.MoveResult{{MouseID: "a", Steps: 0, Requested: 1, Position: &hit}}
	frame(&tr, s)
	tr.ApplyLogs([]api.LogMessage{{Time: stamp(7), Message: "mouse a move truncated at [7 81]: cannot enter respawn room 1 from the maze (0/1 steps)"}, damage})
	if w.Grid[blocked].Kind != game.Spawn || w.MouseSpawn["a"] != game.SpawnOutside || w.MouseSpawnGroup["a"] != group {
		t.Fatal("blocked door", w.Grid[blocked], w.MouseSpawn)
	}
	s.TurnNo++
	frame(&tr, s)
	tr.ApplyLogs([]api.LogMessage{{Time: stamp(8), Message: "mouse a took spawn damage 10 (HP 5/100)"}})
	if w.MouseSpawn["a"] != game.SpawnOutside {
		t.Fatal("late log reopened door")
	}
}

func TestSpawnEvidenceOnRestartAndRoundChange(t *testing.T) {
	var tr Tracker
	s := game.Snapshot{RoundID: "r", Size: &[2]int{161, 161}, TurnNo: 42, Mice: []game.Mouse{mouse("rim", point{4, 80}, 0),
		mouse("center", point{80, 80}, 0), mouse("laden", point{5, 80}, 2), mouse("wounded", point{6, 80}, 0), mouse("geared", point{7, 80}, 0)}}
	s.Mice[3].HP = 75
	s.Mice[4].Equipment.Cap = 1
	frame(&tr, s)
	for i, m := range s.Mice {
		want := game.SpawnOutside
		if i == 0 {
			want = game.SpawnUnknown
		}
		if tr.World.MouseSpawn[m.ID] != want || tr.World.Grid[m.Position].Kind != game.Floor {
			t.Fatal(m.ID, tr.World.MouseSpawn)
		}
	}
	s.TurnNo++
	s.Mice = append(s.Mice, mouse("fresh", point{8, 80}, 0))
	frame(&tr, s)
	tr.ApplyLogs([]api.LogMessage{{Time: at.Add(43 * time.Second).Format(time.RFC3339Nano), Message: "mouse rim took spawn damage 10 (HP 90/100)"}})
	if tr.World.MouseSpawn["rim"] != game.SpawnInside || tr.World.MouseSpawn["fresh"] != game.SpawnInside ||
		tr.World.MouseSpawnGroup["rim"] != tr.World.MouseSpawnGroup["fresh"] {
		t.Fatal("damage or new ID missed the room", tr.World.MouseSpawn)
	}
	s.TurnNo++
	s.Mice[0].ImmunityTurns = 5
	s.Mice[5].Position = point{21, 80}
	frame(&tr, s)
	if tr.World.MouseSpawn["rim"] != game.SpawnOutside || tr.World.MouseSpawn["fresh"] != game.SpawnOutside {
		t.Fatal("outside evidence", tr.World.MouseSpawn)
	}
	s.RoundID = "next"
	s.TurnNo = 1
	s.Mice = []game.Mouse{mouse("rim", point{153, 80}, 0)}
	frame(&tr, s)
	if len(tr.World.MouseSpawn) != 1 || len(tr.World.MouseSpawnGroup) != 1 || tr.World.MouseSpawnStart["rim"] != s.Mice[0].Position || tr.World.MouseSpawn["rim"] != game.SpawnInside {
		t.Fatal("round reset", tr.World.MouseSpawn)
	}
}

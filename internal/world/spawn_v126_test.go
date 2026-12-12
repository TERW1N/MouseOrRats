package world

import (
	"slices"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

func TestWideCohortAtTurnOneAndLoggedBirth(t *testing.T) {
	mice := []game.Mouse{mouse("front", point{26, 318}, 0), mouse("rear", point{18, 317}, 0)}
	for _, logged := range []bool{false, true} {
		var tr Tracker
		s := game.Snapshot{RoundID: "215", TurnNo: 1, Mice: mice, Size: &[2]int{823, 823}}
		if logged {
			// On a legacy arena only the dated birth confirms these starts.
			s.TurnNo, s.Size = 127, nil
			frame(&tr, game.Snapshot{RoundID: s.RoundID, TurnNo: 126})
			tr.observeSpawn(mice[0].Position)
			tr.observeSpawn(mice[1].Position)
		}
		frame(&tr, s)
		if logged {
			s.TurnNo++
			s.Mice = slices.Clone(mice)
			s.Mice[0].ImmunityTurns, s.Mice[0].Position = 4, point{28, 318}
			frame(&tr, s)
			tr.ApplyLogs([]api.LogMessage{spawnLine(at.Add(126500*time.Millisecond), "respawned 2 in respawn room 215")})
		}
		w := &tr.World
		if len(tr.sites) != 1 || w.MouseSpawnGroup["front"] != 1 || w.MouseSpawnGroup["rear"] != 1 ||
			w.MouseSpawnStart["front"] != mice[0].Position || w.MouseSpawnStart["rear"] != mice[1].Position ||
			w.MouseSpawn["rear"] != game.SpawnInside || logged && w.MouseSpawn["front"] != game.SpawnOutside {
			t.Fatalf("logged %t: sites %v, lives %v, groups %v", logged, tr.sites, w.MouseSpawn, w.MouseSpawnGroup)
		}
	}
}

func Test18530CohortMergesAllRoomEvidence(t *testing.T) {
	var tr Tracker
	frame(&tr, game.Snapshot{RoundID: "18530", TurnNo: 126, Size: &[2]int{823, 823}})
	w := &tr.World
	left, right := point{18, 317}, point{26, 318}
	tr.observeSpawn(right)
	tr.observeSpawn(left)
	tr.observeSpawn(point{100, 170}) // Unrelated site survives the merge.
	target, retired := w.Grid[right].SpawnGroup, w.Grid[left].SpawnGroup
	if target <= 0 || retired <= target {
		t.Fatalf("fixture did not split the room: %d %d", target, retired)
	}
	remote := point{13, 317}
	tr.markSpawn(remote, retired)
	gridOnly := point{13, 316}
	w.SetCell(gridOnly, game.Cell{Kind: game.Spawn, SpawnGroup: retired, LastSeenTurn: 52})
	for _, id := range []string{"already-out", "rear"} {
		w.MouseSpawnStart[id], w.MouseSpawnGroup[id], w.MouseSpawn[id] = remote, retired, game.SpawnOutside
	}
	cohort := []game.Mouse{mouse("rear", left, 0), mouse("119bfd", point{19, 318}, 0),
		mouse("42290e", point{23, 318}, 0), mouse("1a2e00", point{25, 318}, 0), mouse("4802d5", right, 0)}
	w.DirtyCells = nil
	tr.confirmCohort(cohort)
	if len(tr.sites) != 2 || tr.sites[0].group != target || len(tr.sites[0].cells) != 7 {
		t.Fatal("merged sites", tr.sites)
	}
	for _, m := range cohort {
		if w.Grid[m.Position].SpawnGroup != target || w.MouseSpawnGroup[m.ID] != target || !slices.Contains(tr.sites[0].cells, m.Position) {
			t.Fatal("unmerged birth", m, tr.sites)
		}
	}
	for _, q := range []point{left, remote, gridOnly} {
		if w.Grid[q].SpawnGroup != target || !slices.Contains(w.DirtyCells, q) || !slices.Contains(tr.sites[0].cells, q) {
			t.Fatal("lost a historical cell or its journal entry", q)
		}
	}
	for _, id := range []string{"already-out", "rear"} {
		if w.MouseSpawnGroup[id] != target || w.MouseSpawnStart[id] != remote || w.MouseSpawn[id] != game.SpawnOutside {
			t.Fatal("rewrote birth or exit", id)
		}
	}
	if w.Grid[gridOnly].LastSeenTurn != 52 {
		t.Fatal("merge fabricated an observation")
	}
	last := tr.nextSpawnGroup
	tr.observeSpawn(point{700, 220})
	if w.Grid[point{700, 220}].SpawnGroup != last+1 || tr.nextSpawnGroup != last+1 {
		t.Fatal("reused group number after merge")
	}
}

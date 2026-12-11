package sim

import (
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

func Test18528Room136ReusedSquadExits(t *testing.T) {
	// Observed floor at [193,735] and the five actual T345 spawns. The
	// simulator exposes this patch through each mouse's normal field of view.
	rows := []string{
		"######...............", ".#####...............", "..#######....#..#####",
		"....######..##..#####", ".....#......##..#####", ".......#....##...####",
		".........########.###", "##........########.##", "###.........#########",
		"####.........######.#", "#####..........######", "#####.##........#####",
		"####...##.........###", "####...###..........#", "####...#####.........",
	}
	a := newArena(823)
	for y, row := range rows {
		for x, ch := range row {
			if ch == '.' {
				a.carve(point{193 + x, 735 + y})
			}
		}
	}
	for x := 197; x <= 199; x++ {
		for y := 747; y <= 749; y++ {
			a.group[a.index(point{x, y})] = 136
		}
	}
	for _, y := range []int{745, 746} {
		a.group[a.index(point{198, y})] = 136
	}
	ids := []string{"060a7833-bffb-4cc9-96a0-f0fe42c35faf", "f94d84ab-7b26-4294-8244-79620b007a87",
		"b479b72b-8de7-4b82-93ae-d15568b0355f", "58a1ec31-2be1-46f8-8a2a-429f440a1ea9", "38d2bec2-c74d-4fb8-bbfd-0dff84f30235"}
	starts := []point{{197, 747}, {199, 748}, {198, 745}, {198, 747}, {199, 747}}
	first := []point{{783, 266}, {782, 265}, {783, 265}, {782, 267}, {782, 266}}
	e := newEngine(a, 42, 900, []string{"our-0"}, 1, DefaultRules())
	b := &bot{cfg: boardConfig(game.DefaultConfig(), a.size)}
	s := game.Snapshot{RoundID: e.roundID, Size: &[2]int{823, 823}}
	update := func(turn int) {
		s.TurnNo = turn
		b.tracker.Update(s, virtualTime(turn), virtualTime(901), b.cfg)
	}
	for i, id := range ids {
		u := mouse(e, i, starts[i], game.Up)
		delete(e.ids, u.ID)
		u.ID, e.ids[id] = id, i
		m := u.Mouse
		m.Position = first[i]
		s.Mice = append(s.Mice, m)
	}
	update(1)
	w := &b.tracker.World
	oldGroup := w.MouseSpawnGroup[ids[0]]
	for i := range s.Mice {
		s.Mice[i].ImmunityTurns = 1
	}
	update(338)
	update(339)
	for _, id := range ids {
		if w.MouseSpawn[id] != game.SpawnOutside {
			t.Fatal("first trip never left", id)
		}
	}
	s.Mice = nil
	for turn := 340; turn < 345; turn++ {
		update(turn)
	}
	e.turn, e.teams[0].start = 345, 345
	s = e.Snapshot(0)
	update(345)
	old := api.LogMessage{Time: virtualTime(339).Format(time.RFC3339Nano),
		Message: "mouse " + ids[3] + " move truncated at [792 302]: cannot enter respawn room 382 from the maze (2/5 steps)"}
	b.tracker.ApplyLogs([]api.LogMessage{old})
	for i, id := range ids {
		if w.MouseSpawn[id] != game.SpawnInside || w.MouseSpawnStart[id] != starts[i] ||
			w.MouseSpawnGroup[id] == oldGroup || w.MouseSpawnGroup[id] == 0 || w.MouseSpawnGroup[id] != w.MouseSpawnGroup[ids[0]] {
			t.Fatal("new trip", id, w.MouseSpawn, w.MouseSpawnStart, w.MouseSpawnGroup)
		}
	}
	runRoomExit(t, e, b, 348)
}

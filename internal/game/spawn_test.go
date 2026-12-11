package game

import "testing"

func TestRoomGapBetweenDistantMarkers(t *testing.T) {
	for _, axis := range []Point{{1, 0}, {0, 1}} {
		w := &World{Grid: make(Grid), MouseSpawn: map[string]SpawnState{"m": SpawnInside},
			MouseSpawnGroup: map[string]int{"m": 3}, MouseSpawnStart: map[string]Point{"m": {2, 2}}}
		line := func(i int) Point { return Point{9 + i*axis[0], 9 + i*axis[1]} }
		w.Grid[line(0)], w.Grid[line(6)] = Cell{Kind: Spawn, SpawnGroup: 3}, Cell{Kind: Spawn, SpawnGroup: 3}
		movement := w.StepsFor(Mouse{ID: "m"})
		for i := 1; i < 6; i++ {
			q := line(i)
			if !movement.RoomGap(q) || movement.OutsideAt(q) || movement.CanEnter(line(i-1), q, Floor, true) {
				t.Fatal("wide room gap", q)
			}
		}
		for _, barrier := range []Cell{{Kind: Wall}, {Kind: Spawn, SpawnGroup: 2}} {
			w.Grid[line(4)] = barrier
			if movement.RoomGap(line(2)) || movement.RoomGap(line(4)) {
				t.Fatal("gap crossed a barrier", barrier, axis)
			}
		}
	}
}

func TestOutsideRoomNeedsConnectedEvidence(t *testing.T) {
	m := Mouse{ID: "m", Position: Point{3, 4}}
	w := &World{Grid: make(Grid), MouseSpawn: map[string]SpawnState{"m": SpawnInside}, MouseSpawnGroup: map[string]int{"m": 1}}
	for x := 3; x <= 12; x++ {
		for y := 3; y <= 5; y++ {
			w.Grid[Point{x, y}] = Cell{Kind: Floor}
		}
	}
	w.Grid[m.Position] = Cell{Kind: Spawn, SpawnGroup: 1}
	atFive := Point{8, 4}
	if w.StepsFor(m).OutsideAt(atFive) {
		t.Fatal("distance 5 or 11th unmarked floor claimed a crossing")
	}
	peer := Mouse{ID: "peer", Position: Point{12, 5}, ImmunityTurns: 1}
	w.Mice = []Mouse{m, peer}
	if !w.StepsFor(m).OutsideAt(atFive) {
		t.Fatal("connected immune peer missed")
	}
	w.Mice[1].ImmunityTurns = 0
	w.MouseSpawn["peer"] = SpawnOutside
	if !w.StepsFor(m).OutsideAt(atFive) {
		t.Fatal("connected outside peer missed")
	}
	for x := 13; x <= 20; x++ {
		w.Grid[Point{x, 5}] = Cell{Kind: Floor}
	}
	w.Mice[1].Position = Point{20, 5}
	if !w.StepsFor(m).OutsideAt(atFive) {
		t.Fatal("distant witness in the same observed component missed")
	}
	w.Mice[1].Position = Point{12, 7}
	w.Grid[Point{12, 7}] = Cell{Kind: ExitConfirmed}
	if w.StepsFor(m).OutsideAt(atFive) {
		t.Fatal("disconnected evidence leaked through fog")
	}
	w.Grid[Point{12, 5}] = Cell{Kind: ExitConfirmed}
	if !w.StepsFor(m).OutsideAt(atFive) {
		t.Fatal("connected exit missed")
	}
	w.Grid[Point{12, 5}] = Cell{Kind: Floor}
	w.Grid[Point{6, 4}] = Cell{Kind: Wall}
	if !w.StepsFor(m).OutsideAt(atFive) {
		t.Fatal("observed wall separates the landing from the birth cell")
	}
}

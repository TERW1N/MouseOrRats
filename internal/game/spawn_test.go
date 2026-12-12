package game

import "testing"

func TestRoom215DoorBeforeGap(t *testing.T) {
	m := Mouse{ID: "89726b", Position: Point{18, 317}}
	w := &World{Grid: make(Grid), MouseSpawn: map[string]SpawnState{m.ID: SpawnInside},
		MouseSpawnGroup: map[string]int{m.ID: 215}, MouseSpawnStart: map[string]Point{m.ID: m.Position}}
	for x := 19; x <= 27; x++ {
		w.Grid[Point{x, 318}] = Cell{Kind: Floor}
	}
	for _, q := range []Point{m.Position, {19, 318}, {23, 318}, {25, 318}, {26, 318}, {27, 315}, {27, 321}} {
		w.Grid[q] = Cell{Kind: Spawn, SpawnGroup: 215}
	}
	for x := 21; x <= 26; x++ {
		w.Grid[Point{x, 317}], w.Grid[Point{x, 319}] = Cell{Kind: Wall}, Cell{Kind: Wall}
	}
	s := w.StepsFor(m)
	for x := 20; x < 23; x++ {
		q := Point{x, 318}
		if !s.RoomGap(q) || s.OutsideAt(q) {
			t.Fatal("crossed before the door", q)
		}
	}
	door, outside := Point{26, 318}, Point{27, 318}
	crossed := s.OutsideAt(outside)
	if !s.nearRoom(outside) || s.RoomGap(outside) || !crossed || !s.CanStep(door, outside, false) || s.CanStep(outside, door, crossed) {
		t.Fatal("flanked doorway lost to perpendicular gap or allowed same-turn reentry")
	}
	w.MouseSpawn[m.ID], m.Position = SpawnOutside, outside
	if w.StepsFor(m).CanStep(outside, door, false) {
		t.Fatal("27 → 26 allowed next turn")
	}
	w.Grid[Point{30, 318}] = Cell{Kind: Spawn, SpawnGroup: 215}
	w.Grid[Point{27, 319}] = Cell{Kind: Floor}
	if s.RoomGap(outside) || !w.StepsFor(m).CanStep(Point{28, 318}, outside, false) {
		t.Fatal("collinear markers concealed the observed opening")
	}
	delete(w.Grid, Point{30, 318})
	w.Grid[Point{27, 319}], w.Grid[Point{27, 317}] = Cell{Kind: Wall}, Cell{Kind: Wall}
	if !w.StepsFor(m).CanStep(Point{28, 318}, outside, false) {
		t.Fatal("inferred a second door on the exterior tile")
	}
	w.Grid[Point{17, 310}], w.Grid[Point{24, 310}] = Cell{Kind: Spawn, SpawnGroup: 215}, Cell{Kind: Spawn, SpawnGroup: 215}
	if s.RoomGap(Point{22, 310}) {
		t.Fatal("gap limit grew beyond six")
	}
}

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

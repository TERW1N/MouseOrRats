package sim

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

func TestGeometryCalibration(t *testing.T) {
	for _, size := range []int{451, 601, 911, 1201} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			a, err := generate(size, 20, 42, DefaultDensities(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(a.rooms) < 40 {
				t.Fatal(len(a.rooms))
			}
			var degrees [5]int
			var features [2][2]int
			floor := 0
			for i, open := range a.floor {
				if !open {
					continue
				}
				floor++
				p := a.pos(i)
				if !a.inside(p) {
					t.Fatalf("outside %v", p)
				}
				k := 0
				for _, d := range game.Directions {
					if a.open(p.Add(d.Delta())) {
						k++
					}
				}
				degrees[k]++
				if a.exit(p) && a.dist[i] != 0 {
					t.Fatalf("exit not a BFS source %v", p)
				}
				band := 1
				r := math.Sqrt(float64(sq(p.Sub(a.center)))) / float64(a.radius)
				if r >= .15 && r <= .75 {
					band = 0
				}
				features[band][0]++
				features[band][1] += a.loose[p].Coins
			}
			rate := func(d int) float64 { return float64(degrees[d]) / float64(floor) }
			t.Logf("degrees 1/2/3/4 %.3f %.3f %.3f %.3f", rate(1), rate(2), rate(3), rate(4))
			if rate(1) >= .01 || math.Abs(rate(2)-.07) > .027 || math.Abs(rate(3)-.44) > .035 || math.Abs(rate(4)-.49) > .035 {
				t.Fatal("corridor degree distribution", degrees)
			}
			gradient := float64(features[0][1]*features[1][0]) / float64(features[1][1]*features[0][0])
			if gradient < 15 || gradient > 40 {
				t.Fatal("radial coin ratio", gradient)
			}
			orientations := map[game.Dir]bool{}
			for ri, r := range a.rooms {
				exits := 0
				for _, p := range r.cells {
					if a.spawn(p) != int32(ri+1) || a.dist[a.index(p)] <= 0 {
						t.Fatal(ri, p)
					}
					for _, dir := range game.Directions {
						q := p.Add(dir.Delta())
						if !a.open(q) || a.spawn(q) != 0 {
							continue
						}
						if q != r.door || a.obstacle(q, p) != "spawn" {
							t.Fatal(p, q)
						}
						exits++
						orientations[dir] = true
					}
					for dx := -19; dx <= 19; dx++ {
						for dy := -19; dy <= 19; dy++ {
							if dx*dx+dy*dy > 361 {
								continue
							}
							if _, ok := a.traps[p.Add(point{dx, dy})]; ok {
								t.Fatal("trap at spawn")
							}
						}
					}
				}
				if exits != 1 {
					t.Fatalf("room %d has %d door edges", ri, exits)
				}
			}
			if len(orientations) != 4 {
				t.Fatal(orientations)
			}
		})
	}
}

func TestShadowcasting(t *testing.T) {
	e := field(2)
	a := mouse(e, 0, point{12, 12}, game.Right)
	has := func(ps []point, q point) bool { return slices.Contains(ps, q) }
	static := e.vision(a.Mouse)
	if !has(static, point{39, 12}) || !has(static, point{12, 8}) || has(static, point{11, 12}) {
		t.Fatal("unlimited forward half-plane with both side rays")
	}
	b := mouse(e, 5, point{14, 12}, game.Left)
	v := e.vision(a.Mouse)
	if !has(v, b.Position) || has(v, point{15, 12}) {
		t.Fatal("mouse shadow")
	}
	delete(e.occ, b.Position)
	b.Position = point{13, 15}
	e.occ[b.Position] = 5
	if !has(e.vision(a.Mouse), point{15, 12}) || len(e.views) != 1 {
		t.Fatal("stale dynamic shadow or missing cache")
	}
	// Geometry is immutable in play. Use a fresh cache for the wall fixture.
	p := point{12, 11}
	e.board.floor[e.board.index(p)] = false
	clear(e.views)
	q := point{13, 9}
	if has(e.cast(a.Position, a.Facing, false, nil), q) || !has(e.vision(a.Mouse), q) || !has(e.vision(a.Mouse), p) {
		t.Fatal("parallel wall peek", q)
	}
	c := mouse(e, 1, point{13, 12}, game.Right)
	s := e.Snapshot(0)
	if has(e.vision(a.Mouse), q) {
		t.Fatal("peek through a mouse")
	}
	delete(e.occ, b.Position)
	b.Position = point{15, 12}
	e.occ[b.Position] = 5
	s = e.Snapshot(0)
	if len(s.Enemy) != 1 || !slices.Equal(s.Enemy[0].SeenBy, []string{c.ID}) {
		t.Fatal(s.Enemy)
	}
}

func TestHybridObservations(t *testing.T) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	p := point{28, 28}
	q := point{28, 29}
	wall := point{29, 29}
	s := game.Snapshot{RoundID: "test", TurnNo: 1, Cells: []point{p, q}, Walls: []point{wall},
		Coins: []game.LootStack{{28, 28, 1}}, Boots: []point{p}, Bags: []game.LootBag{{Position: q}}}
	if err := writeExchange(enc, s, "arena", nil, wireArena(s), nil); err != nil {
		t.Fatal(err)
	}
	s.TurnNo++
	s.Cells = []point{p}
	s.Coins = nil
	s.Boots = nil
	s.Bags = nil
	s.Cheese = []game.LootStack{{28, 28, 1}}
	if err := writeExchange(enc, s, "arena", nil, wireArena(s), nil); err != nil {
		t.Fatal(err)
	}
	if err := writeExchange(enc, s, "logs", nil, []map[string]string{{"message": "mouse a teleported [28 29] -> [25 26]"}}, nil); err != nil {
		t.Fatal(err)
	}
	o, err := ReadOverlay(&buf)
	if err != nil {
		t.Fatal(err)
	}
	a, err := generate(101, 2, 12, DefaultDensities(), o)
	if err != nil {
		t.Fatal(err)
	}
	if a.open(wall) || !a.open(p) || !a.open(q) || a.loose[p].Coins != 0 || a.loose[p].Cheese != 1 || a.loose[p].Boots != 0 || len(a.bags[q]) != 1 || a.bags[q][0].Inventory == (game.Inventory{}) || a.traps[q].Type != "teleport" {
		t.Fatal(a.loose[p], a.bags[q], a.traps[q])
	}
	bad := record.Entry{HTTPStatus: 200, Kind: "arena", RawResp: json.RawMessage(`{"roundId":"a","cells":[[1]]}`)}
	_ = enc.Encode(bad)
	if _, err := ReadOverlay(&buf); err == nil {
		t.Fatal("accepted malformed point")
	}
}

func TestHybridReconnectsSpawnWithoutMovingWalls(t *testing.T) {
	a := newArena(61)
	r := room{cells: [6]point{{9, 29}, {9, 30}, {9, 31}, {10, 29}, {10, 30}, {10, 31}}, door: point{11, 30}}
	a.rooms = []room{r}
	for _, p := range r.cells {
		a.carve(p)
		a.group[a.index(p)] = 1
	}
	a.carve(r.door)
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			a.carve(a.center.Add(point{dx, dy}))
		}
	}
	o := &Overlay{cells: make(map[point]observed)}
	for y := 25; y <= 35; y++ {
		o.set(point{17, y}, observed{})
	}
	if err := o.connectRooms(a); err != nil {
		t.Fatal(err)
	}
	a.distances()
	if a.dist[a.index(r.door)] < 0 {
		t.Fatal("unreachable door")
	}
	for _, p := range o.order {
		if a.open(p) {
			t.Fatal("carved observed wall", p)
		}
	}
	for _, p := range r.cells {
		for _, d := range game.Directions {
			q := p.Add(d.Delta())
			if a.open(q) && a.spawn(q) == 0 && q != r.door {
				t.Fatal("punctured spawn", q)
			}
		}
	}
}

func TestHybridBallHistory(t *testing.T) {
	a := field(1).board
	o := &Overlay{cells: make(map[point]observed)}
	o.ballFrames = [][]game.VisibleTrap{{{Type: "ball", Position: point{12, 12}, Facing: game.Right, Active: true}}, {{Type: "ball", Position: point{18, 12}, Facing: game.Left, Active: false}}}
	o.applyBalls(a)
	if len(a.balls) != 1 || a.balls[0].pos != (point{18, 12}) || a.balls[0].again <= 1 {
		t.Fatal(a.balls)
	}
}

package sim

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"datsescape/internal/game"
)

func TestReadAnchorOverlayExcludesEarlierAndFutureDynamics(t *testing.T) {
	old := `{"kind":"arena","httpStatus":200,"roundId":"r","turnNo":1,"rawResp":{"roundId":"r","turnNo":1,"cells":[[20,20],[21,20]],"coins":[[20,20]],"traps":[{"type":"ball","position":[21,20],"facing":"down"}]}}`
	anchor := `{"kind":"arena","httpStatus":200,"roundId":"r","turnNo":2,"rawResp":{"roundId":"r","turnNo":2,"size":[51,51],"walls":[[23,20]],"cells":[[20,20],[22,20]],"coins":[[22,20,3]],"bags":[{"position":[24,20]},{"position":[25,20],"cap":1}],"traps":[{"type":"ball","position":[22,20],"facing":"up"}],"trapEvents":[{"type":"hatch","position":[20,20]}]}}`
	duplicate := `{"kind":"arena","httpStatus":200,"roundId":"r","turnNo":2,"rawResp":{"roundId":"r","turnNo":2,"cells":[[30,20]],"coins":[[20,20,99]]}}`
	future := `{"kind":"arena","httpStatus":200,"roundId":"r","turnNo":3,"rawResp":{"roundId":"r","turnNo":3,"cells":[[31,20]],"cheese":[[20,20,99]]}}`
	a, err := ReadAnchorOverlay(strings.NewReader(strings.Join([]string{old, anchor}, "\n")), "r", 2)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ReadAnchorOverlay(strings.NewReader(strings.Join([]string{old, anchor, duplicate, future, "malformed appended junk"}, "\n")), "r", 2)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("appending duplicate/future frames changed anchor: %v", err)
	}
	if a.anchorSize != 51 || !a.cells[point{21, 20}].open || a.anchorVisible[point{21, 20}] || a.cells[point{20, 20}].loose.Coins != 0 || a.cells[point{22, 20}].loose.Coins != 3 {
		t.Fatalf("incorrect static/dynamic separation: %#v", a.cells)
	}
	if len(a.traps) != 0 || len(a.ballFrames) != 1 || len(a.ballFrames[0]) != 1 || !a.ballFrames[0][0].Active {
		t.Fatalf("incorrect trap evidence: traps %v frames %v", a.traps, a.ballFrames)
	}
	board := newArena(51)
	if err := a.applyGeometry(board); err != nil {
		t.Fatal(err)
	}
	a.applyItems(board, stream(42, 4))
	if len(board.balls) != 1 || board.balls[0].pos != (point{22, 20}) || board.balls[0].again != 0 || (len(board.bags[point{24, 20}]) != 1 || board.bags[point{24, 20}][0].Inventory != (game.Inventory{})) || board.bags[point{25, 20}][0].Cap != 1 {
		t.Fatalf("incorrect seeded dynamics: %+v %+v", board.balls, board.bags)
	}
}

func TestAnchorRequiresExactTurnInContiguousCapture(t *testing.T) {
	input := strings.Join([]string{
		`{"kind":"arena","httpStatus":200,"roundId":"a","rawResp":{"roundId":"a","turnNo":0}}`,
		`{"kind":"arena","httpStatus":200,"roundId":"a","turnNo":2,"rawResp":{"roundId":"a","turnNo":2}}`,
		`{"kind":"arena","httpStatus":200,"roundId":"b","turnNo":1,"rawResp":{"roundId":"b","turnNo":1}}`,
		`{"kind":"arena","httpStatus":200,"roundId":"a","turnNo":3,"rawResp":{"roundId":"a","turnNo":3}}`,
	}, "\n")
	for _, tc := range []struct {
		round string
		turn  int
		ok    bool
	}{{"", 0, true}, {"", 1, false}, {"b", 1, true}, {"a", 3, false}} {
		_, err := ReadAnchorOverlay(strings.NewReader(input), tc.round, tc.turn)
		if (err == nil) != tc.ok {
			t.Errorf("unexpected result for %+v: %v", tc, err)
		}
	}
}

func TestLiveHardWireOmitsOnlyActiveBallTrue(t *testing.T) {
	s := game.Snapshot{Coins: []game.LootStack{{1, 2, 1}}, Traps: []game.VisibleTrap{
		{Position: point{3, 4}, Facing: game.Right, Type: "ball", Active: true},
		{Position: point{5, 6}, Facing: game.Left, Type: "ball", Active: false},
	}}
	for _, tt := range []struct {
		hard bool
		wire any
	}{
		{false, wireArena(s)}, {true, wireHardArena(s)},
	} {
		b, err := json.Marshal(tt.wire)
		if err != nil {
			t.Fatal(err)
		}
		var w struct {
			Coins []point                  `json:"coins"`
			Traps []struct{ Active *bool } `json:"traps"`
		}
		if err := json.Unmarshal(b, &w); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(w.Coins, []point{{1, 2}}) || len(w.Traps) != 2 ||
			(w.Traps[0].Active == nil) != tt.hard || w.Traps[1].Active == nil || *w.Traps[1].Active {
			t.Fatalf("hard=%v: %s", tt.hard, b)
		}
		var back game.Snapshot
		if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back.Traps, s.Traps) {
			t.Fatalf("hard=%v: trap round trip %v: %v", tt.hard, back.Traps, err)
		}
	}
}

func TestLiveHardPresetAndTournamentMetrics(t *testing.T) {
	hard := ProfileDefaults("live-hard")
	if hard.Diameter != 823 || hard.Rounds != 4 || hard.Teams != 70 || hard.Turns != 900 || hard.Seed != 42 ||
		hard.Rules.BallDisarmTurns != 0 || hard.Densities.Hatch != .013 || hard.Densities.Teleport != .005 ||
		hard.Densities.Coin != .005 || hard.Densities.Cheese != .0065 {
		t.Fatalf("wrong hard options: %+v", hard)
	}
	sum := Stats{MinDist: -1}
	mergeHardMetrics(&sum, Stats{MinDist: -1, Explored: 5, EnemyLossesLow: 2})
	if sum.FirstExitTurn != 0 || sum.MinDist != -1 {
		t.Fatalf("unknown metrics must stay unknown: %+v", sum)
	}
	mergeHardMetrics(&sum, Stats{MinDist: 12, FirstExitTurn: 8, Explored: 10, EnemyLossesHigh: 1})
	mergeHardMetrics(&sum, Stats{MinDist: 3, FirstExitTurn: 11, Explored: 20, EnemyLossesLow: 4, EnemyLossesHigh: 3})
	if sum.FirstExitTurn != 8 || sum.MinDist != 3 || sum.Explored != 35 || sum.EnemyLossesLow != 6 || sum.EnemyLossesHigh != 4 {
		t.Fatalf("wrong independent rounds aggregation: %+v", sum)
	}
}

func TestAnchorBagVisibilityAndPickup(t *testing.T) {
	in := `{"kind":"arena","httpStatus":200,"roundId":"r","turnNo":50,"rawResp":{"roundId":"r","turnNo":50,"bags":[{"position":[21,20],"armor":1},{"position":[22,20]}]}}`
	o, err := ReadAnchorOverlay(strings.NewReader(in), "r", 50)
	if err != nil {
		t.Fatal(err)
	}
	e := field(2)
	e.board.hard = true
	u := mouse(e, 0, point{20, 20}, game.Right)
	v := mouse(e, squad, point{24, 20}, game.Left)
	o.applyItems(e.board, stream(42, 4))

	known, unknown := point{21, 20}, point{22, 20}
	if got := e.Snapshot(0).Bags; !reflect.DeepEqual(got, []game.LootBag{{Position: known, Armor: 1}, {Position: unknown}}) {
		t.Fatalf("owner perception did not preserve contents and masked marker: %+v", got)
	}
	if got := e.Snapshot(1).Bags; !reflect.DeepEqual(got, []game.LootBag{{Position: known}, {Position: unknown}}) {
		t.Fatalf("other team was told contents not visible from its perspective: %+v", got)
	}
	step(e, move(u, known))
	if u.Position != known || u.Equipment != (game.Equipment{Armor: 1}) || len(e.board.bags[known]) != 0 {
		t.Fatalf("known bag did not give exactly the recorded armor: %+v bags=%v", u, e.board.bags)
	}
	step(e, move(v, point{23, 20}, unknown))
	if v.Position != unknown || v.Equipment != (game.Equipment{}) || v.Pocket != (game.Pocket{}) || len(e.board.bags[unknown]) != 0 {
		t.Fatalf("masked bag should be consumed without granting unobserved items: %+v bags=%v", v, e.board.bags)
	}
}

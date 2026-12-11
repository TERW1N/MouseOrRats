package sim

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
)

var cutoffFixtureTime = time.Unix(12345, 0).UTC()

func overlayTestBody(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func cutoffArenaEntry(t *testing.T, s game.Snapshot, ts time.Time) record.Entry {
	t.Helper()
	return record.Entry{Kind: "arena", RoundID: s.RoundID, TurnNo: s.TurnNo,
		HTTPStatus: 200, TS: ts, LatencyMs: 5, RawResp: overlayTestBody(t, s)}
}

func cutoffLogEntry(t *testing.T, round string, turn int, ts time.Time, msg string) record.Entry {
	t.Helper()
	return record.Entry{Kind: "logs", RoundID: round, TurnNo: turn, HTTPStatus: 200, TS: ts, LatencyMs: 10,
		RawResp: overlayTestBody(t, []api.LogMessage{{Time: cutoffFixtureTime.Add(-time.Second).Format(time.RFC3339Nano), Message: msg}})}
}

func cutoffRecording(t *testing.T, rows ...any) string {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, row := range rows {
		if err := enc.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

func loadCutoff(t *testing.T, data string, round string, turn int) *Overlay {
	t.Helper()
	o, err := ReadOverlayWithOptions(strings.NewReader(data), OverlayOptions{RoundID: round, ThroughTurn: turn, UseCutoff: true})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestOverlayCutoffUsesOnlyOrderedPrefix(t *testing.T) {
	const round = "75103-a0ff01"
	start := cutoffFixtureTime
	wall, floor, retained, duplicate, unseen := point{23, 24}, point{23, 25}, point{22, 25}, point{24, 25}, point{20, 25}
	prefix := cutoffRecording(t,
		cutoffArenaEntry(t, game.Snapshot{RoundID: round, TurnNo: 5, NextTurnIn: 1,
			Walls: []point{wall}, Cells: []point{floor, retained}, Coins: []game.LootStack{{23, 25, 4}}}, start),
		// A skipped turn and an unsuccessful frame must not become observations.
		record.Entry{Kind: "arena", RoundID: round, TurnNo: 6, HTTPStatus: 503,
			RawResp: overlayTestBody(t, game.Snapshot{RoundID: round, TurnNo: 6, Walls: []point{unseen}})},
		cutoffArenaEntry(t, game.Snapshot{RoundID: round, TurnNo: 7, NextTurnIn: 1,
			Cells: []point{floor}, Cheese: []game.LootStack{{23, 25, 2}},
			TrapEvents: []game.TrapEvent{{Type: "hatch", Position: point{25, 25}}}}, start.Add(2*time.Second)),
		cutoffArenaEntry(t, game.Snapshot{RoundID: round, TurnNo: 7, NextTurnIn: .5,
			Cells: []point{duplicate}}, start.Add(2500*time.Millisecond)),
		cutoffLogEntry(t, round, 7, start.Add(2600*time.Millisecond), "mouse a teleported [26, 25] -> [27 25]"),
	)
	suffixA := cutoffRecording(t,
		// The first future arena deliberately has no timing. File order alone
		// closes the prefix, even for a later response with a backdated label.
		cutoffArenaEntry(t, game.Snapshot{RoundID: round, TurnNo: 8, Walls: []point{floor}, Cells: []point{unseen},
			Bags: []game.LootBag{{Position: duplicate, Boots: 9}}, Traps: []game.VisibleTrap{{Position: retained, Type: "ball"}}}, time.Time{}),
		cutoffLogEntry(t, round, 7, start.Add(2650*time.Millisecond), "mouse a fell into a hatch at [20 25]"),
		cutoffArenaEntry(t, game.Snapshot{RoundID: round, TurnNo: 7, Cells: []point{wall}}, start.Add(2700*time.Millisecond)),
	)
	suffixB := cutoffRecording(t,
		record.Entry{Kind: "arena", RoundID: round, TurnNo: 8, HTTPStatus: 200, RawResp: json.RawMessage(`{"future":true,"cells":"irrelevant"}`)},
		cutoffLogEntry(t, round, 5, start.Add(200*time.Millisecond), "mouse a teleported [22 22] -> [22 25]"),
	) + "{this suffix is not even valid JSONL\n"

	want := loadCutoff(t, prefix, round, 7)
	for _, suffix := range []string{suffixA, suffixB} {
		o := loadCutoff(t, prefix+suffix, round, 7)
		if !reflect.DeepEqual(o, want) {
			t.Fatalf("changing only the later recording altered overlay: got %+v, want %+v", o, want)
		}
	}
	if !want.known(wall) || want.cells[wall].open || !want.cells[floor].open ||
		!want.cells[retained].open || !want.cells[duplicate].open || want.known(unseen) {
		t.Fatalf("incorrect geometry evidence: %+v", want.cells)
	}
	if got := want.cells[floor].loose; got.Coins != 0 || got.Cheese != 2 {
		t.Fatalf("last sighting didn't replace visible loot: %+v", got)
	}
	logOnly := point{26, 25}
	if want.traps[point{25, 25}] != "hatch" || want.traps[logOnly] != "teleport" || want.known(logOnly) ||
		len(want.traps) != 2 || len(want.ballFrames) != 0 {
		t.Fatalf("traps=%v ball sightings=%v", want.traps, want.ballFrames)
	}
	a := newArena(61)
	a.carve(wall)
	if err := want.applyGeometry(a); err != nil {
		t.Fatal(err)
	}
	if a.open(wall) || !a.open(floor) || !a.open(duplicate) {
		t.Fatal("overlay failed to preserve observed wall and floor")
	}
}

func TestOverlayCutoffRequiresTimelyLogReceipt(t *testing.T) {
	const round = "75104-914323"
	start := cutoffFixtureTime
	arena := cutoffArenaEntry(t, game.Snapshot{RoundID: round, TurnNo: 0, NextTurnIn: 1}, start)
	noClock := cutoffArenaEntry(t, game.Snapshot{RoundID: round, TurnNo: 0}, start)
	msg := "mouse a fell into a hatch at [12, 14]"
	timely := cutoffLogEntry(t, round, 0, start.Add(500*time.Millisecond), msg)
	crossing := cutoffLogEntry(t, round, 0, start.Add(990*time.Millisecond), msg)
	crossing.LatencyMs = 20
	noTS := timely
	noTS.TS = time.Time{}
	negativeLatency := timely
	negativeLatency.LatencyMs = -1
	zeroLatency := timely
	zeroLatency.LatencyMs = 0
	futureRound := timely
	futureRound.RoundID = "75104-111111"
	otherTurn := timely
	otherTurn.TurnNo = 1
	pos := point{12, 14}
	for _, tc := range []struct {
		name string
		rows []any
		want bool
	}{
		{"matching-turn", []any{arena, timely}, true},
		{"explicit-zero-latency", []any{arena, zeroLatency}, true},
		{"late-response-before-next-arena", []any{arena, crossing}, false},
		{"late-response-closes-prefix", []any{arena, crossing, timely}, false},
		{"no-exchange-timestamp", []any{arena, noTS}, false},
		{"invalid-latency", []any{arena, negativeLatency}, false},
		{"missing-latency", []any{arena, map[string]any{"kind": "logs", "roundId": round, "turnNo": 0, "ts": timely.TS, "httpStatus": 200, "rawResp": timely.RawResp}}, false},
		{"missing-turn-zero", []any{arena, map[string]any{"kind": "logs", "roundId": round, "ts": timely.TS, "latencyMs": 10, "httpStatus": 200, "rawResp": timely.RawResp}}, false},
		{"no-arena-deadline", []any{noClock, timely}, false},
		{"before-arena", []any{timely, arena}, false},
		{"different-round-full-id", []any{arena, futureRound}, false},
		{"different-labelled-turn", []any{arena, otherTurn}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := loadCutoff(t, cutoffRecording(t, tc.rows...), round, 0)
			if (got.traps[pos] == "hatch") != tc.want {
				t.Fatalf("trap presence=%v, want %t", got.traps, tc.want)
			}
		})
	}
}

func TestOverlayCutoffSelectsOneRoundCapture(t *testing.T) {
	const first, target, last = "75105-c1c1c1", "75105-a0a0a0", "75105-9d9d9d"
	p, q, r, resumed := point{19, 20}, point{20, 20}, point{21, 20}, point{22, 20}
	arena := func(id string, turn int, p point) record.Entry {
		return cutoffArenaEntry(t, game.Snapshot{RoundID: id, TurnNo: turn, Cells: []point{p}}, time.Time{})
	}
	data := cutoffRecording(t, arena(first, 1, p), arena(target, 1, q), arena(last, 1, r), arena(target, 2, resumed))
	for _, chosen := range []struct {
		id  string
		pos point
	}{{"", p}, {target, q}} {
		got := loadCutoff(t, data, chosen.id, 2)
		if len(got.cells) != 1 || !got.cells[chosen.pos].open {
			t.Fatalf("round %q mixed captures: %v", chosen.id, got.cells)
		}
	}
	if _, err := ReadOverlayWithOptions(strings.NewReader(data), OverlayOptions{RoundID: "75105", UseCutoff: true, ThroughTurn: 2}); err == nil ||
		!strings.Contains(err.Error(), `for round "75105"`) {
		t.Fatalf("expected explicit absent round error, got %v", err)
	}
	if _, err := ReadOverlay(strings.NewReader(data)); err == nil || !strings.Contains(err.Error(), "multiple rounds") {
		t.Fatalf("legacy mixed-round rejection changed: %v", err)
	}
}

func TestOverlayCutoffRejectsUnattributedArena(t *testing.T) {
	const round = "75106-e29a09"
	s := game.Snapshot{RoundID: round, TurnNo: 8}
	valid := cutoffArenaEntry(t, s, time.Time{})
	badID := valid
	badID.RawResp = json.RawMessage(`{"roundId":"75106-d38a44","turnNo":8,"cells":[[20,20]]}`)
	badTurn := valid
	badTurn.RawResp = json.RawMessage(`{"roundId":"75106-e29a09","turnNo":9,"cells":[[20,20]]}`)
	missingTurn := valid
	missingTurn.RawResp = json.RawMessage(`{"roundId":"75106-e29a09","cells":[[20,20]]}`)
	for _, tc := range []struct {
		entry record.Entry
		turn  int
		err   string
	}{
		{badID, 8, "arena roundId mismatch"},
		{badTurn, 8, "arena turnNo mismatch"},
		{missingTurn, 8, "arena missing a valid turnNo"},
		{valid, 7, "no successful arena frames"},
		{valid, -1, "cutoff turn must be non-negative"},
	} {
		_, err := ReadOverlayWithOptions(strings.NewReader(cutoffRecording(t, tc.entry)), OverlayOptions{RoundID: round, ThroughTurn: tc.turn, UseCutoff: true})
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Fatalf("expected %q, got %v", tc.err, err)
		}
	}
}

func TestOverlayCutoffPreservesKnownCapButDoesNotInventHiddenLoot(t *testing.T) {
	const round = "75107-a13cde"
	hidden, known := point{10, 10}, point{10, 11}
	s := game.Snapshot{RoundID: round, TurnNo: 1, Bags: []game.LootBag{{Position: hidden}, {Position: known, Cap: 1}}}
	data := cutoffRecording(t, cutoffArenaEntry(t, s, time.Time{}))
	o := loadCutoff(t, data, round, 1)
	e := field(1)
	e.board.bags[hidden] = []bag{{Inventory: game.Inventory{Equipment: game.Equipment{Boots: 1}}, generated: true, owner: -1}}
	// No RNG is needed to represent observed inventory; an accidental gearBag
	// fallback here would panic. Unknown content cannot be simulated as loot.
	o.applyItems(e.board, nil)
	if len(o.cells[hidden].bags) != 1 || len(e.board.bags[hidden]) != 0 {
		t.Fatalf("hidden sighting lost or concrete loot retained: observed=%v seeded=%v", o.cells[hidden].bags, e.board.bags[hidden])
	}
	if got := e.board.bags[known]; len(got) != 1 || got[0].Inventory.Equipment != (game.Equipment{Cap: 1}) || got[0].generated {
		t.Fatalf("known cap didn't reach the simulated board: %+v", got)
	}
	u := mouse(e, 0, known, game.Up)
	e.pickup(u)
	again := e.Snapshot(0)
	if len(again.Mice) != 1 || again.Mice[0].Equipment != (game.Equipment{Cap: 1}) {
		t.Fatalf("known cap didn't survive load, apply and pickup: %v", again.Mice)
	}

	legacy, err := ReadOverlay(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defaultOptions, err := ReadOverlayWithOptions(strings.NewReader(data), OverlayOptions{})
	if err != nil || !reflect.DeepEqual(legacy, defaultOptions) {
		t.Fatalf("zero options changed historical loading: %v", err)
	}
	legacyBoard := newArena(61)
	legacy.applyItems(legacyBoard, stream(42, 4))
	for _, p := range []point{hidden, known} {
		got := legacyBoard.bags[p]
		if len(got) != 1 || !got[0].generated || got[0].Inventory == (game.Inventory{}) {
			t.Fatalf("legacy bag fallback changed at %v: %v", p, got)
		}
	}
}

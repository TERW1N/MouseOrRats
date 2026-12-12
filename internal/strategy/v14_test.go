package strategy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/rules"
	"datsescape/internal/world"
)

func spawn18553(t *testing.T) (game.Snapshot, map[p]bool) {
	t.Helper()
	b, err := os.ReadFile("../../testdata/spawn_18553_t1.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		game.Snapshot
		VerifiedFloor []p `json:"verifiedFloorT1ToT5"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Mice) != 7 || len(s.VerifiedFloor) == 0 {
		t.Fatal("incomplete room 18553 fixture")
	}
	for _, mouse := range s.Mice {
		x, y := mouse.Position[0], mouse.Position[1]
		if x < 26 || x > 28 || y < 519 || y > 521 {
			t.Fatal("mouse outside recorded 3x3 room at birth", mouse)
		}
	}
	// Later observations serve only as the movement oracle. The planner
	// receives the T1 view, then its own simulated movements and landings.
	floor := make(map[p]bool)
	for _, q := range s.Cells {
		floor[q] = true
	}
	for _, q := range s.VerifiedFloor {
		floor[q] = true
	}
	return s.Snapshot, floor
}

func TestSevenLeaveSpawn(t *testing.T) {
	for _, narrow := range []bool{false, true} {
		for _, immunity := range []int{7, 8} {
			t.Run(fmt.Sprintf("narrow=%t/immune=%d", narrow, immunity), func(t *testing.T) {
				var expected []map[string]game.Goal
				var commands []map[string]game.MouseAction
				for order := 0; order < 3; order++ {
					s, floor := spawn18553(t)
					if order == 1 {
						slices.Reverse(s.Mice)
					}
					if order == 2 {
						s.Mice = append(slices.Clone(s.Mice[3:]), s.Mice[:3]...)
					}
					outside := func(q p) bool { return q[0] > 30 || q[0] == 30 && q[1] != 520 }
					if narrow {
						// One exterior corridor through x=29, with no lateral landing
						// until four cells beyond the room.
						s.Cells, s.Walls = nil, nil
						clear(floor)
						for x := 24; x <= 46; x++ {
							for y := 516; y <= 524; y++ {
								q := p{x, y}
								if x >= 26 && x <= 28 && y >= 519 && y <= 521 || x >= 29 && (y == 520 || x >= 34 && y >= 518 && y <= 522) {
									s.Cells = append(s.Cells, q)
									floor[q] = true
								} else {
									s.Walls = append(s.Walls, q)
								}
							}
						}
						outside = func(q p) bool { return q[0] >= 30 }
					}
					var tracker world.Tracker
					var pl Planner
					cfg := game.DefaultConfig()
					count := 0
					for tick := 0; tick < 5; tick++ {
						tracker.Update(s, time.Unix(int64(s.TurnNo), 0), time.Time{}, cfg)
						w := &tracker.World
						d := pl.Decide(context.Background(), w, cfg)
						safe, notes := rules.ValidateAndSanitize(w, d)
						if len(notes) != 0 || len(d.Mice) != 7 || len(safe.Mice) != 7 {
							t.Fatalf("turn %d: %d/%d commands, %v, goals %v", s.TurnNo, len(d.Mice), len(safe.Mice), notes, d.Goals)
						}
						if order == 0 {
							expected = append(expected, maps.Clone(d.Goals))
						} else if tick >= len(expected) || !maps.Equal(expected[tick], d.Goals) {
							t.Fatalf("turn %d permuted goals %v", s.TurnNo, d.Goals)
						}
						ends := map[p]bool{}
						ids := map[string]bool{}
						byID := make(map[string]game.MouseAction)
						count = 0
						s.Moves = nil
						for _, a := range safe.Mice {
							i := slices.IndexFunc(s.Mice, func(m game.Mouse) bool { return m.ID == a.ID })
							if i < 0 || ids[a.ID] {
								t.Fatal("unknown or duplicate command", a.ID)
							}
							ids[a.ID] = true
							byID[a.ID] = a
							m := &s.Mice[i]
							old := m.Position
							for _, q := range a.Path {
								if !floor[q] {
									t.Fatal("step outside verified walkable floor", s.TurnNo, a.ID, q)
								}
								if outside(m.Position) && !outside(q) {
									t.Fatal("crossed back into the room", a)
								}
								m.Position = q
							}
							if ends[m.Position] {
								t.Fatal("shared landing", m.Position)
							}
							ends[m.Position] = true
							if outside(old) && !outside(m.Position) {
								t.Fatal("returned to room", a)
							}
							if !outside(old) && outside(m.Position) {
								m.ImmunityTurns = immunity
							} else {
								m.ImmunityTurns = max(0, m.ImmunityTurns-1)
							}
							if outside(m.Position) {
								count++
							}
							q := m.Position
							s.Moves = append(s.Moves, game.MoveResult{MouseID: m.ID, Position: &q, Completed: true, Steps: len(a.Path)})
						}
						if order == 0 {
							commands = append(commands, byID)
						} else if !reflect.DeepEqual(commands[tick], byID) {
							t.Fatalf("turn %d permuted commands: %v, want %v", s.TurnNo, byID, commands[tick])
						}
						if count == 7 {
							if order != 0 && tick+1 != len(commands) {
								t.Fatalf("permutation emptied room on tick %d instead of %d", tick+1, len(commands))
							}
							break
						}
						tracker.Remember(safe.Command)
						s.TurnNo++
					}
					if count != 7 {
						t.Fatalf("overstaying: %d/7 outside", count)
					}
				}
			})
		}
	}
}

func TestSevenScoutRolesByID(t *testing.T) {
	var want map[string]game.Goal
	var roles map[string]int
	var fallback map[string]game.Goal
	for order := 0; order < 3; order++ {
		w := ground(0, 0)
		w.Size = &[2]int{201, 151}
		w.Estimate.Center = p{160, 50}
		for i := 0; i < 7; i++ {
			w.Mice = append(w.Mice, m(fmt.Sprintf("m%d", i), 10, 47+i, 0))
		}
		if order == 1 {
			slices.Reverse(w.Mice)
		}
		if order == 2 {
			w.Mice = append(slices.Clone(w.Mice[4:]), w.Mice[:4]...)
		}
		for y := 30; y <= 70; y++ {
			for x := 9; x <= 11; x++ {
				w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
			}
		}
		for x := 11; x <= 90; x++ {
			for _, y := range []int{30, 70} {
				w.SetCell(p{x, y}, game.Cell{Kind: game.Floor})
			}
		}
		cfg := game.DefaultConfig()
		var pl Planner
		var d game.TickDecision
		for range 6 {
			d = pl.Decide(context.Background(), w, cfg)
			active := 0
			for _, r := range pl.routes {
				if r.wasScout && len(r.macroPath) != 0 {
					active++
				}
			}
			if active == 2 {
				break
			}
			w.TurnNo++
		}
		got := map[string]int{}
		for id, r := range pl.routes {
			if r.wasScout && len(r.macroPath) > 0 {
				got[id] = r.scoutSlot
			}
		}
		if len(got) != 2 {
			t.Fatalf("scouts %v, goals %v", got, d.Goals)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		f := pl.Decide(ctx, w, cfg)
		if order == 0 {
			want, roles, fallback = d.Goals, got, f.Goals
		} else if !maps.Equal(want, d.Goals) || !maps.Equal(roles, got) || !maps.Equal(fallback, f.Goals) {
			t.Fatal(got, d.Goals, f.Goals)
		}
	}
}

func TestSpawnImmunityKeepsEnvironmentalProtection(t *testing.T) {
	for _, initial := range []int{7, 8} {
		mouse := m("courier", 3, 3, 2)
		w := ground(11, 7, mouse)
		mid := p{4, 3}
		w.DashHits = map[p][4]int{mid: {1, 0, 0, 0}}
		d := dispatch{w: w, cfg: game.DefaultConfig(), ends: map[p]string{}}
		for turns := initial; turns >= 0; turns-- {
			mouse.ImmunityTurns = turns
			w.Mice[0] = mouse
			if (d.dashDamage(mouse, mid, game.Right) > 0) != (turns <= 1) {
				t.Fatal("dash transition", turns)
			}
			j := job{mouse: mouse}
			w.BallDangerHard[mid] = 1
			if d.safePath(&j, []p{mid}) {
				t.Fatal("ignored ball", turns)
			}
			delete(w.BallDangerHard, mid)
			w.TrapsKnown[mid] = game.Trap{Type: "hatch"}
			if d.safePath(&j, []p{mid}) {
				t.Fatal("ignored hatch", turns)
			}
			delete(w.TrapsKnown, mid)
			if !d.safePath(&j, []p{mid}) {
				t.Fatal("clean landing rejected", turns)
			}
		}
	}
}

func TestMacroYieldsToLocalField(t *testing.T) {
	for _, shortcut := range []bool{false, true} {
		t.Run(fmt.Sprintf("shortOpening=%t", shortcut), func(t *testing.T) {
			mouse := m("scout", 20, 50, 0)
			w := ground(0, 0, mouse)
			w.Size, w.Estimate.Center = &[2]int{101, 101}, p{72, 52}
			var path []p
			for y := 50; y >= 30; y-- {
				path = append(path, p{20, y})
			}
			for x := 21; x <= 50; x++ {
				path = append(path, p{x, 30})
			}
			for _, q := range path {
				w.SetCell(q, game.Cell{Kind: game.Floor})
			}
			if shortcut {
				for x := 21; x <= 27; x++ {
					w.SetCell(p{x, 50}, game.Cell{Kind: game.Floor})
				}
			}
			var pl Planner
			pl.syncRoutes(w)
			r := pl.routes[mouse.ID]
			r.macroPath, r.macroGoal, r.macroRem = path, path[len(path)-1], len(path)-1
			cfg := game.DefaultConfig()
			// The mouse stays put: the measured walking remainder does not shrink.
			ticks := 0
			for ticks < 5 {
				ticks++
				d := pl.Decide(context.Background(), w, cfg)
				if r.flatFallbacks != 0 {
					if r.flatFallbacks != 1 || len(r.macroPath) != 0 || d.Goals[mouse.ID].Mode == "macro scout" {
						t.Fatal("retained macro ownership after yielding", r.flatFallbacks, d.Goals)
					}
					break
				}
				w.LastAccepted = d.Command
				w.TurnNo++
			}
			if shortcut && ticks != 1 || !shortcut && ticks != 3 || r.flatFallbacks != 1 {
				t.Fatalf("fallbacks=%d after %d ticks, shortcut=%t", r.flatFallbacks, ticks, shortcut)
			}
			until := r.flatUntil
			if until <= w.TurnNo {
				t.Fatal("missing local planning interval")
			}
			for w.TurnNo++; w.TurnNo < until; w.TurnNo++ {
				d := pl.Decide(context.Background(), w, cfg)
				if r.flatFallbacks != 1 || len(r.macroPath) != 0 || d.Goals[mouse.ID].Mode == "macro scout" {
					t.Fatal("reacquired abandoned route during local planning interval", w.TurnNo, d.Goals)
				}
			}
		})
	}
}

func TestNextExpeditionCanExploreLocally(t *testing.T) {
	a, b := m("a", 10, 32, 0), m("b", 11, 32, 0)
	for _, tc := range []struct {
		completed, score int
		solo, wantMacro  bool
	}{{0, 0, false, true}, {1, 0, false, false}, {2, 0, false, true}, {1, 15, false, true}, {1, 0, true, true}} {
		w := ground(0, 0, a, b)
		w.Size, w.Estimate.Center = &[2]int{121, 65}, p{90, 33}
		w.Expedition.Completed, w.Expedition.Score = tc.completed, tc.score
		if tc.solo {
			w.Mice = w.Mice[:1]
		}
		for x := 9; x <= 39; x++ {
			w.SetCell(p{x, 32}, game.Cell{Kind: game.Floor})
		}
		var pl Planner
		d := pl.Decide(context.Background(), w, game.DefaultConfig())
		if active := pl.routes[a.ID].wasScout || !tc.solo && pl.routes[b.ID].wasScout; active != tc.wantMacro || d.Recall {
			t.Fatal(tc, active, d.Goals)
		}
	}
}

func TestMacroCycleNeedsNewWalkableFloor(t *testing.T) {
	a, b := p{20, 20}, p{20, 22}
	for _, kind := range []game.CellKind{game.Wall, game.Floor} {
		w := ground(0, 0, m("scout", a[0], a[1], 0))
		w.Size = &[2]int{51, 51}
		var pl Planner
		for i, end := range []p{a, b, a, b} {
			w.TurnNo, w.Mice[0].Position = 10+i, end
			if i == 2 {
				w.SetCell(p{21, 21}, game.Cell{Kind: kind})
			}
			pl.syncRoutes(w)
			pl.nav.sync(w, game.DefaultConfig())
			if i == 0 {
				r := pl.routes["scout"]
				r.macroPath, r.macroGoal = []p{a, b}, b
			}
		}
		r := pl.routes["scout"]
		if (r.flatFallbacks == 1) != (kind == game.Wall) || (len(r.macroPath) == 0) != (kind == game.Wall) {
			t.Fatal("wrong ownership after repeated endpoints", kind, r.flatFallbacks, r.macroPath)
		}
	}
}

func Test18542ConfirmedBagVisit(t *testing.T) {
	f, err := os.Open("../../testdata/bag_18542_t729_761.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	q := p{212, 284}
	var tr world.Tracker
	var pl Planner
	cfg := game.DefaultConfig()
	var checked []int
	for {
		var s game.Snapshot
		if err := decoder.Decode(&s); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		tr.Update(s, time.Unix(int64(s.TurnNo), 0), time.Time{}, cfg)
		w := &tr.World
		mouse := s.Mice[0]
		d := pl.Decide(context.Background(), w, cfg)
		if s.TurnNo != 730 && s.TurnNo != 744 && s.TurnNo != 761 {
			continue
		}
		checked = append(checked, s.TurnNo)
		if got := w.BagBlocked[mouse.ID][q]; got != "7/0/1/1/1/0" {
			t.Fatal(s.TurnNo, got)
		}
		du := dispatch{w: w, cfg: cfg}
		if s.TurnNo == 744 {
			if mouse.Position == q || mouse.Equipment.Cap != 1 {
				t.Fatal(mouse)
			}
			du.lootValue(mouse, q, 0)
			if w.BagBlocked[mouse.ID][q] != "7/0/1/1/1/0" {
				t.Fatal("remote valuation replaced visit")
			}
		}
		if s.TurnNo == 761 && (mouse.Equipment.Cap != 0 || du.lootValue(mouse, q, 0) != 0 || d.Goals[mouse.ID].Target == q || slices.Contains(d.Mice[0].Path, q)) {
			t.Fatal(mouse, d)
		}
	}
	if !slices.Equal(checked, []int{730, 744, 761}) {
		t.Fatal(checked)
	}
}

func Test18538ReturnForSpareCap(t *testing.T) {
	q := p{536, 711}
	for _, turn := range []int{39, 40, 41} {
		atRecordedTurn(t, "18538-1751b2_20261212T023012.800978000Z", turn, func(w *game.World, cfg game.Config) {
			i := slices.IndexFunc(w.Mice, func(m game.Mouse) bool { return m.ID == "28ee468e-9191-4ce2-a1d1-88611efea708" })
			if i < 0 {
				t.Fatal("missing mouse")
			}
			mouse := w.Mice[i]
			if turn != 40 {
				if mouse.Equipment.Cap != 1 || mouse.Position != q {
					t.Fatal(turn, mouse)
				}
				return
			}
			d := plan(t, w, cfg)
			path := d.Mice[i].Path
			if mouse.Equipment.Cap != 0 || len(path) == 0 || path[len(path)-1] != q {
				t.Fatal(mouse, path)
			}
		})
	}
}

func TestApproachPauseExpiresWithoutOverwritingVisit(t *testing.T) {
	mouse := m("shopper", 2, 2, 1)
	q := p{4, 2}
	w := ground(8, 7, mouse)
	w.Loot[q] = game.Loot{Bag: true, HiddenBag: true}
	old := mouse
	old.Equipment.Cap = 1
	w.BlockBag(old, q)
	r := routeState{inventory: game.Inventory{Pocket: mouse.Pocket}, lastBag: q, bagTarget: q, bagBest: 2}
	for turn := 4; turn <= 5; turn++ {
		w.TurnNo = turn
		r.bagTurn = turn - 1
		w.LastAccepted = game.Command{RoundID: w.RoundID, TurnNo: turn - 1, Mice: []game.MouseAction{{ID: mouse.ID}}}
		r.observeBag(w, mouse)
	}
	until := r.lootAttempts[q].deferUntil
	if until <= w.TurnNo || until > w.TurnNo+40 || w.BagBlocked[mouse.ID][q] != old.InventorySig() {
		t.Fatal(until, w.BagBlocked)
	}
	cfg := game.DefaultConfig()
	var pl Planner
	pl.syncRoutes(w)
	pl.routes[mouse.ID].lootAttempts = r.lootAttempts
	for turn := w.TurnNo + 1; turn <= until; turn++ {
		w.TurnNo = turn
		w.Loot[q] = game.Loot{Bag: true, HiddenBag: true, LastSeenTurn: turn}
		d := pl.Decide(context.Background(), w, cfg)
		claims := d.Goals[mouse.ID].Mode == "loot" && d.Goals[mouse.ID].Target == q
		if claims != (turn == until) || w.BagBlocked[mouse.ID][q] != old.InventorySig() {
			t.Fatal("approach pause or confirmed visit", turn, until, d.Goals)
		}
	}
}

func TestMaskedBagDetourConditions(t *testing.T) {
	q := p{5, 3}
	w := ground(8, 7)
	w.Loot[q] = game.Loot{Bag: true, HiddenBag: true}
	d := dispatch{w: w, cfg: game.DefaultConfig()}
	d.cfg.AvoidMaskedBagDetours = true
	for _, tc := range []struct {
		hp, coins, cap int
		detour, risky  bool
	}{{50, 2, 0, true, true}, {51, 2, 0, true, false}, {50, 1, 0, true, false},
		{50, 2, 1, true, false}, {50, 2, 0, false, false}} {
		mouse := m("courier", 3, 3, tc.coins)
		mouse.HP, mouse.Equipment.Cap = tc.hp, tc.cap
		if d.riskyBag(mouse, q, tc.detour) != tc.risky {
			t.Fatal(tc)
		}
	}
}

func BenchmarkFullTickSevenMice911(b *testing.B) {
	benchmarkSeven(b, 5, true, true, false, game.CombatOff, nil, sevenBase)
}
func BenchmarkFullTickSevenMice911Speed8(b *testing.B) {
	b.Run("Peloton-hybrid", func(b *testing.B) { benchmarkSeven(b, 8, true, true, false, game.CombatHybrid, nil, sevenPeloton) })
	b.Run("A3-hybrid", func(b *testing.B) { benchmarkSeven(b, 8, true, true, false, game.CombatHybrid, nil, sevenA3) })
	b.Run("V18-all-hybrid", func(b *testing.B) { benchmarkSeven(b, 8, true, true, false, game.CombatHybrid, nil, sevenAll) })
	for _, mode := range []string{game.CombatOff, game.CombatHybrid, game.CombatRingHunter} {
		b.Run(mode, func(b *testing.B) { benchmarkSeven(b, 8, true, true, false, mode, nil, sevenBase) })
	}
	// Keep actual personal visibility, equipment, cooldowns, directions and
	// walls from the 823 arena. Exercise them on the same changing 911 field.
	f, err := os.Open("../../logs/18561-68a7eb_20261212T110732.181663000Z.jsonl")
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	var live game.Snapshot
	for {
		var frame struct {
			Kind    string
			TurnNo  int
			RawResp json.RawMessage
		}
		if err := dec.Decode(&frame); err != nil {
			b.Fatal(err)
		}
		if frame.Kind == "arena" && frame.TurnNo == 710 {
			if err := json.Unmarshal(frame.RawResp, &live); err != nil {
				b.Fatal(err)
			}
			break
		}
	}
	if len(live.Mice) != 7 || len(live.Enemy) != 13 {
		b.Fatal("incomplete 18561 T710")
	}
	b.Run("18561-T710/A3-hybrid", func(b *testing.B) { benchmarkSeven(b, 8, true, false, false, game.CombatHybrid, &live, sevenA3) })
	b.Run("18561-T710/Peloton-hybrid", func(b *testing.B) { benchmarkSeven(b, 8, true, false, false, game.CombatHybrid, &live, sevenPeloton) })
	for _, mode := range []string{game.CombatHybrid, game.CombatRingHunter} {
		b.Run("18561-T710/"+mode, func(b *testing.B) { benchmarkSeven(b, 8, true, false, false, mode, &live, sevenBase) })
	}
}
func BenchmarkPlanSevenMice911(b *testing.B) {
	benchmarkSeven(b, 5, false, false, false, game.CombatOff, nil, sevenBase)
}
func BenchmarkChangingMapSevenMiceEnemies911(b *testing.B) {
	benchmarkSeven(b, 5, true, false, false, game.CombatOff, nil, sevenBase)
}
func BenchmarkPinchFallbackSevenMice911(b *testing.B) {
	benchmarkSeven(b, 5, false, false, true, game.CombatOff, nil, sevenBase)
}

type sevenVariant uint8

const (
	sevenBase sevenVariant = iota
	sevenAll
	sevenA3
	sevenPeloton
)

// Prime the tracker with historical corridors. Each timed turn supplies only
// the seven current views, revises topology and passes through the live stack.
func benchmarkSeven(b *testing.B, baseSpeed int, enemies, moving, pinch bool, mode string, recorded *game.Snapshot, variant sevenVariant) {
	starts := []p{{529, 891}, {96, 713}, {507, 16}, {894, 508}, {160, 126}, {111, 208}, {685, 769}}
	cfg := game.DefaultConfig()
	if baseSpeed == 8 {
		f := game.ConfigFile{Path: "../../configs/bot.json"}
		if err := f.Reload(); err != nil {
			b.Fatal(err)
		}
		cfg = f.Value
		cfg.CombatMode = mode
	}
	// Keep starts and visibility identical to the hybrid control.
	cfg.EnablePelotonFix = variant == sevenPeloton
	if variant == sevenA3 || variant == sevenPeloton {
		cfg.EnableBallPathSafe, cfg.EnableStuckSoloRecall, cfg.EnableRelay = false, false, false
		cfg.EnableRingRelay, cfg.EnableFogPocketFilter, cfg.EnableFastRimExit = false, variant == sevenA3, false
	}
	active := variant == sevenAll
	if active {
		cfg.EnableBallPathSafe, cfg.EnableStuckSoloRecall, cfg.EnableRelay = true, true, true
		cfg.EnableRingRelay, cfg.EnableFogPocketFilter, cfg.EnableFastRimExit = true, true, true
		// Start the three runners on the x%53 == 0 shaft. At x=18 the
		// best frontier is too far for a pair on the first timed tick.
		starts[0], starts[1], starts[2] = p{53, 451}, p{53, 454}, p{53, 457}
	}
	strikes := 0
	s := game.Snapshot{Size: &[2]int{911, 911}, RoundID: "bench-seven", TurnNo: 100}
	var visible []p
	for i, q := range starts {
		mouse := m(fmt.Sprintf("mouse%d", i), q[0], q[1], 1+i%2)
		mouse.Facing = game.Right
		if baseSpeed == 8 {
			mouse.Equipment.Boots = i % 2
		}
		mouse.Speed = baseSpeed + 2*mouse.Equipment.Boots
		if active && i < 3 {
			mouse.ImmunityTurns = 5
		}
		s.Mice = append(s.Mice, mouse)
		for dx := -6; dx <= 6; dx++ {
			for dy := -6; dy <= 6; dy++ {
				visible = append(visible, q.Add(p{dx, dy}))
			}
		}
		s.Coins = append(s.Coins, game.LootStack{q[0] + 2, q[1], 1})
		if enemies {
			enemy := m(fmt.Sprintf("enemy%d", i), q[0]+6, q[1]+1, 0)
			enemy.Speed, enemy.Equipment.Boots = mouse.Speed, mouse.Equipment.Boots
			if baseSpeed == 8 {
				enemy.Pocket.Cheese = (i / 2) % 2
				enemy.DashCooldown = 0
			}
			s.Enemy = append(s.Enemy, game.EnemyMouse{Mouse: enemy, TeamID: "rival", SeenBy: []string{mouse.ID}})
		}
	}
	if pinch {
		s.EvacuationCells = []p{{455, 455}}
		for y := 0; y < 911; y++ {
			if y != 455 {
				s.Walls = append(s.Walls, p{390, y})
			}
		}
	} else {
		for y := 0; y < 911; y++ {
			for x := 0; x < 911; x++ {
				dx, dy := x-455, y-455
				if dx*dx+dy*dy > 442*442 {
					continue
				}
				if y%49 < 2 || x%53 == 0 {
					s.Cells = append(s.Cells, p{x, y})
				} else if y%49 == 2 && x%19 < 12 {
					s.Walls = append(s.Walls, p{x, y})
				}
			}
		}
	}
	if recorded != nil {
		corridors, walls := s.Cells, s.Walls
		s = *recorded
		s.Size = &[2]int{911, 911}
		visible = s.Cells
		s.Cells = corridors
		s.Walls = append(walls, s.Walls...)
	}
	if active {
		for x := 18; x <= 255; x++ {
			for y := 451; y <= 457; y++ {
				s.Cells = append(s.Cells, p{x, y})
			}
		}
	}
	s.Cells = append(s.Cells, visible...)
	var tr world.Tracker
	var pl Planner
	now := time.Unix(1, 0)
	tr.UpdateTimed(s, now, time.Time{}, cfg, 10*time.Millisecond)
	for _, q := range starts {
		tr.World.TrapsKnown[q.Add(p{1, 2})] = game.Trap{Type: "hatch"}
	}
	pl.nav.sync(&tr.World, cfg)
	s.Cells = slices.Clone(visible)
	s.Walls = nil
	change := p{460, 460}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.TurnNo++
		s.Cells = s.Cells[:len(visible)]
		s.Walls = s.Walls[:0]
		if i%2 == 0 {
			s.Walls = append(s.Walls, change)
		} else {
			s.Cells = append(s.Cells, change)
		}
		if recorded == nil {
			for j := range s.Enemy {
				s.Enemy[j].Facing = game.Directions[(i+j)%4]
			}
		}
		if moving {
			for j, q := range starts {
				s.Mice[j].Position = q.Add(p{i % 3, 0})
			}
		}
		now = now.Add(1500 * time.Millisecond)
		tr.UpdateTimed(s, now, time.Time{}, cfg, 10*time.Millisecond)
		d := pl.Decide(context.Background(), &tr.World, cfg)
		clean, notes := rules.ValidateAndSanitize(&tr.World, d)
		if len(d.Mice) != 7 || len(notes) > 0 || pinch && !pl.nav.relaxedPinch {
			b.Fatal("incomplete or invalid tick", len(d.Mice), notes, pl.nav.relaxedPinch)
		}
		for _, a := range clean.Mice {
			if a.Target != "" {
				strikes++
			}
		}
		tr.Remember(clean.Command)
	}
	if pinch && pl.nav.continuations != uint64(b.N) {
		b.Fatalf("%d pinch continuations in %d ticks", pl.nav.continuations, b.N)
	}
	if active && pl.RelayStats().Direct == 0 {
		b.Fatal("no active relay")
	}
	if active {
		b.ReportMetric(float64(pl.RelayStats().Direct)/float64(b.N), "relays/op")
	}
	if mode != game.CombatOff && strikes == 0 {
		b.Fatal("no attack exercised")
	}
	b.ReportMetric(float64(strikes)/float64(b.N), "dashes/op")
	if mode != game.CombatRingHunter && pl.nav.gen != uint32(b.N) {
		b.Fatalf("expected one field per topology revision, got %d waves in %d ticks", pl.nav.gen, b.N)
	}
	b.ReportMetric(float64(pl.nav.waveVisits)/float64(b.N), "wave-cells/op")
}

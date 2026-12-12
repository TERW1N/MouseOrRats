package strategy

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/rules"
)

func huntPlan(t *testing.T, pl *Planner, w *game.World) game.TickDecision {
	t.Helper()
	d := pl.Decide(context.Background(), w, combatConfig(game.CombatRingHunter))
	if _, warnings := rules.ValidateAndSanitize(w, d); len(warnings) != 0 || d.Recall || len(d.Mice) != len(w.Mice) {
		t.Fatal(d, warnings)
	}
	return d
}

func TestHunterDirectionsStayWithTrip(t *testing.T) {
	var mice []game.Mouse
	for i := range 7 {
		mice = append(mice, m(fmt.Sprint(i), 137+i, 80, 0))
	}
	slices.Reverse(mice)
	w := huntingGround(mice...)
	var pl Planner
	for tick := range 3 {
		d := huntPlan(t, &pl, w)
		for i, a := range d.Mice {
			v := w.Mice[i]
			end := a.Landing(v.Position)
			cw := v.ID < "4" || tick == 2 && v.ID == "4"
			if a.ID != v.ID || cw != (end[1] > 80) || end[1] == 80 {
				t.Fatal(tick, v, a, d.Goals)
			}
		}
		if tick == 0 {
			w.Mice = w.Mice[:6]
		}
		if tick == 1 {
			w.Expedition.Number++
		}
		slices.Reverse(w.Mice)
		w.TurnNo++
	}
}

func TestHunterTopology(t *testing.T) {
	w := huntingGround(m("a", 140, 80, 0))
	w.Mice[0].HP = 75
	// A short wall blocks the tangent. Two more apparent gaps are unsafe
	// even while the traps cool down. The inside route is clear and known.
	for x := 139; x <= 154; x++ {
		w.Grid[p{x, 81}] = game.Cell{Kind: game.Wall}
	}
	w.TrapsKnown[p{138, 81}] = game.Trap{Type: "hatch", ActiveAgainTurn: w.TurnNo + 5}
	w.TrapsKnown[p{137, 81}] = game.Trap{Type: "teleport", ActiveAgainTurn: w.TurnNo + 5}
	w.BallDangerHard[p{136, 81}] = 1
	w.BallDangerSoft = map[p]bool{{135, 81}: true}
	w.OwnSafe = map[p]bool{{134, 81}: true}
	d := huntPlan(t, new(Planner), w)
	path := d.Mice[0].Path
	if !slices.Contains(path, p{134, 81}) || d.Goals["a"].Target[1] <= 81 {
		t.Fatal("ignored reachable corner", d)
	}
	for _, q := range path {
		if !w.DashCellSafe(w.Mice[0], q) {
			t.Fatal(q, path)
		}
	}
}

func TestHunterStallDetourAndReturn(t *testing.T) {
	w := huntingGround(m("a", 140, 80, 0))
	// The only way past this wall starts 17 cells inward. A radial wall
	// would disconnect it. With no progress the fourth plan must detour.
	for x := 124; x <= 160; x++ {
		w.Grid[p{x, 81}] = game.Cell{Kind: game.Wall}
	}
	var pl Planner
	for tick := range 4 {
		d := huntPlan(t, &pl, w)
		by := pl.routes["a"].patrol.bypassUntil > w.TurnNo
		if by != (tick == 3) {
			t.Fatal(tick, d, by)
		}
		if by {
			target := d.Goals["a"].Target
			depth := 80 - radial(target, p{80, 80})
			if depth <= 22 || depth > 55 || d.Mice[0].Landing(w.Mice[0].Position)[0] >= 140 {
				t.Fatal("no bypass", d)
			}
		}
		w.TurnNo++
	}
	w.Mice[0].Position = p{120, 87}
	d := huntPlan(t, &pl, w)
	end := d.Mice[0].Landing(w.Mice[0].Position)
	if pl.routes["a"].patrol.bypassUntil > w.TurnNo || radial(end, p{80, 80}) <= radial(w.Mice[0].Position, p{80, 80}) {
		t.Fatal("failed to return to ring", d)
	}
}

func TestHunterShadowInterceptAndSurvival(t *testing.T) {
	for _, immune := range []int{0, 1, 2, 3} {
		w := huntingGround(m("a", 136, 80, 0))
		victim := m("v", 144, 80, 0)
		victim.ImmunityTurns, victim.DashCooldown, victim.Facing = immune, 3, game.Right
		w.Enemy = []game.EnemyMouse{{Mouse: victim, SeenBy: []string{"ally"}}}
		w.Loot[p{136, 81}] = game.Loot{Equipment: game.Equipment{Boots: 1}}
		d := huntPlan(t, new(Planner), w)
		end := d.Mice[0].Landing(w.Mice[0].Position)
		dist := end.Dist(victim.Position)
		mode := d.Goals["a"].Mode
		if d.Mice[0].Target != "" || immune == 0 && (mode != "intercept" || dist > 4) ||
			(immune == 1 || immune == 2) && (mode != "shadow" || dist < 6 || dist > 10) ||
			immune == 3 && (mode == "intercept" || mode == "shadow") {
			t.Fatal(immune, d)
		}
		w.Mice[0].HP = 30
		w.Loot[p{136, 79}] = game.Loot{Pocket: game.Pocket{Cheese: 1}}
		d = huntPlan(t, new(Planner), w)
		if d.Goals["a"].Mode != "seek cheese" || d.Mice[0].Landing(w.Mice[0].Position) != (p{136, 79}) {
			t.Fatal(d)
		}
		w.Mice[0].HP, w.Mice[0].Pocket.Cheese = 75, 1
		w.DashHits = make(map[p][4]int)
		w.DashNextSoft = map[p]bool{{136, 80}: true}
		if a := huntPlan(t, new(Planner), w).Mice[0]; a.Heal != 1 || a.Target != "" {
			t.Fatal(a)
		}
	}
}

func TestHunterLootPriorityAndDetour(t *testing.T) {
	w := huntingGround(m("a", 140, 80, 0))
	prizes := []game.Loot{
		{Equipment: game.Equipment{Boots: 1}},
		{Equipment: game.Equipment{Armor: 1}},
		{Pocket: game.Pocket{Cheese: 1}},
		{Equipment: game.Equipment{Cap: 1}},
	}
	for i, v := range prizes {
		w.Loot[p{140, 84 - i}] = v
	}
	w.Loot[p{140, 85}] = game.Loot{Pocket: game.Pocket{Coins: 5}}
	// Moving four steps backwards entails eight extra steps.
	w.Loot[p{140, 76}] = game.Loot{Equipment: game.Equipment{Boots: 1}}
	for i := range prizes {
		d := huntPlan(t, new(Planner), w)
		want := p{140, 84 - i}
		if d.Goals["a"].Mode != "combat loot" || d.Mice[0].Landing(w.Mice[0].Position) != want {
			t.Fatal(i, d)
		}
		delete(w.Loot, want)
	}
	if d := huntPlan(t, new(Planner), w); d.Goals["a"].Mode != "patrol" {
		t.Fatal(d)
	}
}

func TestHunterRecoveryFromInside(t *testing.T) {
	w := huntingGround(m("a", 99, 80, 0))
	d := huntPlan(t, new(Planner), w)
	if d.Mice[0].Landing(w.Mice[0].Position)[0] <= 99 {
		t.Fatal("trapped inside R-55", d)
	}
}

// Follow actual first-turn prefixes, including the limiting gap at R-55.
func TestHunterCrossesWallBeyondLocalHorizon(t *testing.T) {
	for _, opening := range []int{132, 123, 115, 107, 105} {
		w := huntingGround(m("a", 140, 80, 0))
		for x := opening + 1; x <= 160; x++ {
			w.Grid[p{x, 81}] = game.Cell{Kind: game.Wall}
		}
		var pl Planner
		var land []p
		for i := 0; i < 20; i++ {
			d := huntPlan(t, &pl, w)
			a := d.Mice[0]
			end := a.Landing(w.Mice[0].Position)
			land = append(land, end)
			if end[1] > 81 && radial(end, p{80, 80}) >= 58 {
				break
			}
			w.Mice[0].Position = end
			w.LastAccepted = d.Command
			w.TurnNo++
		}
		last := land[len(land)-1]
		if last[1] <= 81 || radial(last, p{80, 80}) < 58 {
			t.Fatalf("gap x=%d: stalled or failed to return to the ring: %v", opening, land)
		}
	}
}

package strategy

import (
	"context"
	"slices"
	"testing"

	"datsescape/internal/game"
)

func TestScoutDefendsBeforeStrikeAndMovesAfterSurvivableHit(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		hp, cheese, armor, attackers int
		heal                         int
		face                         game.Dir
		move                         bool
	}{
		{"21 HP", 21, 0, 0, 1, 0, game.Left, false},
		{"armor spent on first attacker", 21, 0, 1, 2, 0, game.Left, false},
		{"heal before turn", 21, 1, 0, 1, 1, "", false},
		{"survive and move", 51, 1, 0, 1, 0, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mouse := m("scout", 3, 2, 0)
			mouse.HP, mouse.Pocket.Cheese, mouse.Equipment.Armor, mouse.Facing = tc.hp, tc.cheese, tc.armor, game.Right
			w := ground(31, 5, mouse)
			w.Size = &[2]int{31, 5}
			w.DashHits = map[p][4]int{mouse.Position: {0, tc.attackers, 0, 0}}
			w.DashDanger[mouse.Position] = true
			for _, fallback := range []bool{false, true} {
				ctx, cancel := context.WithCancel(context.Background())
				if fallback {
					cancel()
				}
				d := new(Planner).Decide(ctx, w, game.DefaultConfig())
				cancel()
				a := d.Mice[0]
				if a.Heal != tc.heal || a.Facing != tc.face || (len(a.Path) > 0) != tc.move ||
					tc.move && w.DashDanger[a.Path[len(a.Path)-1]] {
					t.Fatalf("fallback=%v action=%+v", fallback, a)
				}
			}
		})
	}
}

func TestDashLandingBeforeExactGoalTier(t *testing.T) {
	for _, coins := range []int{0, 1, 3} {
		mouse := m("scout", 3, 2, coins)
		mouse.Speed, mouse.HP, mouse.Facing = 1, 50, game.Left
		w := ground(19, 5, mouse)
		w.Size = &[2]int{19, 5}
		goal := p{4, 2}
		w.Loot[goal] = game.Loot{Pocket: game.Pocket{Coins: 1}, LastSeenTurn: w.TurnNo}
		w.DashHits = map[p][4]int{goal: {0, 1, 0, 0}}
		w.DashDanger[goal] = true
		cfg := game.DefaultConfig()
		var nav FlatNav
		nav.sync(w, cfg)
		nav.wave(context.Background(), w)
		d := dispatch{w: w, cfg: cfg, nav: &nav, bypass: new(localSearch)}
		j := job{mouse: mouse, search: d.bypass, target: goal, mode: "loot"}
		d.bypass.build(&nav, mouse, mouse.Speed, false, false)
		for _, hp := range []int{50, 100} {
			j.mouse.HP = hp
			e := d.choosePrefix(&j, 0, goal, true, false)
			if !e.valid || e.end == goal {
				t.Fatal("accepted exposed exact goal over adjacent safe floor", coins, hp, e)
			}
			w.Mice[0].HP = hp
			path := plan(t, w, cfg).Mice[0].Path
			if len(path) == 0 || path[len(path)-1] == goal {
				t.Fatal("loot assignment overrode a safe detour", coins, hp, path)
			}
		}
		path := d.fallback().Mice[0].Path
		if len(path) != 1 || w.DashDanger[path[0]] {
			t.Fatal("fallback", coins, path)
		}
		j.mouse.ImmunityTurns = 1
		if e := d.choosePrefix(&j, 0, goal, true, false); !e.valid || e.end == goal {
			t.Fatal("last turn of immunity exposed the landing", e)
		}
		j.mouse.ImmunityTurns = 2
		e := d.choosePrefix(&j, 0, goal, true, false)
		if !e.valid || e.end != goal || e.tier != -1 {
			t.Fatal("immune exact goal", e)
		}
	}
}

func TestHoldWhenEveryDashLandingIsLethal(t *testing.T) {
	mouse := m("scout", 0, 0, 0)
	mouse.Speed, mouse.HP, mouse.Facing = 1, 20, game.Right
	w := ground(2, 1, mouse)
	w.Size = &[2]int{2, 1}
	w.DashHits = map[p][4]int{{1, 0}: {0, 0, 0, 1}}
	w.DashDanger[p{1, 0}] = true
	w.Loot[p{1, 0}] = game.Loot{Pocket: game.Pocket{Coins: 1}, LastSeenTurn: w.TurnNo}
	cfg := game.DefaultConfig()
	d := dispatch{w: w, cfg: cfg}
	for _, action := range []game.MouseAction{plan(t, w, cfg).Mice[0], d.fallback().Mice[0]} {
		if len(action.Path) != 0 {
			t.Fatal("left safe floor for lethal landing", action)
		}
	}
}

func TestDashLandingUsesLastEdgeToSameCell(t *testing.T) {
	mouse := m("scout", 4, 4, 0)
	mouse.HP, mouse.Speed, mouse.Facing = 21, 2, game.Right
	w := ground(12, 12, mouse)
	w.Size = &[2]int{12, 12}
	goal := p{5, 3}
	w.DashHits = make(map[p][4]int)
	for q := range w.Grid {
		w.DashDanger[q] = true
		w.DashHits[q] = [4]int{2, 0, 0, 0}
	}
	w.DashHits[goal] = [4]int{0, 0, 1, 0}
	var nav FlatNav
	cfg := game.DefaultConfig()
	nav.sync(w, cfg)
	nav.wave(context.Background(), w)
	d := dispatch{w: w, cfg: cfg, nav: &nav, bypass: new(localSearch)}
	j := job{mouse: mouse, search: new(localSearch), target: goal, mode: "exit"}
	j.search.build(&nav, mouse, localRadius, false, false)
	want := []p{{5, 4}, goal}
	if path := d.gradient(&j, 0); !slices.Equal(path, want) {
		t.Fatal("prefix final facing", path)
	}
	if path := d.fallback().Mice[0].Path; !slices.Equal(path, want) {
		t.Fatal("fallback final facing", path)
	}
}

func TestScoutBreaksThroughDashCorridor(t *testing.T) {
	for _, coins := range []int{0, 1, 3} {
		mouse := m("scout", 2, 0, coins)
		mouse.HP, mouse.Speed = 50, 1
		w := ground(21, 1, mouse)
		w.Size = &[2]int{21, 1}
		w.DashHits = map[p][4]int{{1, 0}: {0, 0, 0, 1}, {3, 0}: {0, 0, 0, 1}}
		w.DashDanger[p{1, 0}], w.DashDanger[p{3, 0}] = true, true
		want := []p{{3, 0}} // east, facing the oncoming hit for 20 HP
		if path := plan(t, w, game.DefaultConfig()).Mice[0].Path; !slices.Equal(path, want) {
			t.Fatal("planner", coins, path)
		}
		d := dispatch{w: w, cfg: game.DefaultConfig()}
		if path := d.fallback().Mice[0].Path; !slices.Equal(path, want) {
			t.Fatal("fallback", coins, path)
		}
	}
}

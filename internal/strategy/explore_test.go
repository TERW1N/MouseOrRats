package strategy

import (
	"reflect"
	"slices"
	"testing"

	"datsescape/internal/game"
)

func TestV18SmallFogBoundaries(t *testing.T) {
	for _, tc := range []struct {
		size, offset int
		want         bool
	}{{1, 1, true}, {12, 1, true}, {13, 1, true}, {16, 1, true}, {17, 1, false}, {16, 10, false}} {
		w := ground(65, 15)
		for x := 0; x < tc.size; x++ {
			w.SetCell(p{26 + x, 7}, game.Cell{})
		}
		var n FlatNav
		n.sync(w, game.DefaultConfig())
		origin := p{26 - tc.offset, 7}
		if got := n.smallFog(n.index(p{26, 7}), origin); got != tc.want {
			t.Fatal(tc, got)
		}
		if tc.size == 16 && tc.want {
			if !n.pocketFrontier(n.index(p{25, 7}), origin) {
				t.Fatal("closed")
			}
			for y := 0; y <= 6; y++ {
				w.SetCell(p{25, y}, game.Cell{})
			}
			w.Size = &[2]int{65, 15}
			n.sync(w, game.DefaultConfig())
			if n.pocketFrontier(n.index(p{25, 7}), origin) {
				t.Fatal("also has open fog")
			}
		}
	}
}

func TestV18PocketAlternative(t *testing.T) {
	w := ground(100, 60, m("a", 10, 30, 0), m("b", 8, 30, 0))
	w.Mice[1].HP = 35
	for x := 23; x < 27; x++ {
		for y := 29; y < 33; y++ {
			w.SetCell(p{x, y}, game.Cell{})
		}
	}
	c := game.DefaultConfig()
	c.EnableMacroNav = false
	c.EnableFogPocketFilter = true
	// Keep the single productive approach eligible when there is no alternative.
	var pl Planner
	d := relayDecision(t, &pl, w, c)
	if g := d.Goals["a"]; g.Mode != "scout branch" || !pl.nav.pocketFrontier(pl.nav.index(g.Target), w.Mice[0].Position) {
		t.Fatal("lost fallback", g)
	}
	w.TurnNo++
	for y := 8; y <= 26; y++ {
		w.SetCell(p{18, y}, game.Cell{})
	}
	d = relayDecision(t, &pl, w, c)
	if g := d.Goals["a"]; g.Mode != "scout branch" || pl.nav.pocketFrontier(pl.nav.index(g.Target), w.Mice[0].Position) {
		t.Fatal("failed to recheck closed anchor", g)
	}
}

func TestV18FastRimExitOnlyWithoutContact(t *testing.T) {
	for _, tc := range []struct {
		name              string
		immunity, depth   int
		enemy, heal, fast bool
	}{
		{"low", 2, 18, false, false, false}, {"at 45", 3, 45, false, false, false}, {"inside", 6, 49, false, false, false},
		{"fast", 3, 18, false, false, true}, {"contact", 5, 18, true, false, false}, {"heal", 4, 18, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, c := relayFixture()
			w.Mice = w.Mice[:1]
			c.EnableRelay = false
			c.EnableMacroNav = true
			a := &w.Mice[0]
			a.ImmunityTurns = tc.immunity
			a.Position = p{tc.depth, 411}
			a.Facing = game.Right
			side := p{tc.depth, 410}
			w.Loot[side] = game.Loot{Bag: true, HiddenBag: true, LastSeenTurn: w.TurnNo}
			if tc.enemy {
				v := m("victim", tc.depth+6, 411, 0)
				v.HP = 20
				v.Facing = game.Right
				w.Enemy = []game.EnemyMouse{{Mouse: v, SeenBy: []string{a.ID}}}
			}
			if tc.heal {
				a.HP = 25
				a.Pocket.Cheese = 2
			}
			base := relayDecision(t, new(Planner), w, c)
			c.EnableFastRimExit = true
			fast := relayDecision(t, new(Planner), w, c)
			if !tc.fast && !reflect.DeepEqual(fast, base) {
				t.Fatal("out of scope", base, fast)
			}
			if tc.fast && (fast.Goals[a.ID].Mode != "rim exit" || slices.Contains(fast.Mice[0].Path, side) || fast.Mice[0].Landing(a.Position)[0] <= a.Position[0]) {
				t.Fatal("rim detour", base, fast)
			}
			if tc.enemy && fast.Mice[0].Target != "victim" {
				t.Fatal("lost kill", fast)
			}
			if tc.heal && fast.Mice[0].Heal != 2 {
				t.Fatal("lost heal", fast)
			}
		})
	}
}

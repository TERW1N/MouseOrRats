package sim

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

func Test18529T150WideSpawn(t *testing.T) {
	f, err := os.Open("../../logs/18529-a773f4_20261211T230732.313887000Z.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var birth, next game.Snapshot
	err = record.Read(f, func(e record.Entry) error {
		if e.Kind != "arena" || !e.OK() {
			return nil
		}
		switch e.TurnNo {
		case 150:
			return json.Unmarshal(e.RawResp, &birth)
		case 151:
			if err := json.Unmarshal(e.RawResp, &next); err != nil {
				return err
			}
			return io.EOF
		}
		return nil
	})
	if !errors.Is(err, io.EOF) || len(birth.Mice) != 5 || len(next.Mice) != 5 {
		t.Fatal("missing recorded squad", err)
	}
	a := newArena(birth.MapSize()[0])
	for _, q := range birth.Cells {
		a.carve(q)
	}
	e := newEngine(a, 42, 900, []string{"our-0"}, 1, DefaultRules())
	e.roundID, e.turn = birth.RoundID, birth.TurnNo
	starts := make(map[point]bool)
	for i, m := range birth.Mice {
		q := m.Position
		if q[0] < 693 || q[0] > 697 || q[1] != 133 || starts[q] {
			t.Fatal("T150 start", q)
		}
		starts[q] = true
		a.group[a.index(q)] = 1
		u := mouse(e, i, q, m.Facing)
		delete(e.ids, u.ID)
		u.Mouse, e.ids[m.ID] = m, i
	}
	e.teams[0].start = e.turn
	b := &bot{cfg: boardConfig(game.DefaultConfig(), a.size)}
	b.tracker.Update(game.Snapshot{RoundID: birth.RoundID, TurnNo: 149, Size: birth.Size}, virtualTime(149), virtualTime(901), b.cfg)
	d, notes, _ := b.decide(context.Background(), e, 0, birth)
	if len(notes) != 0 || len(d.Mice) != 5 {
		t.Fatal("T150 command", d, notes)
	}
	e.Step([]game.Command{d.Command})
	// Only cells certified exterior by the next live frame are successes.
	// The planner saw T150 alone. IDs may exchange equally safe landings.
	outside := make(map[point]bool)
	for _, m := range next.Mice {
		if m.HP != 100 || m.ImmunityTurns == 0 {
			t.Fatal("invalid T151 oracle", m)
		}
		outside[m.Position] = true
	}
	for _, u := range e.units {
		if !outside[u.Position] || !u.live || u.HP != 100 || u.ImmunityTurns == 0 {
			t.Fatal("failed to exit", u, d)
		}
		delete(outside, u.Position)
	}
	if e.teams[0].Invalid != 0 || len(outside) != 0 {
		t.Fatal("invalid or duplicated landing")
	}
	b.tracker.Update(next, virtualTime(151), virtualTime(901), b.cfg)
	for _, m := range next.Mice {
		if b.tracker.World.MouseSpawn[m.ID] != game.SpawnOutside ||
			b.tracker.World.StepsFor(m).CanStep(point{692, 133}, point{693, 133}, false) {
			t.Fatal("T151 allowed reentry", m.ID)
		}
	}
	t.Log("T150 → T151: 5/5 exterior landings, one move, 100 HP each")
}

func rimEncounter(dir, coins, hp int) (*Engine, *unit, *unit) {
	start := point{48, 411}
	facing := game.Directions[dir]
	delta, side := facing.Delta(), game.Directions[(dir+1)%4].Delta()
	a := newArena(823)
	for y := -9; y <= 9; y++ {
		for x := -9; x <= 9; x++ {
			a.carve(start.Add(point{x, y}))
		}
	}
	e := newEngine(a, 42, 900, []string{"scouts", "hunter"}, 1, DefaultRules())
	e.turn = 383
	scout := mouse(e, 0, start, facing)
	scout.HP, scout.Pocket.Coins = hp, coins
	hunter := mouse(e, squad, start.Sub(delta).Sub(delta), facing)
	// The spotter shares sight of the hunter behind the scout.
	mouse(e, 1, start.Add(side).Add(side), game.Directions[(dir+2)%4])
	return e, scout, hunter
}

func TestRimHunterAttacksEmptyAndOneCoinScouts(t *testing.T) {
	var trials, oldLosses, losses, stuck int
	for dir, facing := range game.Directions {
		for _, coins := range []int{0, 1} {
			for _, hp := range []int{21, 50, 55, 75} {
				trials++
				e, scout, hunter := rimEncounter(dir, coins, hp)
				start := scout.Position
				strike := attack(hunter, scout, start.Sub(facing.Delta()))
				// With no cheese and <2 coins V1.2.4 had no pre-strike
				// defense. All ordinary paths take the same rear hit.
				step(e, move(scout, start.Add(facing.Delta())), strike)
				oldLosses += e.teams[0].Losses.Enemy

				e, scout, hunter = rimEncounter(dir, coins, hp)
				b := &bot{cfg: boardConfig(game.DefaultConfig(), e.board.size)}
				s := e.Snapshot(0)
				if len(s.Enemy) != 1 {
					t.Fatal("hunter invisible", s.Enemy)
				}
				d, notes, _ := b.decide(context.Background(), e, 0, s)
				if len(notes) != 0 {
					t.Fatal(notes)
				}
				step(e, append(d.Mice, strike)...)
				losses += e.teams[0].Losses.Enemy
				if !scout.live {
					continue
				}
				wantHP := hp - 50
				if hp <= 50 {
					wantHP = hp - 20
				}
				if hunter.DashCooldown != 3 || scout.HP != wantHP || e.teams[1].Invalid != 0 {
					t.Fatal("strike not resolved", facing, hp, *scout, *hunter)
				}
				if hp > 50 && scout.Position == start {
					stuck++
				}
				after := scout.Position
				d, notes, _ = b.decide(context.Background(), e, 0, e.Snapshot(0))
				if len(notes) != 0 {
					t.Fatal(notes)
				}
				step(e, d.Mice...)
				if scout.Position == after {
					stuck++
				}
				if e.teams[0].Invalid != 0 {
					t.Fatal("invalid scout command")
				}
			}
		}
	}
	t.Logf("%d paired encounters, control losses %d, defended losses %d, missed retreats %d", trials, oldLosses, losses, stuck)
	if oldLosses != trials/2 || losses != 0 || stuck != 0 {
		t.Fail()
	}
}

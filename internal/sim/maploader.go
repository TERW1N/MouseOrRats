package sim

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"

	"datsescape/internal/api"
	"datsescape/internal/game"
	"datsescape/internal/record"
)

type observed struct {
	open  bool
	loose game.Inventory
	bags  []game.LootBag
}

// Overlay is immutable after loading and may be shared by tournament workers.
// Keep an ordered coordinate index so applying observations never depends on map order.
type Overlay struct {
	cells         map[point]observed
	order         []point
	traps         map[point]string
	trapOrder     []point
	ballFrames    [][]game.VisibleTrap
	anchorSize    int
	anchorVisible map[point]bool // nil for legacy, otherwise the exact anchor sighting
}

func (o *Overlay) known(p point) bool {
	if o == nil {
		return false
	}
	_, ok := o.cells[p]
	return ok
}
func (o *Overlay) set(p point, c observed) {
	if !o.known(p) {
		o.order = append(o.order, p)
	}
	o.cells[p] = c
}
func (o *Overlay) trap(p point, kind string) {
	if kind != "hatch" && kind != "teleport" {
		return
	}
	if _, ok := o.traps[p]; !ok {
		o.trapOrder = append(o.trapOrder, p)
	}
	o.traps[p] = kind
}

var logTrap = regexp.MustCompile(`(teleported|fell into a hatch at)\s+\[\s*(-?\d+)[,\s]+(-?\d+)\s*\]`)

func ReadOverlay(in io.Reader) (*Overlay, error) {
	o := &Overlay{cells: make(map[point]observed), traps: make(map[point]string)}
	round := ""
	err := record.Read(in, func(e record.Entry) error {
		if !e.OK() {
			return nil
		}
		switch e.Kind {
		case "arena":
			var s game.Snapshot
			if err := json.Unmarshal(e.RawResp, &s); err != nil {
				return err
			}
			if s.RoundID == "" {
				return fmt.Errorf("arena without roundId")
			}
			if round != "" && round != s.RoundID {
				return fmt.Errorf("hybrid map contains multiple rounds")
			}
			round = s.RoundID
			o.observeArena(s)
		case "logs":
			var logs []api.LogMessage
			if err := json.Unmarshal(e.RawResp, &logs); err != nil {
				return err
			}
			for _, l := range logs {
				m := logTrap.FindStringSubmatch(l.Message)
				if m == nil {
					continue
				}
				x, err := strconv.Atoi(m[2])
				if err != nil {
					return err
				}
				y, err := strconv.Atoi(m[3])
				if err != nil {
					return err
				}
				kind := "hatch"
				if m[1] == "teleported" {
					kind = "teleport"
				}
				o.trap(point{x, y}, kind)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if round == "" {
		return nil, fmt.Errorf("no successful arena frames")
	}
	slices.SortFunc(o.order, comparePoint)
	slices.SortFunc(o.trapOrder, comparePoint)
	return o, nil
}

func (o *Overlay) observeArena(s game.Snapshot) {
	for _, p := range s.Walls {
		o.set(p, observed{})
	}
	fresh := make(map[point]bool, len(s.Cells))
	floor := func(p point) observed {
		if !fresh[p] {
			fresh[p] = true
			o.set(p, observed{open: true})
		}
		return o.cells[p]
	}
	for _, p := range s.Cells {
		floor(p)
	}
	for _, p := range s.EvacuationCells {
		floor(p)
	}
	for _, m := range s.Mice {
		floor(m.Position)
	}
	for _, kind := range []struct {
		k  string
		ps []game.LootStack
	}{{"coins", s.Coins}, {"cheese", s.Cheese}} {
		for _, v := range kind.ps {
			p := point{v[0], v[1]}
			c := floor(p)
			if kind.k == "coins" {
				c.loose.Coins += v[2]
			} else {
				c.loose.Cheese += v[2]
			}
			o.set(p, c)
		}
	}
	for slot, ps := range [][]point{s.Boots, s.Belts, s.Armors, s.Caps} {
		for _, p := range ps {
			c := floor(p)
			slots := [4]*int{&c.loose.Boots, &c.loose.Belt, &c.loose.Armor, &c.loose.Cap}
			*slots[slot]++
			o.set(p, c)
		}
	}
	for _, b := range s.Bags {
		p := b.Position
		c := floor(p)
		c.bags = append(c.bags, b)
		o.set(p, c)
	}
	for _, t := range s.TrapEvents {
		o.trap(t.Position, t.Type)
	}
	var balls []game.VisibleTrap
	for _, t := range s.Traps {
		if t.Type == "ball" {
			floor(t.Position)
			balls = append(balls, t)
		} else {
			o.trap(t.Position, t.Type)
		}
	}
	if len(balls) > 0 {
		o.ballFrames = append(o.ballFrames, balls)
	}
}

func comparePoint(a, b point) int {
	if a[1] != b[1] {
		return a[1] - b[1]
	}
	return a[0] - b[0]
}
func (o *Overlay) applyGeometry(a *arena) error {
	if o == nil {
		return nil
	}
	if o.anchorSize != 0 && o.anchorSize != a.size {
		return fmt.Errorf("simulator diameter %d does not match anchor board size %d", a.size, o.anchorSize)
	}
	for _, p := range o.order {
		c := o.cells[p]
		if !a.inside(p) {
			if c.open {
				return fmt.Errorf("observed floor %v outside diameter %d", p, a.size)
			}
			continue
		}
		if !c.open && a.exit(p) {
			return fmt.Errorf("observed wall %v inside exit", p)
		}
		a.floor[a.index(p)] = c.open
	}
	for _, p := range o.trapOrder {
		if !a.inside(p) {
			return fmt.Errorf("observed trap %v outside arena", p)
		}
		if !o.known(p) {
			a.carve(p)
		}
	}
	return nil
}
func (o *Overlay) applyItems(a *arena, r *rand.Rand) {
	if o == nil {
		return
	}
	for _, p := range o.order {
		if o.anchorVisible != nil && !o.anchorVisible[p] {
			continue
		}
		c := o.cells[p]
		delete(a.loose, p)
		delete(a.bags, p)
		if c.loose != (game.Inventory{}) {
			a.loose[p] = c.loose
		}
		for _, b := range c.bags {
			bagItem := bag{owner: -1, Inventory: game.Inventory{Pocket: game.Pocket{Coins: b.Coins, Cheese: b.Cheese}, Equipment: game.Equipment{Boots: b.Boots, Belt: b.Belt, Armor: b.Armor}}}
			if o.anchorVisible != nil || a.finals {
				bagItem.Cap = b.Cap
				if !a.finals && bagItem.Inventory != (game.Inventory{}) {
					// The recording's own perspective maps to our-0.
					// Disclose proven contents only to that synthetic team.
					bagItem.owner = 0
				}
			}
			// Preserve the fact a bag was visible, but not masked contents.
			// Only non-anchor overlays in legacy profiles randomize them.
			if !a.finals && bagItem.Inventory == (game.Inventory{}) && o.anchorVisible == nil {
				bagItem = gearBag(r)
			}
			a.bags[p] = append(a.bags[p], bagItem)
		}
	}
	for _, p := range o.trapOrder {
		if a.open(p) {
			a.traps[p] = game.Trap{Type: o.traps[p]}
		}
	}
	o.applyBalls(a)
}

// All sightings along the same uninterrupted line of travel can belong to a
// single ball. Keep the latest group actually seen together in each lane.
type lane struct {
	start    point
	vertical bool
}

func ballLane(a *arena, p point, dir game.Dir) lane {
	vertical := dir == game.Up || dir == game.Down
	d := point{-1, 0}
	if vertical {
		d = point{0, -1}
	}
	for a.open(p.Add(d)) {
		p = p.Add(d)
	}
	return lane{p, vertical}
}
func (o *Overlay) applyBalls(a *arena) {
	if o.anchorVisible != nil {
		a.balls = slices.DeleteFunc(a.balls, func(b ball) bool {
			return o.anchorVisible[b.pos]
		})
		for _, frame := range o.ballFrames {
			for _, b := range frame {
				if a.open(b.Position) && b.Facing.Delta() != (point{}) {
					again := 0
					if !b.Active {
						again = 2 // observed inactive; exact counter is unavailable
					}
					a.balls = append(a.balls, ball{b.Position, b.Facing, again})
				}
			}
		}
		return
	}
	latest := make(map[lane][]game.VisibleTrap)
	var order []lane
	for _, frame := range o.ballFrames {
		fresh := make(map[lane]bool)
		for _, b := range frame {
			if !a.open(b.Position) {
				continue
			}
			k := ballLane(a, b.Position, b.Facing)
			if !fresh[k] {
				if _, ok := latest[k]; !ok {
					order = append(order, k)
				}
				latest[k] = latest[k][:0]
				fresh[k] = true
			}
			latest[k] = append(latest[k], b)
		}
	}
	a.balls = slices.DeleteFunc(a.balls, func(b ball) bool {
		if o.known(b.pos) {
			return true
		}
		_, observedLane := latest[ballLane(a, b.pos, b.facing)]
		return observedLane
	})
	for _, k := range order {
		for _, b := range latest[k] {
			again := 0
			if !b.Active {
				again = 2
			}
			a.balls = append(a.balls, ball{b.Position, b.Facing, again})
		}
	}
}

func (o *Overlay) nearHazard(mid point, roomCell func(int, int) point) bool {
	if o == nil {
		return false
	}
	near := func(p point) bool {
		if sq(mid.Sub(p)) > 22*22 {
			return false
		}
		for depth := -1; depth <= 0; depth++ {
			for lane := -1; lane <= 1; lane++ {
				if sq(roomCell(depth, lane).Sub(p)) <= 19*19 {
					return true
				}
			}
		}
		return false
	}
	for _, p := range o.trapOrder {
		if near(p) {
			return true
		}
	}
	for _, frame := range o.ballFrames {
		for _, b := range frame {
			if near(b.Position) {
				return true
			}
		}
	}
	return false
}

// An observed wall may separate a generated corridor from the exit. Repair
// only undiscovered cells, preserving the sealed sides of every spawn room.
// Rivals receive a single final distance field after these repairs.
func (o *Overlay) connectRooms(a *arena) error {
	reached := make([]bool, len(a.floor))
	queue := make([]int, 0, len(a.floor)/2)
	flood := func(start point) {
		i := a.index(start)
		reached[i] = true
		queue = append(queue[:0], i)
		for h := 0; h < len(queue); h++ {
			p := a.pos(queue[h])
			for _, d := range game.Directions {
				q := p.Add(d.Delta())
				if !a.open(q) {
					continue
				}
				j := a.index(q)
				if !reached[j] {
					reached[j] = true
					queue = append(queue, j)
				}
			}
		}
	}
	flood(a.center)
	var locked []bool
	var parent []int32
	for _, r := range a.rooms {
		start := a.index(r.door)
		if reached[start] {
			continue
		}
		if locked == nil {
			locked = make([]bool, len(a.floor))
			parent = make([]int32, len(a.floor))
			for _, room := range a.rooms {
				for _, p := range room.spawnCells() {
					for _, d := range game.Directions {
						q := p.Add(d.Delta())
						if !a.open(q) {
							locked[a.index(q)] = true
						}
					}
				}
			}
		}
		clear(parent)
		parent[start] = -1
		queue = append(queue[:0], start)
		join := -1
		for h := 0; h < len(queue) && join < 0; h++ {
			i := queue[h]
			for _, d := range game.Directions {
				q := a.pos(i).Add(d.Delta())
				if !a.inside(q) {
					continue
				}
				j := a.index(q)
				if parent[j] != 0 || !a.floor[j] && (locked[j] || o.known(q)) {
					continue
				}
				parent[j] = int32(i + 1)
				if reached[j] {
					join = j
					break
				}
				queue = append(queue, j)
			}
		}
		if join < 0 {
			return fmt.Errorf("observed walls enclose spawn at %v", r.door)
		}
		for i := join; i != start; i = int(parent[i]) - 1 {
			a.floor[i] = true
		}
		flood(r.door)
	}
	return nil
}

package game

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

// Point uses the server's [x,y] representation and is comparable as a map key.
type Point [2]int

func (p *Point) UnmarshalJSON(b []byte) error {
	var pair []int
	if err := json.Unmarshal(b, &pair); err != nil {
		return err
	}
	if len(pair) != 2 {
		return errors.New("point must contain two coordinates")
	}
	*p = Point(pair)
	return nil
}

func (p Point) Add(q Point) Point { return Point{p[0] + q[0], p[1] + q[1]} }
func (p Point) Sub(q Point) Point { return Point{p[0] - q[0], p[1] - q[1]} }
func (p Point) Dist(q Point) int {
	d := p.Sub(q)
	return max(d[0], -d[0]) + max(d[1], -d[1])
}
func (p Point) Less(q Point) bool { return p[0] < q[0] || p[0] == q[0] && p[1] < q[1] }

type Dir string

const (
	Up    Dir = "up"
	Down  Dir = "down"
	Left  Dir = "left"
	Right Dir = "right"
)

var Directions = [...]Dir{Up, Right, Down, Left}

func (d Dir) Delta() Point {
	switch d {
	case Up:
		return Point{0, -1}
	case Down:
		return Point{0, 1}
	case Left:
		return Point{-1, 0}
	case Right:
		return Point{1, 0}
	}
	return Point{}
}

type Equipment struct {
	Boots int `json:"boots"`
	Belt  int `json:"belt"`
	Armor int `json:"armor"`
	Cap   int `json:"cap"`
}
type Pocket struct {
	Cheese int `json:"cheese"`
	Coins  int `json:"coins"`
}
type Mouse struct {
	ID            string    `json:"id"`
	Position      Point     `json:"position"`
	Facing        Dir       `json:"facing"`
	HP            int       `json:"hp"`
	Speed         int       `json:"speed"`
	ImmunityTurns int       `json:"immunityTurns"`
	DashCooldown  int       `json:"dashCooldown"`
	Pocket        Pocket    `json:"pocket"`
	Equipment     Equipment `json:"equipment"`
}

func (m Mouse) InventorySig() string {
	return fmt.Sprintf("%d/%d/%d/%d/%d/%d", m.Pocket.Coins, m.Pocket.Cheese,
		m.Equipment.Boots, m.Equipment.Belt, m.Equipment.Armor, m.Equipment.Cap)
}

const BallSpeed = 6

type EnemyMouse struct {
	Mouse
	TeamID string   `json:"teamId"`
	SeenBy []string `json:"seenBy"`
	Walked []Point  `json:"walked,omitempty"`
}
type LootBag struct {
	Position Point `json:"position"`
	Coins    int   `json:"coins"`
	Cheese   int   `json:"cheese"`
	Armor    int   `json:"armor"`
	Belt     int   `json:"belt"`
	Boots    int   `json:"boots"`
	Cap      int   `json:"cap"`
}
type MoveResult struct {
	MouseID   string `json:"mouseId"`
	Action    string `json:"action"`
	Alive     *bool  `json:"alive,omitempty"`
	Completed bool   `json:"completed"`
	Position  *Point `json:"position,omitempty"`
	Facing    Dir    `json:"facing"`
	Reason    string `json:"reason"`
	Requested int    `json:"requested"`
	Steps     int    `json:"steps"`
}
type TrapEvent struct {
	MouseID  string `json:"mouseId"`
	Position Point  `json:"position"`
	Type     string `json:"type"`
}
type VisibleTrap struct {
	Position Point  `json:"position"`
	Facing   Dir    `json:"facing"`
	Type     string `json:"type"`
	Active   bool   `json:"active"`
}

// Live arenas omit "active" on active rolling balls (only active:false is explicit).
func (t *VisibleTrap) UnmarshalJSON(b []byte) error {
	var raw struct {
		Position Point  `json:"position"`
		Facing   Dir    `json:"facing"`
		Type     string `json:"type"`
		Active   *bool  `json:"active"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	t.Position, t.Facing, t.Type = raw.Position, raw.Facing, raw.Type
	t.Active = raw.Active == nil || *raw.Active
	return nil
}

// LootStack keeps wire order [x,y,amount]. Older arenas omit the amount.
type LootStack [3]int

func (s *LootStack) UnmarshalJSON(b []byte) error {
	var values []*int
	if err := json.Unmarshal(b, &values); err != nil {
		return err
	}
	if len(values) != 2 && len(values) != 3 {
		return errors.New("loot stack must contain two coordinates and an optional amount")
	}
	for _, value := range values {
		if value == nil {
			return errors.New("loot stack entries must be integers")
		}
	}
	stack := LootStack{*values[0], *values[1], 1}
	if len(values) == 3 {
		stack[2] = max(1, *values[2])
	}
	*s = stack
	return nil
}

type Snapshot struct {
	Size            *[2]int       `json:"size,omitempty"`
	RoundID         string        `json:"roundId"`
	TurnNo          int           `json:"turnNo"`
	NextTurnIn      float64       `json:"nextTurnIn"`
	Mice            []Mouse       `json:"mice"`
	Enemy           []EnemyMouse  `json:"enemy"`
	Walls           []Point       `json:"walls"`
	Cells           []Point       `json:"cells"`
	EvacuationCells []Point       `json:"evacuationCells,omitempty"`
	Coins           []LootStack   `json:"coins"`
	Cheese          []LootStack   `json:"cheese"`
	Boots           []Point       `json:"boots"`
	Belts           []Point       `json:"belts"`
	Armors          []Point       `json:"armors"`
	Caps            []Point       `json:"caps"`
	Bags            []LootBag     `json:"bags"`
	Moves           []MoveResult  `json:"moves"`
	TrapEvents      []TrapEvent   `json:"trapEvents"`
	Traps           []VisibleTrap `json:"traps"`
}

func (s *Snapshot) MapSize() [2]int {
	if s.Size != nil && s.Size[0] > 0 && s.Size[1] > 0 {
		return *s.Size
	}
	return [2]int{}
}

func (s *Snapshot) InBounds(p Point) bool {
	size := s.MapSize()
	return size == [2]int{} || uint(p[0]) < uint(size[0]) && uint(p[1]) < uint(size[1])
}

type MouseAction struct {
	ID     string   `json:"id"`
	Path   []Point  `json:"path,omitempty"`
	Facing Dir      `json:"facing,omitempty"`
	Heal   int      `json:"heal,omitempty"`
	Target string   `json:"target,omitempty"`
	Boost  bool     `json:"boost,omitempty"`
	Equip  []string `json:"equip,omitempty"`
}
type Command struct {
	RoundID string        `json:"roundId"`
	TurnNo  int           `json:"turnNo"`
	Mice    []MouseAction `json:"mice"`
	Recall  bool          `json:"recall,omitempty"`
}
type Goal struct {
	Mode   string `json:"mode"`
	Target Point  `json:"target"`
}
type TickDecision struct {
	Command
	Goals map[string]Goal `json:"-"`
}
type Planner interface {
	Decide(context.Context, *World, Config) TickDecision
}

type CellKind uint8

const (
	Unknown CellKind = iota
	Floor
	Wall
	Spawn
	ExitCandidate
	ExitConfirmed
)

type Cell struct {
	Kind         CellKind
	LastSeenTurn int
	SpawnGroup   int
}
type Grid map[Point]Cell

// The server permits movement within the starting room, then only outward.
func (g Grid) CanStep(from, to Point) bool {
	cell := g[to]
	if cell.Kind == Wall {
		return false
	}
	if cell.Kind != Spawn {
		return true
	}
	start := g[from]
	return start.Kind == Spawn && start.SpawnGroup == cell.SpawnGroup
}

type Inventory struct {
	Pocket
	Equipment
}
type Loot struct {
	Pocket
	Equipment
	Bag          bool
	HiddenBag    bool       // At least one bag at this position has masked contents.
	Loose        *Inventory // Ground items on a cell that also contains bags.
	LastSeenTurn int
}
type Trap struct {
	Type            string
	ActiveAgainTurn int
}

type TrackedBall struct {
	Position, AltPos          Point
	Facing, AltFacing         Dir
	Active                    bool
	LastSeenTurn, TTL, AltTTL int
}
type Estimate struct {
	Valid  bool    `json:"valid"`
	Center Point   `json:"center"`
	Radius float64 `json:"radius"`
	Method string  `json:"method"`
}
type Expedition struct {
	Number                int     `json:"number"`
	StartTurn             int     `json:"startTurn"`
	StartMice             int     `json:"startMice"`
	Losses                int     `json:"losses"`
	Evacuated             int     `json:"evacuated"`
	PendingDisappearances int     `json:"pendingDisappearances"`
	DeliveredCoins        int     `json:"deliveredCoins"`
	Score                 int     `json:"score"`
	Completed             int     `json:"completed"`
	AverageTurns          float64 `json:"averageTurns"`
	Rate                  float64 `json:"pointsPerTurn"`
	NetPer100             float64 `json:"netPer100"`
}
type World struct {
	Snapshot
	MouseSpawn         map[string]SpawnState
	MouseSpawnGroup    map[string]int
	MouseSpawnStart    map[string]Point
	LastAccepted       Command // Sanitized, accepted by the server. Check round and turn before use.
	NewLoot            []Point // Newly observed or replenished piles in this arena.
	Grid               Grid
	GridVersion        uint64
	DirtyCells         []Point
	Loot               map[Point]Loot
	BagBlocked         map[string]map[Point]string
	TrapsKnown         map[Point]Trap
	TempTrapCaution    map[Point]int // Last ambiguous firing, in executed turns.
	SpawnDoors         map[Point]Dir // Observed outward crossings with newly granted immunity.
	TrackedBalls       []TrackedBall
	BallDangerHard     map[Point]int   // Confirmed passages plus stationary parking hazards.
	BallParking        map[Point]int   // Visible inactive balls, hazardous only at a landing.
	BallPasses         map[Point][]int // IDs of distinct straight legs crossing a cell.
	OwnSafe, EnemySafe map[Point]bool
	BallTrapFree       map[Point]bool // Visible, known sweep. Does not confer protection from the ball.
	BallDangerSoft     map[Point]bool
	NextBallSweep      map[Point]bool // Known part of the next turn's sweep from an observed ball.
	DashNextSoft       map[Point]bool // Opponent can dash after its current cooldown expires.
	DashDanger         map[Point]bool
	DashHits           map[Point][4]int // Number of distinct attackers by strike direction (Directions order).
	Visits             map[Point]int    // Turns on which a mouse actually ended on the cell.
	Estimate           Estimate
	Candidates         []Point
	Confirmed          []Point
	Expedition         Expedition
	ObservedAt         time.Time
	RoundEndAt         time.Time
	TurnDuration       time.Duration
}

// SetCell journals topology changes. Refreshing visibility alone leaves the
// navigation revision untouched. FlatNav consumes the journal after syncing.
func (w *World) SetCell(p Point, c Cell) {
	old := w.Grid[p]
	if old.Kind != c.Kind || old.SpawnGroup != c.SpawnGroup {
		w.MarkNavDirty(p)
	}
	if c.Kind == Unknown {
		delete(w.Grid, p)
	} else {
		w.Grid[p] = c
	}
}

func (w *World) BlockBag(m Mouse, p Point) {
	if w.BagBlocked == nil {
		w.BagBlocked = make(map[string]map[Point]string)
	}
	if w.BagBlocked[m.ID] == nil {
		w.BagBlocked[m.ID] = make(map[Point]string)
	}
	w.BagBlocked[m.ID][p] = m.InventorySig()
}

func (w *World) MarkNavDirty(p Point) {
	w.GridVersion++
	w.DirtyCells = append(w.DirtyCells, p)
}

// Unidentified stops remain suspect for twelve turns. A carrier cannot risk
// the rearming window before the log identifies the source.
func (w *World) CautionAt(p Point) bool {
	n, ok := w.TempTrapCaution[p]
	return ok && w.TurnNo <= n+12
}
func (w *World) CautionDanger(m Mouse, p Point) bool {
	n, ok := w.TempTrapCaution[p]
	return ok && w.TurnNo >= n+4 && w.TurnNo <= n+12 && (m.Pocket.Coins > 0 || m.HP <= 50)
}

func (w *World) Hazard(p Point, cap int) bool {
	tr, known := w.TrapsKnown[p]
	return BallDamage(w.BallDangerHard[p], cap) > 0 || known && w.TurnNo >= tr.ActiveAgainTurn
}

// A landing remains occupied during phase one of the following turn.
func (w *World) UnsafeStop(p Point) bool {
	tr, known := w.TrapsKnown[p]
	return known && w.TurnNo+1 >= tr.ActiveAgainTurn
}

func (w *World) SurvivesRearmingHatch(m Mouse, p Point, ballContacts int) bool {
	tr := w.TrapsKnown[p]
	return tr.Type == "hatch" && tr.ActiveAgainTurn == w.TurnNo+1 &&
		(m.Equipment.Cap > ballContacts || m.HP > 50)
}
func (w *World) TurnsRemaining() int {
	if w.RoundEndAt.IsZero() || w.TurnDuration <= 0 {
		return math.MaxInt
	}
	return max(0, int(w.RoundEndAt.Sub(w.ObservedAt)/w.TurnDuration))
}

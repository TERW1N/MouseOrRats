package sim

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sync"
	"time"

	"datsescape/internal/game"
	"datsescape/internal/strategy"
)

const (
	ProfileFinals7    = "live-finals-7x7"
	ProfileFinals7S8  = "live-finals-7x7-s8"
	ProfileFinalsReal = "live-finals-real"
)

// IsSquad7 selects the seven-mouse format independently of map and lobby size.
func IsSquad7(profile string) bool {
	return profile == ProfileFinals7 || profile == ProfileFinals7S8 || profile == ProfileFinalsReal
}

func IsFinals(profile string) bool {
	return profile == "live-finals" || IsSquad7(profile)
}

type Options struct {
	Profile, Strategy                       string
	Diameter, Turns, Teams, Rounds, Workers int
	Seed                                    int64
	Rules                                   Rules
	Densities                               Densities
	MeasureTurns                            bool
	RecordTeam                              string
	FinalsMirrors                           int // Opponent slots using independent copies of the first planner.
}

func Defaults() Options {
	return Options{Profile: "default", Strategy: "v12", Diameter: 911, Turns: 900, Teams: 20, Rounds: 5, Workers: 4, Seed: 42, Rules: DefaultRules(), Densities: DefaultDensities()}
}

// ProfileDefaults returns fully resolved options. Explicit CLI overrides are applied afterwards.
func ProfileDefaults(profile string) Options {
	o := Defaults()
	o.Profile = profile
	if profile == "live" {
		o.Diameter = 823
		o.Rules.BallDisarmTurns = 0
		o.Densities.Cheese = 0.0065 / 24
		o.Densities.Coin = 0.005 / 24
		o.Densities.Hatch, o.Densities.Teleport = 0.012, 0.0055
	}
	if IsSquad7(profile) {
		o.Rules.SpawnImmunity = 7
	}
	if profile == ProfileFinals7S8 || profile == ProfileFinalsReal {
		o.Rules.BaseSpeed, o.Rules.BaseDash = 8, 11
	}
	if profile == "live-hard" || IsFinals(profile) {
		o.Diameter, o.Teams, o.Rounds = 823, 70, 4
		o.Rules.BallDisarmTurns = 0
		o.Densities.Cheese, o.Densities.Coin = 0.0065, 0.005
		o.Densities.Hatch, o.Densities.Teleport = 0.013, 0.005
	}
	if profile == ProfileFinalsReal {
		o.Teams, o.Rounds, o.Workers = 200, 1, 2
		o.Densities = realDensities
	}
	return o
}

func (o Options) validate(botCount int) error {
	if o.Profile != "default" && o.Profile != "live" && o.Profile != "live-hard" && !IsFinals(o.Profile) {
		return fmt.Errorf("unknown map profile %q", o.Profile)
	}
	if o.Strategy != "v11" && o.Strategy != "v12" {
		return fmt.Errorf("unknown strategy %q", o.Strategy)
	}
	if o.Diameter < 51 || o.Diameter%2 == 0 {
		return fmt.Errorf("diameter must be odd and at least 51")
	}
	if botCount < 1 || botCount > 2 || o.Teams < botCount || o.Turns < 1 || o.Rounds < 1 || o.Workers < 1 {
		return fmt.Errorf("require 1–2 configs, at least as many teams, and positive turns, rounds and workers")
	}
	if o.FinalsMirrors < 0 || o.FinalsMirrors > o.Teams-botCount || o.FinalsMirrors > 0 && !IsFinals(o.Profile) {
		return fmt.Errorf("mirrors require a finals profile and must fit the %d opponent slots", o.Teams-botCount)
	}
	if im := o.Rules.SpawnImmunity; im != 0 && (!IsSquad7(o.Profile) || im != 7 && im != 8) {
		return fmt.Errorf("spawn-immunity must be 7 or 8 and requires %s, %s or %s", ProfileFinals7, ProfileFinals7S8, ProfileFinalsReal)
	}
	if o.Rules.BallDisarmTurns < 0 {
		return fmt.Errorf("ball disarm turns must be nonnegative")
	}
	r := o.Densities
	for _, d := range []float64{r.Hatch, r.Teleport, r.Ball, r.Coin, r.Cheese, r.Gear} {
		if math.IsNaN(d) || d < 0 || d > 1 {
			return fmt.Errorf("densities must be probabilities in [0,1]")
		}
	}
	if r.Hatch+r.Teleport > 1 {
		return fmt.Errorf("total stationary trap density exceeds 1")
	}
	if o.Profile == ProfileFinalsReal {
		if o.Teams > 345 || o.Teams > realRoomCount(o.Diameter/2) {
			return fmt.Errorf("%s supports up to %d teams at diameter %d", o.Profile, min(345, realRoomCount(o.Diameter/2)), o.Diameter)
		}
	} else if float64(max(4, 2*o.Teams)) > 2*math.Pi*float64(o.Diameter/2-5)/10 {
		return fmt.Errorf("too many teams for this perimeter")
	}
	return nil
}
func teamNames(n, ours int) []string {
	names := make([]string, n)
	for i := range names {
		if i < ours {
			names[i] = fmt.Sprintf("our-%d", i)
		} else {
			j := i - ours
			names[i] = fmt.Sprintf("%s-%d", archetypes[j%3], j/3)
		}
	}
	return names
}

func isRimHunter(rival int) bool { return rival%5 == 0 }

func profileTeamNames(o Options, ours int) []string {
	names := teamNames(o.Teams, ours)
	if IsFinals(o.Profile) {
		for i := range o.FinalsMirrors {
			names[ours+i] = fmt.Sprintf("mirror-%d", i)
		}
		first := ours + o.FinalsMirrors
		if o.Profile == ProfileFinalsReal {
			var counts [len(realRoles)]int
			for i := range names[first:] {
				kind := realMix[i%len(realMix)]
				names[first+i] = fmt.Sprintf("%s-%d", realRoles[kind], counts[kind])
				counts[kind]++
			}
		} else {
			for i := range names[first:] {
				names[first+i] = fmt.Sprintf("%s-%d", finalsRoles[i%len(finalsRoles)], i/len(finalsRoles))
			}
		}
	}
	if o.Profile == "live-hard" {
		for i := ours; i < len(names); i++ {
			if j := i - ours; isRimHunter(j) {
				names[i] = fmt.Sprintf("rim_hunter-%d", j/5)
			}
		}
	}
	return names
}

type Row struct {
	Stats
	Rank, TournamentPoints                 int
	NetPer100, DeliveryRatio, AvgTripTurns *float64
}
type Round struct {
	Relay     *strategy.RelayStats `json:",omitempty"` // our-0 only, for isolated paired trials.
	Seed      int64
	Rows      []Row
	TurnTimes []time.Duration `json:"-"`
}
type Result struct {
	Rounds  []Round
	Overall []Row
}

func ratio(a, b int) *float64 {
	if b == 0 {
		return nil
	}
	v := float64(a) / float64(b)
	return &v
}
func points(rank, score int) int {
	if score == 0 || rank > 49 || rank < 1 {
		return 0
	}
	if rank <= 6 {
		return [...]int{150, 114, 89, 69, 58, 50}[rank-1]
	}
	return 51 - rank
}
func rankRows(rows []Row, turns int, overall bool) {
	slices.SortFunc(rows, func(a, b Row) int {
		value := cmp.Compare(b.Score, a.Score)
		if overall {
			value = cmp.Compare(b.TournamentPoints, a.TournamentPoints)
		}
		return cmp.Or(value, cmp.Compare(b.Kills, a.Kills), cmp.Compare(a.lost(), b.lost()), cmp.Compare(a.Steps, b.Steps), cmp.Compare(a.Name, b.Name))
	})
	for i := range rows {
		r := &rows[i]
		r.Rank = i + 1
		if !overall {
			r.TournamentPoints = points(r.Rank, r.Score)
		}
		r.NetPer100 = ratio(r.Score*100, turns)
		r.DeliveryRatio = ratio(r.DeliveredCoins, r.PickedCoins)
		r.AvgTripTurns = ratio(r.TripTurns, r.Trips)
	}
}
func (s *Stats) add(v Stats) {
	s.Score += v.Score
	s.Kills += v.Kills
	s.Steps += v.Steps
	s.Evacuated += v.Evacuated
	s.WallStops += v.WallStops
	s.PickedCoins += v.PickedCoins
	s.DeliveredCoins += v.DeliveredCoins
	s.Trips += v.Trips
	s.TripTurns += v.TripTurns
	s.Invalid += v.Invalid
	s.Losses.Hatch += v.Losses.Hatch
	s.Losses.Ball += v.Losses.Ball
	s.Losses.Enemy += v.Losses.Enemy
	s.Losses.Spawn += v.Losses.Spawn
	s.Losses.Recall += v.Losses.Recall
	if v.Triggers != nil {
		if s.Triggers == nil {
			s.Triggers = new(TrapTriggers)
		}
		s.Triggers.Hatch += v.Triggers.Hatch
		s.Triggers.Teleport += v.Triggers.Teleport
		s.Triggers.Ball += v.Triggers.Ball
	}
	if v.Finals != nil {
		if s.Finals == nil {
			s.Finals = new(FinalsMetrics)
		}
		s.Finals.Add(*v.Finals)
	}
}

// Independent seeds have no common discovery history. Report the earliest
// discovery and smallest known distance, and sum exploration/loss counts.
func mergeHardMetrics(sum *Stats, round Stats) {
	if t := round.FirstExitTurn; t > 0 && (sum.FirstExitTurn == 0 || t < sum.FirstExitTurn) {
		sum.FirstExitTurn = t
	}
	if d := round.MinDist; d >= 0 && (sum.MinDist < 0 || d < sum.MinDist) {
		sum.MinDist = d
	}
	sum.Explored += round.Explored
	sum.EnemyLossesLow += round.EnemyLossesLow
	sum.EnemyLossesHigh += round.EnemyLossesHigh
}

type match struct {
	engine      *Engine
	bots        []bot
	rivals      []rival
	mirrors     []bot
	finals      []finalsRival
	real        []realRival
	field       realField
	commands    []game.Command
	recordIndex int
	encoder     *json.Encoder
}

func newMatch(o Options, configs []game.Config, overlay *Overlay, recordIndex int, out io.Writer) (*match, error) {
	e, err := NewEngine(o, len(configs), overlay)
	if err != nil {
		return nil, err
	}
	m := &match{engine: e, bots: make([]bot, len(configs)), commands: make([]game.Command, o.Teams), recordIndex: recordIndex}
	for i, cfg := range configs {
		m.bots[i].cfg = boardConfig(cfg, o.Diameter)
		if i == 0 && o.Strategy == "v11" {
			m.bots[i].control = new(controlBot)
		}
	}
	opponents := o.Teams - len(configs)
	if IsFinals(o.Profile) {
		m.mirrors = make([]bot, o.FinalsMirrors)
		for i := range m.mirrors {
			m.mirrors[i].cfg = boardConfig(configs[0], o.Diameter)
			if o.Strategy == "v11" {
				m.mirrors[i].control = new(controlBot)
			}
		}
		if o.Profile == ProfileFinalsReal {
			m.real = make([]realRival, opponents-len(m.mirrors))
			for i := range m.real {
				m.real[i].init(realMix[i%len(realMix)], i, o.Diameter)
			}
		} else {
			m.finals = make([]finalsRival, opponents-len(m.mirrors))
		}
		for i := range m.finals {
			m.finals[i].kind = i % len(finalsRoles)
			if m.finals[i].kind == centerPack {
				cfg := boardConfig(game.DefaultConfig(), o.Diameter)
				cfg.EnableRecall = false
				m.finals[i].navigator = &bot{cfg: cfg}
			}
		}
	} else {
		m.rivals = make([]rival, opponents)
	}
	for i := range m.rivals {
		m.rivals[i].kind = i % len(archetypes)
		if e.board.hard && isRimHunter(i) {
			m.rivals[i].kind = rimHunter
		}
		m.rivals[i].rng = stream(o.Seed, 100+uint64(i))
	}
	if out != nil {
		m.encoder = json.NewEncoder(out)
	}
	return m, nil
}
func (m *match) step(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e := m.engine
	var f *ballForecast
	if len(m.rivals) > 0 {
		f = e.forecast()
	}
	if len(m.real) > 0 {
		m.field.indexWorld(e)
	}
	for ti := range m.commands {
		var s game.Snapshot
		var d game.TickDecision
		var notes []string
		var b *bot
		var pack *finalsRival
		var logs bool
		switch j := ti - len(m.bots); {
		case j < 0:
			b = &m.bots[ti]
		case j < len(m.mirrors):
			b = &m.mirrors[j]
		case len(m.real) != 0:
			r := &m.real[j-len(m.mirrors)]
			m.field.observe(e, ti, r)
			d.Command = r.decide(&m.field.realView)
			if ti == m.recordIndex {
				s = e.Snapshot(ti)
			}
		case len(m.finals) != 0:
			r := &m.finals[j-len(m.mirrors)]
			if r.navigator != nil {
				b, pack = r.navigator, r
			} else {
				s = e.Snapshot(ti)
				d.Command = r.decide(s, nil)
			}
		default:
			d.Command = m.rivals[ti-len(m.bots)].decide(e, ti, f)
			if ti == m.recordIndex {
				s = e.Snapshot(ti)
			}
		}
		if b != nil {
			s = e.Snapshot(ti)
			d, notes, logs = b.decide(ctx, e, ti, s)
			if pack != nil {
				d.Command = pack.decide(s, &d.Command)
				// Keep only the executed decision in memory and in the
				// recording, not the navigator's provisional objectives.
				b.tracker.Remember(d.Command)
				d.Goals, notes = nil, nil
			}
		}
		m.commands[ti] = d.Command
		if ti == m.recordIndex {
			if err := recordTurn(m.encoder, s, d, notes, b, &e.teams[ti], logs, e.board.hard); err != nil {
				return err
			}
		}
	}
	e.Step(m.commands)
	return nil
}
func play(ctx context.Context, o Options, configs []game.Config, overlay *Overlay, recordIndex int, out io.Writer) (Round, error) {
	m, err := newMatch(o, configs, overlay, recordIndex, out)
	if err != nil {
		return Round{}, err
	}
	var times []time.Duration
	if o.MeasureTurns {
		times = make([]time.Duration, 0, o.Turns)
	}
	for m.engine.turn <= o.Turns {
		var start time.Time
		if o.MeasureTurns {
			start = time.Now()
		}
		if err := m.step(ctx); err != nil {
			return Round{}, err
		}
		if o.MeasureTurns {
			times = append(times, time.Since(start))
		}
	}
	rows := make([]Row, o.Teams)
	for i, t := range m.engine.teams {
		rows[i].Stats = t.Stats
	}
	rankRows(rows, o.Turns, false)
	round := Round{Seed: o.Seed, Rows: rows, TurnTimes: times}
	if len(m.bots) > 0 && m.bots[0].cfg.EnableRelay {
		metrics := m.bots[0].planner.RelayStats()
		round.Relay = &metrics
	}
	return round, nil
}

// Run isolates each round and merges standings and optional recordings in seed
// order. Multi-worker recordings are spooled to disk rather than held in RAM.
func Run(ctx context.Context, o Options, configs []game.Config, overlay *Overlay, out io.Writer) (Result, error) {
	if err := o.validate(len(configs)); err != nil {
		return Result{}, err
	}
	names := profileTeamNames(o, len(configs))
	recordIndex := -1
	if o.RecordTeam != "" {
		recordIndex = slices.Index(names, o.RecordTeam)
		if recordIndex < 0 || out == nil {
			return Result{}, fmt.Errorf("unknown record team %q or missing output", o.RecordTeam)
		}
	}
	result := Result{Rounds: make([]Round, o.Rounds), Overall: make([]Row, o.Teams)}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan int, o.Rounds)
	for i := range o.Rounds {
		jobs <- i
	}
	close(jobs)
	errs := make([]error, o.Rounds)
	parts := make([]string, o.Rounds)
	defer func() {
		for _, p := range parts {
			if p != "" {
				_ = os.Remove(p)
			}
		}
	}()
	var wg sync.WaitGroup
	worker := func() {
		defer wg.Done()
		for i := range jobs {
			if ctx.Err() != nil {
				return
			}
			var file *os.File
			var w io.Writer
			var buf *bufio.Writer
			if recordIndex >= 0 {
				w = out
				if o.Rounds > 1 {
					file, errs[i] = os.CreateTemp("", "dats-sim-round-*.jsonl")
					if errs[i] != nil {
						cancel()
						return
					}
					parts[i] = file.Name()
					w = file
				}
				buf = bufio.NewWriter(w)
				w = buf
			}
			roundOptions := o
			roundOptions.Seed += int64(i)
			result.Rounds[i], errs[i] = play(ctx, roundOptions, configs, overlay, recordIndex, w)
			if buf != nil {
				errs[i] = errors.Join(errs[i], buf.Flush())
			}
			if file != nil {
				errs[i] = errors.Join(errs[i], file.Close())
			}
			if errs[i] != nil {
				cancel()
				return
			}
		}
	}
	for range min(o.Workers, o.Rounds) {
		wg.Add(1)
		go worker()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil && !errors.Is(err, context.Canceled) {
			return Result{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	indices := make(map[string]int, len(names))
	for i, name := range names {
		indices[name] = i
		result.Overall[i].Name = name
		if o.Profile == "live-hard" || IsFinals(o.Profile) {
			result.Overall[i].MinDist = -1
		}
	}
	for i, r := range result.Rounds {
		for _, row := range r.Rows {
			sum := &result.Overall[indices[row.Name]]
			sum.add(row.Stats)
			if o.Profile == "live-hard" || IsFinals(o.Profile) {
				mergeHardMetrics(&sum.Stats, row.Stats)
			}
			sum.TournamentPoints += row.TournamentPoints
		}
		if parts[i] != "" {
			f, err := os.Open(parts[i])
			if err != nil {
				return Result{}, err
			}
			_, err = io.Copy(out, f)
			if err = errors.Join(err, f.Close()); err != nil {
				return Result{}, err
			}
		}
	}
	rankRows(result.Overall, o.Rounds*o.Turns, true)
	return result, nil
}

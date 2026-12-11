package runner

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"

	"datsescape/internal/game"
	"datsescape/internal/record"
	"datsescape/internal/world"
)

const liveSummaryLimit = 2000

type roundTelemetry struct {
	id           string
	nextSummary  int
	rtts         []float64
	n429         int
	invalidMoves int
	unknownKeys  map[string]bool
}

func (r *roundTelemetry) observe(e record.Entry) {
	if e.HTTPStatus != 0 || e.LatencyMs > 0 {
		r.rtts = append(r.rtts, e.LatencyMs)
	}
	if e.HTTPStatus == 429 {
		r.n429++
	}
	for _, key := range e.UnknownKeys {
		r.unknownKeys[key] = true
	}
}

type liveSummary struct {
	RoundID               string             `json:"roundId"`
	TurnNo                int                `json:"turnNo"`
	ActiveMice            int                `json:"activeMice"`
	MinDistToCenter       *float64           `json:"minDistToCenter"`
	BestMousePos          *game.Point        `json:"bestMousePos"`
	KnownCells            int                `json:"knownCells"`
	KnownTraps            int                `json:"knownTraps"`
	ConfirmedExits        int                `json:"confirmedExits"`
	CoinsCarried          int                `json:"coinsCarried"`
	CoinsDelivered        int                `json:"coinsDelivered"`
	Trips                 int                `json:"trips"`
	PendingDisappearances int                `json:"pendingDisappearances"`
	DamageEvents          world.DamageEvents `json:"damageEvents"`
	LossEvents            world.LossEvents   `json:"lossEvents"`
	RTTP95Ms              float64            `json:"rttP95Ms"`
	N429                  int                `json:"n429"`
	InvalidMoves          int                `json:"invalidMoves"`
	UnknownKeys           []string           `json:"unknownKeys"`
	UnknownOverflow       int                `json:"unknownOverflow,omitempty"`
}

func (r *roundTelemetry) write(path string, t *world.Tracker) error {
	w := &t.World
	s := liveSummary{
		RoundID: w.RoundID, TurnNo: w.TurnNo, ActiveMice: len(w.Mice),
		KnownCells: len(w.Grid), KnownTraps: len(w.TrapsKnown), ConfirmedExits: len(w.Confirmed),
		CoinsDelivered: t.CoinsDelivered, Trips: w.Expedition.Number, PendingDisappearances: t.PendingDisappearances(),
		DamageEvents: t.DamageEvents, LossEvents: t.LossEvents, N429: r.n429, InvalidMoves: r.invalidMoves,
		UnknownKeys: []string{}, UnknownOverflow: len(r.unknownKeys),
	}
	nearest := math.Inf(1)
	for _, m := range w.Mice {
		s.CoinsCarried += m.Pocket.Coins
		if w.Estimate.Valid {
			delta := m.Position.Sub(w.Estimate.Center)
			dist := math.Hypot(float64(delta[0]), float64(delta[1]))
			if dist < nearest || dist == nearest && m.Position.Less(*s.BestMousePos) {
				nearest, s.BestMousePos = dist, &m.Position
			}
		}
	}
	if s.BestMousePos != nil {
		dist := math.Round(nearest*10) / 10
		s.MinDistToCenter = &dist
	}
	if n := len(r.rtts); n != 0 {
		slices.Sort(r.rtts)
		s.RTTP95Ms = r.rtts[n-1-n/20] // nearest-rank 95th percentile of round HTTP exchanges
	}
	// Account for JSON escaping and commas. Keep full paths in the JSONL and
	// report how many distinct paths could not fit in the compact view.
	base, err := json.Marshal(s)
	if err != nil {
		return err
	}
	remaining := liveSummaryLimit - len(base)
	if remaining < 0 {
		return fmt.Errorf("live summary fields exceed %d bytes", liveSummaryLimit)
	}
	for _, key := range slices.Sorted(maps.Keys(r.unknownKeys)) {
		quoted, err := json.Marshal(key)
		if err != nil {
			return err
		}
		cost := len(quoted)
		if len(s.UnknownKeys) > 0 {
			cost++
		}
		if cost <= remaining {
			s.UnknownKeys = append(s.UnknownKeys, key)
			s.UnknownOverflow--
			remaining -= cost
		}
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeAtomic(path, data)
}

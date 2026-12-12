package sim

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"datsescape/internal/game"
	"datsescape/internal/record"
)

var errAnchorEnd = errors.New("map anchor reached")

// ReadAnchorOverlay loads only static geometry from successful arena frames
// before turn, and dynamics from the first successful arena at exactly turn.
// Logs, later frames (including later duplicates of the anchor turn), and
// past loot/ball locations do not seed the simulation. Unknown state is
// generated from the simulator seed; this is not a replay or a live snapshot.
// Legacy profiles attribute a visible bag with known contents to our-0.
// Finals disclose those contents only to a team standing on that cell.
// A content-masked bag remains visible
// as a marker; pickup consumes it but grants no unobserved items.
func ReadAnchorOverlay(in io.Reader, round string, turn int) (*Overlay, error) {
	if turn < 0 {
		return nil, fmt.Errorf("map anchor turn must be nonnegative")
	}
	past := &Overlay{cells: make(map[point]observed), traps: make(map[point]string)}
	anchor := &Overlay{cells: make(map[point]observed), traps: make(map[point]string)}
	selected, lastTurn := false, -1
	found := false
	err := record.Read(in, func(e record.Entry) error {
		if e.Kind != "arena" || !e.OK() {
			return nil
		}
		// Ignore clearly unrelated captures before parsing their full payloads.
		if round != "" && e.RoundID != "" && e.RoundID != round {
			if selected {
				return errAnchorEnd
			}
			return nil
		}
		var header struct {
			RoundID string `json:"roundId"`
			Turn    *int   `json:"turnNo"`
		}
		if err := json.Unmarshal(e.RawResp, &header); err != nil {
			return err
		}
		if header.RoundID == "" || header.Turn == nil || *header.Turn < 0 ||
			e.RoundID != "" && e.RoundID != header.RoundID ||
			e.TurnNo != 0 && e.TurnNo != *header.Turn {
			return fmt.Errorf("invalid arena round or turn metadata")
		}
		if round == "" {
			round = header.RoundID
		}
		if header.RoundID != round {
			if selected {
				return errAnchorEnd
			}
			return nil
		}
		selected = true
		n := *header.Turn
		if n < lastTurn || n > turn {
			return errAnchorEnd // do not stitch disjoint or out-of-order captures
		}
		lastTurn = n
		var s game.Snapshot
		if err := json.Unmarshal(e.RawResp, &s); err != nil {
			return err
		}
		if n == turn {
			if size := s.MapSize(); size != ([2]int{}) {
				if size[0] != size[1] {
					return fmt.Errorf("anchor board %dx%d is not square", size[0], size[1])
				}
				anchor.anchorSize = size[0]
			}
			s.TrapEvents = nil // reports prior events, not current trap state
			anchor.observeArena(s)
			found = true
			return errAnchorEnd
		}
		// Retain only lasting geometry from earlier frames.
		for _, p := range s.Walls {
			past.set(p, observed{})
		}
		for _, p := range s.Cells {
			past.set(p, observed{open: true})
		}
		for _, p := range s.EvacuationCells {
			past.set(p, observed{open: true})
		}
		for _, m := range s.Mice {
			past.set(m.Position, observed{open: true})
		}
		return nil
	})
	if err != nil && !errors.Is(err, errAnchorEnd) {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("no successful anchor arena for round %q at turn %d", round, turn)
	}
	anchor.anchorVisible = make(map[point]bool, len(anchor.cells))
	for p := range anchor.cells {
		anchor.anchorVisible[p] = true
	}
	for _, p := range past.order {
		if !anchor.known(p) {
			anchor.set(p, past.cells[p])
		}
	}
	slices.SortFunc(anchor.order, comparePoint)
	slices.SortFunc(anchor.trapOrder, comparePoint)
	return anchor, nil
}

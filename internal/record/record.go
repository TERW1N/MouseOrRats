package record

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"datsescape/internal/api"
	"datsescape/internal/game"
)

type Debug struct {
	ExitRoundID string               `json:"exitRoundId,omitempty"` // Round-validated cache seed attached to an arena.
	Goals       map[string]game.Goal `json:"goals,omitempty"`
	Estimate    game.Estimate        `json:"estimate"`
	Candidates  []game.Point         `json:"candidates,omitempty"`
	Confirmed   []game.Point         `json:"confirmed,omitempty"`
	Spawns      []game.Point         `json:"spawns,omitempty"`
	Expedition  game.Expedition      `json:"expedition"`
	Warnings    []string             `json:"warnings,omitempty"`
	Error       string               `json:"error,omitempty"`
}
type Entry struct {
	TS          time.Time       `json:"ts"`
	Kind        string          `json:"kind"`
	RoundID     string          `json:"roundId"`
	TurnNo      int             `json:"turnNo"`
	HTTPStatus  int             `json:"httpStatus"`
	LatencyMs   float64         `json:"latencyMs"`
	RawReq      json.RawMessage `json:"rawReq"`
	RawResp     json.RawMessage `json:"rawResp"`
	UnknownKeys []string        `json:"unknownKeys"`
	ParseErr    string          `json:"parseErr"`
	Debug       *Debug          `json:"debug"`
}

func Exchange(kind, id string, turn int, raw api.RawHTTP, err error) Entry {
	e := Entry{TS: raw.TS, Kind: kind, RoundID: id, TurnNo: turn, HTTPStatus: raw.Status,
		LatencyMs: float64(raw.Latency) / float64(time.Millisecond), RawReq: raw.RawReq, RawResp: raw.RawResp,
		UnknownKeys: raw.UnknownKeys, ParseErr: raw.ParseErr}
	if e.TS.IsZero() {
		e.TS = time.Now()
	}
	if err != nil {
		e.Debug = &Debug{Error: err.Error()}
	}
	return e
}
func (e Entry) OK() bool {
	return e.HTTPStatus >= 200 && e.HTTPStatus < 300 && e.ParseErr == "" && (e.Debug == nil || e.Debug.Error == "")
}

type Recorder struct {
	dir, id string
	file    *os.File
	buf     *bufio.Writer
}

func New(dir string) *Recorder  { return &Recorder{dir: dir} }
func (r *Recorder) Dir() string { return r.dir }
func (r *Recorder) Append(e Entry) error {
	if r.file == nil || r.id != e.RoundID {
		if err := r.Close(); err != nil {
			return err
		}
		if err := os.MkdirAll(r.dir, 0700); err != nil {
			return err
		}
		id := strings.Map(func(c rune) rune {
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
				return c
			}
			return '_'
		}, e.RoundID)
		if id == "" {
			id = "lobby"
		}
		name := id + "_" + time.Now().UTC().Format("20060102T150405.000000000Z") + ".jsonl"
		f, err := os.OpenFile(filepath.Join(r.dir, name), os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		r.file, r.buf, r.id = f, bufio.NewWriter(f), e.RoundID
	}
	if e.UnknownKeys == nil {
		e.UnknownKeys = []string{}
	}
	if err := json.NewEncoder(r.buf).Encode(e); err != nil {
		return err
	}
	return r.buf.Flush()
}
func (r *Recorder) Close() error {
	if r.file == nil {
		return nil
	}
	err := errors.Join(r.buf.Flush(), r.file.Close())
	r.file, r.buf = nil, nil
	return err
}

// Read preserves exchange ordering, permits arbitrarily long arena lines and
// identifies a corrupt line without swallowing the valid records before it.
func Read(in io.Reader, visit func(Entry) error) error {
	br := bufio.NewReader(in)
	for line := 1; ; line++ {
		b, err := br.ReadBytes('\n')
		if len(b) > 0 {
			var e Entry
			if parse := json.Unmarshal(b, &e); parse != nil {
				return fmt.Errorf("JSONL line %d: %w", line, parse)
			}
			if parse := visit(e); parse != nil {
				return fmt.Errorf("JSONL line %d: %w", line, parse)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

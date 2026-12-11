package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"datsescape/internal/game"
	"datsescape/internal/world"
)

type knownExit struct {
	BaseURL        string       `json:"baseURL"`
	MapSize        [2]int       `json:"mapSize"`
	MapScaleHint   float64      `json:"mapScaleHint"`
	ConfirmedCells []game.Point `json:"confirmedCells"`
}

func readKnownExit(path string) (knownExit, error) {
	var k knownExit
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return k, nil
	}
	if err != nil {
		return k, err
	}
	if bytes.HasPrefix(bytes.TrimSpace(b), []byte("[")) {
		err = json.Unmarshal(b, &k.ConfirmedCells)
	} else {
		err = json.Unmarshal(b, &k)
	}
	if err != nil {
		return knownExit{}, err
	}
	if len(k.ConfirmedCells) > 0 {
		lo, hi := game.ExitBounds(k.ConfirmedCells)
		if hi[0]-lo[0] >= game.ExitSize || hi[1]-lo[1] >= game.ExitSize {
			return knownExit{}, errors.New("confirmed cells do not fit in a 5x5 exit")
		}
	}
	return k, nil
}

func (k knownExit) seed(t *world.Tracker, base string, s game.Snapshot) {
	t.World.Confirmed, t.ExitHint, t.World.Size = nil, nil, s.Size
	if size := s.MapSize(); size == [2]int{} || k.MapSize != size || base == "" ||
		strings.TrimRight(k.BaseURL, "/") != base || len(k.ConfirmedCells) == 0 {
		return
	}
	for _, p := range k.ConfirmedCells {
		if !s.InBounds(p) {
			return
		}
	}
	t.World.Confirmed = slices.Clone(k.ConfirmedCells)
}

func (k knownExit) equal(other knownExit) bool {
	return k.BaseURL == other.BaseURL && k.MapSize == other.MapSize && k.MapScaleHint == other.MapScaleHint && slices.Equal(k.ConfirmedCells, other.ConfirmedCells)
}

func writeKnownExit(path string, k knownExit) error {
	data, err := json.Marshal(k)
	if err != nil {
		return err
	}
	return writeAtomic(path, data)
}

func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

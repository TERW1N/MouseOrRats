package game

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"
)

type Weights struct {
	Coins          float64 `json:"coins"`
	Cheese         float64 `json:"cheese"`
	Bag            float64 `json:"bag"`
	Boots          float64 `json:"boots"`
	Belt           float64 `json:"belt"`
	Armor          float64 `json:"armor"`
	Cap            float64 `json:"cap"`
	Frontier       float64 `json:"frontier"`
	CenterProgress float64 `json:"centerProgress"`
}
type Config struct {
	PriorCenter        *Point  `json:"priorCenter"`
	InitialRadius      float64 `json:"initialRadius"`
	RadialWeight       float64 `json:"radialWeight"`
	UnwalkedPenalty    int     `json:"unwalkedPenalty"`
	CarryThreshold     int     `json:"carryThreshold"`
	BeltCarryThreshold int     `json:"beltCarryThreshold"`
	SafetyMargin       int     `json:"safetyMargin"`
	TurnSeconds        float64 `json:"turnSeconds"`
	LootMaxAge         int     `json:"lootMaxAge"`
	EnableRecall       bool    `json:"enableRecall"`
	RecallThreshold    int     `json:"recallThreshold"` // Server requires strictly fewer active mice.
	Weights            Weights `json:"weights"`
}

func DefaultConfig() Config {
	return Config{PriorCenter: &Point{455, 455}, InitialRadius: 442, RadialWeight: 2.2, UnwalkedPenalty: 14, CarryThreshold: 4, BeltCarryThreshold: 6, SafetyMargin: 5, TurnSeconds: 1.5,
		LootMaxAge: 35, EnableRecall: true, RecallThreshold: 3,
		Weights: Weights{Coins: 15, Cheese: 9, Bag: 18, Boots: 42, Belt: 30, Armor: 17, Cap: 12, Frontier: 5, CenterProgress: 0.18}}
}
func (c Config) validate() error {
	if c.UnwalkedPenalty < 0 || c.InitialRadius <= 0 || c.RadialWeight < 0 || c.CarryThreshold <= 0 || c.BeltCarryThreshold <= 0 || c.SafetyMargin < 0 ||
		c.TurnSeconds < 0.001 || c.TurnSeconds > 3600 || c.LootMaxAge < 0 || c.RecallThreshold < 1 {
		return errors.New("strategy parameters out of range")
	}
	w := c.Weights
	for _, v := range []float64{w.Coins, w.Cheese, w.Bag, w.Boots, w.Belt, w.Armor, w.Cap, w.Frontier, w.CenterProgress} {
		if v < 0 {
			return errors.New("strategy weights must be nonnegative")
		}
	}
	return nil
}

// ConfigFile publishes a new configuration only after parsing and validation.
type ConfigFile struct {
	Path  string
	Value Config
	mtime time.Time
}

func (f *ConfigFile) Reload() error {
	file, err := os.Open(f.Path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.ModTime().Equal(f.mtime) {
		return err
	}
	defaults := DefaultConfig()
	next := &defaults
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&next); err != nil {
		return err
	}
	if next == nil {
		return errors.New("config must be an object")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("expected one config object")
	}
	if err := next.validate(); err != nil {
		return err
	}
	f.Value, f.mtime = *next, info.ModTime()
	return nil
}

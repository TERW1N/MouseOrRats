package game

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"
)

const MaxMacroExpansionsPerTurn = 3200

const (
	CombatOff        = "off"
	CombatHybrid     = "hybrid"
	CombatRingHunter = "ring_hunter"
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
	// Limit the shared survey work when multiple mice can continue on the local field.
	MacroSquadBudget      int  `json:"macroSquadBudget,omitempty"`
	AvoidMaskedBagDetours bool `json:"avoidMaskedBagDetours,omitempty"`
	// A nil phase override inherits the common weights, including in legacy JSON.
	BankWeights               *Weights `json:"bankWeights,omitempty"`
	SurveyWeights             *Weights `json:"surveyWeights,omitempty"`
	PriorCenter               *Point   `json:"priorCenter"`
	InitialRadius             float64  `json:"initialRadius"`
	RadialWeight              float64  `json:"radialWeight"`
	UnwalkedPenalty           int      `json:"unwalkedPenalty"`
	CarryThreshold            int      `json:"carryThreshold"`
	BeltCarryThreshold        int      `json:"beltCarryThreshold"`
	SafetyMargin              int      `json:"safetyMargin"`
	TurnSeconds               float64  `json:"turnSeconds"`
	LootMaxAge                int      `json:"lootMaxAge"`
	EnableBallPathSafe        bool     `json:"enableBallPathSafe,omitempty"`
	EnableStuckSoloRecall     bool     `json:"enableStuckSoloRecall,omitempty"`
	EnableRelay               bool     `json:"enableRelay,omitempty"`
	EnableRingRelay           bool     `json:"enableRingRelay,omitempty"`
	RelayRingArc              int      `json:"relayRingArc,omitempty"`
	EnableFogPocketFilter     bool     `json:"enableFogPocketFilter,omitempty"`
	EnableFastRimExit         bool     `json:"enableFastRimExit,omitempty"`
	EnableRecall              bool     `json:"enableRecall"`
	EnableMacroNav            bool     `json:"enableMacroNav"`
	EnableDualScout           bool     `json:"enableDualScout"`
	EnablePelotonFix          bool     `json:"enablePelotonFix"`
	EnableTrip1PostExitRecall bool     `json:"enableTrip1PostExitRecall"`
	EnablePreExitSoloRecall   bool     `json:"enablePreExitSoloRecall"`
	EnableBankNow             bool     `json:"enableBankNow"`
	CombatMode                string   `json:"combatMode,omitempty"`
	EnableAntiVibecoderDash   bool     `json:"enableAntiVibecoderDash"`
	SelectiveDash             bool     `json:"selectiveDash,omitempty"`
	RecallThreshold           int      `json:"recallThreshold"` // Server requires strictly fewer active mice.
	Weights                   Weights  `json:"weights"`
}

func DefaultConfig() Config {
	return Config{PriorCenter: &Point{455, 455}, InitialRadius: 442, RadialWeight: 2.2, UnwalkedPenalty: 14, CarryThreshold: 4, BeltCarryThreshold: 6, SafetyMargin: 5, TurnSeconds: 1.5,
		MacroSquadBudget: 200, EnableMacroNav: true, EnableDualScout: true, EnableTrip1PostExitRecall: true, EnablePreExitSoloRecall: true, EnableBankNow: true, CombatMode: CombatOff,
		EnableBallPathSafe: false, EnableStuckSoloRecall: false, EnableRelay: false,
		EnableRingRelay: false, RelayRingArc: 320, EnableFogPocketFilter: false, EnableFastRimExit: false,
		LootMaxAge: 35, EnableRecall: true, RecallThreshold: 3,
		Weights: Weights{Coins: 15, Cheese: 9, Bag: 18, Boots: 42, Belt: 30, Armor: 17, Cap: 12, Frontier: 5, CenterProgress: 0.18}}
}
func (c Config) validate() error {
	switch c.CombatMode {
	case CombatOff, CombatHybrid, CombatRingHunter:
	default:
		return errors.New("invalid combatMode")
	}
	if c.RelayRingArc < 0 || c.MacroSquadBudget < 0 || c.MacroSquadBudget > MaxMacroExpansionsPerTurn || c.UnwalkedPenalty < 0 || c.InitialRadius <= 0 || c.RadialWeight < 0 || c.CarryThreshold <= 0 || c.BeltCarryThreshold <= 0 || c.SafetyMargin < 0 ||
		c.TurnSeconds < 0.001 || c.TurnSeconds > 3600 || c.LootMaxAge < 0 || c.RecallThreshold < 1 {
		return errors.New("strategy parameters out of range")
	}
	for _, w := range []*Weights{&c.Weights, c.SurveyWeights, c.BankWeights} {
		if w == nil {
			continue
		}
		for _, v := range [...]float64{w.Coins, w.Cheese, w.Bag, w.Boots, w.Belt, w.Armor, w.Cap, w.Frontier, w.CenterProgress} {
			if v < 0 {
				return errors.New("strategy weights must be nonnegative")
			}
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
	if f.Path == "" {
		if f.Value == (Config{}) {
			f.Value = DefaultConfig()
		}
		return nil
	}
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
	next := &struct {
		*Config
		Survey json.RawMessage `json:"surveyWeights"`
		Bank   json.RawMessage `json:"bankWeights"`
	}{Config: &defaults}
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
	// Decode phase overrides against the complete common weights, regardless
	// of JSON property order. An explicit zero remains a valid weight.
	if next.SurveyWeights, err = phaseWeights(next.Survey, next.Weights); err != nil {
		return err
	}
	if next.BankWeights, err = phaseWeights(next.Bank, next.Weights); err != nil {
		return err
	}
	if next.CombatMode == "" {
		next.CombatMode = CombatOff
	}
	if err := next.validate(); err != nil {
		return err
	}
	f.Value, f.mtime = *next.Config, info.ModTime()
	return nil
}

func phaseWeights(raw json.RawMessage, base Weights) (*Weights, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&base); err != nil {
		return nil, err
	}
	return &base, nil
}

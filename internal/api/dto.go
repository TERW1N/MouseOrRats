package api

import (
	"time"

	"datsescape/internal/game"
)

type ArenaResp = game.Snapshot
type Mouse = game.Mouse

// EnemyMouse describes the wire coordinates. ArenaResp decodes the same
// JSON directly into game.Point so the planner can use the walked path.
type EnemyMouse struct {
	Mouse
	TeamID string   `json:"teamId"`
	SeenBy []string `json:"seenBy"`
	Walked [][2]int `json:"walked,omitempty"`
}
type LootBag = game.LootBag
type LootStack = game.LootStack
type MoveResult = game.MoveResult
type TrapEvent = game.TrapEvent
type VisibleTrap = game.VisibleTrap
type Equipment = game.Equipment
type Pocket = game.Pocket
type MoveReq = game.Command
type MouseCmd = game.MouseAction

type MoveResp struct {
	Code   int      `json:"code"`
	Errors []string `json:"errors"`
}
type LogMessage struct {
	Time    string `json:"time"`
	Message string `json:"message"`
}

// /api/rounds is specified in the rules PDF, outside the OpenAPI document.
type Round struct {
	Name     string    `json:"name"`
	Status   string    `json:"status"`
	StartAt  time.Time `json:"startAt"`
	EndAt    time.Time `json:"endAt"`
	Duration int       `json:"duration"`
	Repeat   int       `json:"repeat"`
}
type RoundsResp struct {
	EventID string    `json:"eventId"`
	Now     time.Time `json:"now"`
	Rounds  []Round   `json:"rounds"`
}
type scheduleError struct {
	Error   string `json:"error"`
	ErrCode int    `json:"errCode"`
}

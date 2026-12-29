package api

import (
	"context"
	"errors"
)

var (
	Invalid  = errors.New("invalid level request")
	Conflict = errors.New("level conflict")
	Waiting  = errors.New("original contribution pending")
)

type Rule struct {
	Code    string `json:"level_code"`
	Name    string `json:"level_name"`
	Minimum uint64 `json:"min_contribution_points"`
	Weight  uint64 `json:"weight"`
}
type Rules struct {
	Version string `json:"version"`
	Rules   []Rule `json:"rules"`
}
type Publish struct {
	Expected string `json:"expected_version"`
	Reason   string `json:"reason"`
	Rules    []Rule `json:"rules"`
}
type Actor struct {
	ID                  uint64
	Key, Request, Trace string
}
type Next struct {
	Code      string `json:"level_code"`
	Name      string `json:"level_name"`
	Required  uint64 `json:"required_contribution_amount"`
	Remaining uint64 `json:"remaining_amount"`
}
type Snapshot struct {
	Rule
	Version string `json:"version"`
	Amount  uint64 `json:"contribution_amount"`
	Points  uint64 `json:"contribution_points"`
	Next    *Next  `json:"next_level,omitempty"`
}
type Reader interface {
	Current(context.Context, uint64) (Snapshot, error)
	Rules(context.Context) (Rules, error)
}
type Check struct {
	ID    uint64 `json:"id,string"`
	User  uint64 `json:"user_id,string"`
	Valid bool   `json:"valid"`
}
type Inspector interface {
	LevelPage(context.Context, uint64, int) ([]Check, error)
}

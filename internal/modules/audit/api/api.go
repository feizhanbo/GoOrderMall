package api

import (
	"context"
	"encoding/json"
	"ordersys/internal/shared/contract"
	"ordersys/internal/shared/event"
	"time"
)

type Payload struct {
	OperatorType string          `json:"operator_type"`
	OperatorID   *contract.ID    `json:"operator_id"`
	Module       string          `json:"module"`
	Action       string          `json:"action"`
	TargetType   string          `json:"target_type"`
	TargetID     contract.ID     `json:"target_id"`
	Reason       string          `json:"reason"`
	RequestID    string          `json:"request_id"`
	Before       json.RawMessage `json:"before_data"`
	After        json.RawMessage `json:"after_data"`
}
type Log struct {
	Payload
	EventID    string             `json:"event_id"`
	TraceID    string             `json:"trace_id"`
	OccurredAt contract.Timestamp `json:"occurred_at"`
}
type Query struct {
	OperatorID, TargetID, Module string
	From, To                     *time.Time
	Page, PageSize               uint64
}
type Page struct {
	Items    []Log  `json:"items"`
	Page     uint64 `json:"page"`
	PageSize uint64 `json:"page_size"`
	Total    uint64 `json:"total"`
}
type Service interface {
	Consume(context.Context, event.Envelope) error
	List(context.Context, Query) (Page, error)
}

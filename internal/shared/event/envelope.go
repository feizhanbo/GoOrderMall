// Package event defines the envelope; producers own business payload schemas.
package event

import (
	"encoding/json"
	"errors"
	"ordersys/internal/shared/contract"
	"regexp"
	"unicode/utf8"
)

type Envelope struct {
	EventID       string             `json:"event_id"`
	EventType     string             `json:"event_type"`
	EventVersion  uint32             `json:"event_version"`
	OccurredAt    contract.Timestamp `json:"occurred_at"`
	Producer      string             `json:"producer"`
	AggregateType string             `json:"aggregate_type"`
	AggregateID   contract.ID        `json:"aggregate_id"`
	TraceID       string             `json:"trace_id"`
	Payload       json.RawMessage    `json:"payload"`
}

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (e Envelope) Validate() error {
	if !uuid.MatchString(e.EventID) || e.EventVersion == 0 {
		return errors.New("invalid event identity/version")
	}
	for _, v := range []struct {
		s   string
		max int
	}{{e.EventType, 128}, {e.Producer, 64}, {e.AggregateType, 64}, {string(e.AggregateID), 64}} {
		if utf8.RuneCountInString(v.s) == 0 || utf8.RuneCountInString(v.s) > v.max {
			return errors.New("invalid event metadata")
		}
	}
	if utf8.RuneCountInString(e.TraceID) > 64 {
		return errors.New("invalid trace id")
	}
	if _, err := e.OccurredAt.MarshalJSON(); err != nil {
		return err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(e.Payload, &obj); err != nil || obj == nil {
		return errors.New("event payload must be an object")
	}
	return nil
}

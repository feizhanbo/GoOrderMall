package event

import (
	"encoding/json"
	"ordersys/internal/shared/contract"
	"testing"
	"time"
)

func TestEnvelope(t *testing.T) {
	valid := Envelope{"12345678-1234-1234-1234-123456789abc", "ContractChecked", 1, contract.Timestamp{Time: time.Now()}, "contract_test", "Fixture", "TEST-1", "", json.RawMessage(`{"id":"18446744073709551615"}`)}
	if e := valid.Validate(); e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(valid)
	if e != nil {
		t.Fatal(e)
	}
	var restored Envelope
	if e = json.Unmarshal(b, &restored); e != nil {
		t.Fatal(e)
	}
	if e = restored.Validate(); e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*Envelope){func(e *Envelope) { e.EventID = "bad" }, func(e *Envelope) { e.EventVersion = 0 }, func(e *Envelope) { e.OccurredAt = contract.Timestamp{} }, func(e *Envelope) { e.Producer = "" }, func(e *Envelope) { e.Payload = json.RawMessage(`[]`) }, func(e *Envelope) { e.Payload = json.RawMessage(`null`) }, func(e *Envelope) { e.Payload = json.RawMessage(`{`) }} {
		bad := valid
		change(&bad)
		if bad.Validate() == nil {
			t.Fatal(bad)
		}
	}
}

func TestWireFixtures(t *testing.T) {
	at := time.Date(2026, 11, 11, 0, 0, 0, 123000000, time.UTC)
	_, failure := contract.ErrorResponse(contract.CommonError("VALIDATION_ERROR"), "req", at)
	values := map[string]any{
		"Success":  contract.OK(map[string]any{"id": contract.ID("18446744073709551615"), "amount": contract.Money(^uint64(0))}, "req", at),
		"Failure":  failure,
		"Page":     contract.Page[contract.ID]{Items: []contract.ID{}, Page: 1, PageSize: 20},
		"Envelope": Envelope{"12345678-1234-1234-1234-123456789abc", "ContractChecked", 1, contract.Timestamp{Time: at}, "contract_test", "Fixture", "TEST-1", "", json.RawMessage(`{}`)},
	}
	data, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("WIRE_FIXTURES=" + string(data))
}

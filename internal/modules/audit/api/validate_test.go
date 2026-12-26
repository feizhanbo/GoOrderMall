package api

import (
	"encoding/json"
	"ordersys/internal/shared/event"
	"os"
	"testing"
)

func TestAuditRejectsInvalidContracts(t *testing.T) {
	raw, e := os.ReadFile("../../../../api/examples/admin-operation-recorded.v1.json")
	if e != nil {
		t.Fatal(e)
	}
	var envelope event.Envelope
	if e = json.Unmarshal(raw, &envelope); e != nil {
		t.Fatal(e)
	}
	// Frozen example may use a free-text reason; administrator implementation uses controlled templates.
	var payload map[string]interface{}
	json.Unmarshal(envelope.Payload, &payload)
	payload["reason"] = "创建管理员"
	envelope.Producer = "admin"
	envelope.AggregateType = "Admin"
	payload["module"] = "admin"
	payload["target_type"] = "Admin"
	payload["action"] = "admin.create"
	payload["before_data"] = nil
	payload["after_data"] = map[string]interface{}{"roles": []string{"AUDITOR"}, "account_status": "NORMAL"}
	envelope.Payload, _ = json.Marshal(payload)
	if _, e = Decode(envelope); e != nil {
		t.Fatal("valid example", e)
	}
	for _, change := range []func(map[string]interface{}){func(p map[string]interface{}) { delete(p, "operator_id") }, func(p map[string]interface{}) { p["module"] = "product" }, func(p map[string]interface{}) { p["target_id"] = "0" }, func(p map[string]interface{}) { p["reason"] = "arbitrary-secret" }, func(p map[string]interface{}) { p["after_data"] = map[string]interface{}{"password_hash": "secret"} }, func(p map[string]interface{}) { p["after_data"] = map[string]interface{}{"roles": []string{"UNKNOWN"}} }} {
		var copy map[string]interface{}
		json.Unmarshal(envelope.Payload, &copy)
		change(copy)
		candidate := envelope
		candidate.Payload, _ = json.Marshal(copy)
		if _, e = Decode(candidate); e == nil {
			t.Fatal("invalid contract accepted")
		}
	}
}

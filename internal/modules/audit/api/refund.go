package api

import (
	"encoding/json"
	"ordersys/internal/shared/contract"
	"strconv"
	"strings"
)

type RefundActor struct {
	ID                  uint64
	Trace, Request, Key string
}

func RefundAudit(a RefundActor, id int64, module, action, no, reason, scenario string) (Payload, error) {
	actor := contract.ID(strconv.FormatUint(a.ID, 10))
	snapshot := map[string]string{"refund_no": no}
	if scenario != "" {
		snapshot["scenario"] = scenario
	}
	after, e := json.Marshal(snapshot)
	return Payload{OperatorType: "ADMIN", OperatorID: &actor, Module: module, Action: action, TargetType: "RefundOperation", TargetID: contract.ID(strconv.FormatInt(id, 10)), RequestID: a.Request, Reason: reason, After: after}, e
}
func validRefund(p Payload) bool {
	var v map[string]string
	if string(p.Before) != "null" || strings.TrimSpace(p.Reason) == "" || json.Unmarshal(p.After, &v) != nil || len(v["refund_no"]) != 32 || strings.Trim(v["refund_no"], "0123456789abcdef") != "" {
		return false
	}
	switch p.Action {
	case "refund.approve", "refund.reject":
		return p.Module == "order" && len(v) == 1
	case "refund.query", "refund.retry":
		return p.Module == "payment" && len(v) == 1
	case "refund.mock.trigger":
		switch v["scenario"] {
		case "SUCCESS", "FAILURE", "UNKNOWN", "DROP", "DELAY", "DUPLICATE", "OUT_OF_ORDER":
			return p.Module == "payment" && len(v) == 2
		}
	}
	return false
}

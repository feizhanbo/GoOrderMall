package riskhttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"ordersys/internal/modules/risk/api"
	"ordersys/internal/shared/contract"
	"strconv"
	"time"
)

// Reject writes the existing envelope and never includes an infrastructure error.
// Returns false only when the caller may continue its business use case.
func Reject(w http.ResponseWriter, d api.Decision, err error, requestID string) bool {
	code := d.Code
	status := http.StatusTooManyRequests
	message := "请求过于频繁"
	if err != nil {
		code = "SYSTEM_BUSY"
		status = 503
		message = "系统繁忙"
		if errors.Is(err, api.InvalidInput) {
			code = "VALIDATION_ERROR"
			status = 400
			message = "请求参数错误"
		}
	} else if code == "" {
		return false
	} else if code == "RISK_REJECTED" {
		status = 403
		message = "请求被拒绝"
	} else if code != "RATE_LIMITED" {
		code = "SYSTEM_BUSY"
		status = 503
		message = "系统繁忙"
	}
	if code == "RATE_LIMITED" {
		seconds := (d.RetryAfter + time.Second - 1) / time.Second
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.FormatInt(int64(seconds), 10))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(contract.Failure{Code: code, Message: message, Details: map[string]interface{}{}, RequestID: requestID, Timestamp: contract.Timestamp{Time: time.Now().UTC()}})
	return true
}

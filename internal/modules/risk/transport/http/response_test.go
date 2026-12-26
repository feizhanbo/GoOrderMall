package riskhttp

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"ordersys/internal/modules/risk/api"
	"testing"
	"time"
)

func TestErrorsAndRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		d           api.Decision
		e           error
		status      int
		code, retry string
	}{
		{api.Decision{Code: "RATE_LIMITED", RetryAfter: time.Millisecond * 1001}, nil, 429, "RATE_LIMITED", "2"},
		{api.Decision{Code: "RISK_REJECTED"}, nil, 403, "RISK_REJECTED", ""},
		{api.Decision{}, errors.New("secret infrastructure details"), 503, "SYSTEM_BUSY", ""},
		{api.Decision{}, api.InvalidInput, 400, "VALIDATION_ERROR", ""},
	} {
		w := httptest.NewRecorder()
		if !Reject(w, tc.d, tc.e, "req") {
			t.Fatal("not rejected")
		}
		var body struct {
			Code    string                 `json:"code"`
			Message string                 `json:"message"`
			Details map[string]interface{} `json:"details"`
		}
		if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil {
			t.Fatal(e)
		}
		if w.Code != tc.status || body.Code != tc.code || len(body.Details) != 0 || w.Header().Get("Retry-After") != tc.retry || body.Message == "secret infrastructure details" {
			t.Fatal(w.Body.String(), w.Code)
		}
	}
	w := httptest.NewRecorder()
	if Reject(w, api.Decision{}, nil, "req") || w.Body.Len() != 0 {
		t.Fatal("allowed request wrote response")
	}
}

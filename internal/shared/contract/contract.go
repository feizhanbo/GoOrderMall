// Package contract contains transport-independent public protocol values.
package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

type ID string
type Money uint64

func (id *ID) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '"' {
		return errors.New("ID must be a JSON string")
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*id = ID(value)
	return nil
}

func Add(a, b uint64) (uint64, error) {
	if b > math.MaxUint64-a {
		return 0, errors.New("unsigned overflow")
	}
	return a + b, nil
}
func Sub(a, b uint64) (uint64, error) {
	if b > a {
		return 0, errors.New("unsigned underflow")
	}
	return a - b, nil
}
func Multiply(a, b uint64) (uint64, error) {
	if b != 0 && a > math.MaxUint64/b {
		return 0, errors.New("unsigned overflow")
	}
	return a * b, nil
}
func AddSigned(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, errors.New("signed overflow")
	}
	return a + b, nil
}

// Timestamp normalizes output to UTC milliseconds. Zero is not a wire timestamp.
type Timestamp struct{ time.Time }

func (t Timestamp) MarshalJSON() ([]byte, error) {
	if t.IsZero() || t.Year() < 1 || t.Year() > 9999 {
		return nil, errors.New("invalid timestamp")
	}
	return json.Marshal(t.UTC().Truncate(time.Millisecond).Format("2006-01-02T15:04:05.000Z"))
}
func (t *Timestamp) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return fmt.Errorf("timestamp: %w", err)
	}
	if parsed.IsZero() {
		return errors.New("zero timestamp")
	}
	t.Time = parsed.UTC().Truncate(time.Millisecond)
	return nil
}

type Success[T any] struct {
	Code      string    `json:"code"`
	Message   string    `json:"message"`
	Data      T         `json:"data"`
	RequestID string    `json:"request_id"`
	Timestamp Timestamp `json:"timestamp"`
}

func OK[T any](data T, requestID string, at time.Time) Success[T] {
	return Success[T]{"OK", "success", data, requestID, Timestamp{at}}
}

type Failure struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Details   map[string]any `json:"details"`
	RequestID string         `json:"request_id"`
	Timestamp Timestamp      `json:"timestamp"`
}

// CommonError carries a stable code, never a raw error message to the client.
type CommonError string

func (e CommonError) Error() string { return string(e) }
func ErrorResponse(err error, requestID string, at time.Time) (int, Failure) {
	code := "INTERNAL_ERROR"
	var common CommonError
	if errors.As(err, &common) {
		code = string(common)
	}
	status, message := commonStatus(code)
	if status == 500 {
		code = "INTERNAL_ERROR"
	}
	return status, Failure{code, message, map[string]any{}, requestID, Timestamp{at}}
}
func commonStatus(code string) (int, string) {
	switch code {
	case "VALIDATION_ERROR":
		return 400, "请求参数错误"
	case "UNAUTHORIZED":
		return 401, "未认证"
	case "FORBIDDEN":
		return 403, "无权限"
	case "RESOURCE_NOT_FOUND":
		return 404, "资源不存在"
	case "IDEMPOTENCY_CONFLICT":
		return 409, "幂等请求冲突"
	case "RATE_LIMITED":
		return 429, "请求过于频繁"
	case "DEPENDENCY_TIMEOUT":
		return 504, "依赖超时"
	case "SYSTEM_BUSY":
		return 503, "系统繁忙"
	default:
		return 500, "内部错误"
	}
}

type Page[T any] struct {
	Items    []T    `json:"items"`
	Page     uint64 `json:"page"`
	PageSize uint64 `json:"page_size"`
	Total    uint64 `json:"total"`
}

// Nil means omitted; an explicit zero is invalid. A maximum is required from the caller.
func Pagination(page, size *uint64, maximum uint64) (p, s, offset uint64, err error) {
	p, s = 1, 20
	if page != nil {
		p = *page
	}
	if size != nil {
		s = *size
	}
	if p == 0 || s == 0 || maximum == 0 || s > maximum {
		return 0, 0, 0, errors.New("invalid pagination")
	}
	offset, err = Multiply(p-1, s)
	return
}

// Package logger provides a small Go 1.20-compatible JSON log sink.
package logger

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"time"
)

type Logger struct {
	sink    *log.Logger
	service string
	level   int
}

func levelValue(level string) int {
	switch level {
	case "debug":
		return 0
	case "info":
		return 1
	case "warn":
		return 2
	default:
		return 3
	}
}

func New(out io.Writer, level, service string) *Logger {
	return &Logger{sink: log.New(out, "", 0), level: levelValue(level), service: service}
}

func (l *Logger) Log(level, message string, fields map[string]interface{}) {
	if levelValue(level) < l.level {
		return
	}
	record := make(map[string]interface{}, len(fields)+4)
	for key, value := range fields {
		record[key] = value
	}
	record["time"] = time.Now().UTC().Format(time.RFC3339Nano)
	record["level"] = level
	record["service"] = l.service
	record["message"] = message
	b, err := json.Marshal(record)
	if err != nil {
		// Never dump an unencodable payload: it could contain sensitive values.
		b, _ = json.Marshal(map[string]string{"time": time.Now().UTC().Format(time.RFC3339Nano), "level": "error", "service": l.service, "message": "log encoding failed"})
	}
	// log.Logger serializes each complete record, including concurrent requests.
	if err := l.sink.Output(2, string(b)); err != nil {
		fmt.Fprintln(os.Stderr, "ordersys: log output failed:", err)
	}
}

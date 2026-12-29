package infrastructure

import (
	"context"
	_ "embed"
	"fmt"
	redis "github.com/redis/go-redis/v9"
	"ordersys/internal/modules/risk/api"
	"ordersys/internal/modules/risk/application"
	"time"
)

//go:embed check.lua
var checkLua string

//go:embed record.lua
var recordLua string

type Counter struct {
	Client *redis.Client
	Prefix string
}

func (c Counter) keys(h application.Subjects, id string) []string {
	return []string{c.Prefix + "ip:" + h.IP, c.Prefix + "register:" + h.IP, c.Prefix + "fail:" + h.Account, c.Prefix + "cool:" + h.Account, c.Prefix + "attempt:" + id}
}
func result(v interface{}, e error) (string, time.Duration, error) {
	if e != nil {
		return "", 0, e
	}
	a, ok := v.([]interface{})
	if !ok || len(a) != 2 {
		return "", 0, fmt.Errorf("invalid risk counter response")
	}
	rule, ok := a[0].(string)
	if !ok {
		return "", 0, fmt.Errorf("invalid risk counter code")
	}
	ms, ok := a[1].(int64)
	if !ok || ms < 0 || ms > 3600000 {
		return "", 0, fmt.Errorf("invalid risk counter duration")
	}
	return rule, time.Duration(ms) * time.Millisecond, nil
}
func (c Counter) Check(ctx context.Context, in api.Input, h application.Subjects, id string) (string, time.Duration, error) {
	keys := c.keys(h, id)
	if in.Scene == "SECKILL" {
		prefix := fmt.Sprintf("%sseckill:{%d}:", c.Prefix, in.SessionID)
		keys = []string{prefix + "ip:" + h.IP, fmt.Sprintf("%suser:%d", prefix, in.UserID)}
		id = fmt.Sprintf("%d:%s", in.UserID, in.RequestKey)
	}
	if in.Scene == "ORDER_CREATE" {
		keys = []string{c.Prefix + "order:ip:" + h.IP, fmt.Sprintf("%sorder:user:%d", c.Prefix, h.UserID)}
	}
	return result(c.Client.Eval(ctx, checkLua, keys, in.Scene, id, application.Binding(in, h)).Result())
}
func (c Counter) Record(ctx context.Context, in api.Input, h application.Subjects, id string, success bool) (string, time.Duration, error) {
	v := 0
	if success {
		v = 1
	}
	return result(c.Client.Eval(ctx, recordLua, c.keys(h, id), v, id, application.Binding(in, h)).Result())
}

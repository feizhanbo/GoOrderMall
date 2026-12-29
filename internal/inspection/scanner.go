// Package inspection coordinates read-only module APIs. It cannot repair business records.
package inspection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	inv "ordersys/internal/modules/inventory/api"
	level "ordersys/internal/modules/level/api"
	order "ordersys/internal/modules/order/api"
	payment "ordersys/internal/modules/payment/api"
	point "ordersys/internal/modules/point/api"
	"sort"
	"time"
)

type Cursor struct {
	Stream                string
	After, Version, Issue uint64
	Rule                  string
}
type Observation struct {
	Source                   uint64
	Rule, Biz, Owner, Advice string
	Evidence                 json.RawMessage
	Failed, Immediate        bool
}
type Journal interface {
	Due(context.Context, string) (Cursor, bool, error)
	CommitPage(context.Context, Cursor, uint64, []Observation) error
}
type Scanner struct {
	Levels    level.Inspector
	Points    point.InspectionReader
	Inventory inv.InspectionReader
	Orders    order.InspectionReader
	Payments  payment.InspectionReader
	Journal   Journal
	Timeout   time.Duration
	Log       interface {
		Log(string, string, map[string]any)
	}
}

const pageSize = 32

func (s Scanner) Once(ctx context.Context, stream string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	cursor, ok, e := s.Journal.Due(ctx, stream)
	if e != nil || !ok {
		return false, e
	}
	limit := pageSize
	if cursor.Issue != 0 {
		limit = 1
	}
	var obs []Observation
	var last uint64
	count := 0
	switch stream {
	case "level":
		page, e := s.Levels.LevelPage(ctx, cursor.After, limit)
		if e != nil {
			return false, e
		}
		count = len(page)
		for _, v := range page {
			last = v.ID
			raw, e := json.Marshal(v)
			if e != nil {
				return false, e
			}
			obs = append(obs, Observation{v.ID, "LEVEL_LEDGER", fmt.Sprint(v.User), "level", "核对净实付、贡献流水及生效版本", raw, !v.Valid, false})
		}
	case "point":
		page, e := s.Points.PointPage(ctx, cursor.After, limit)
		if e != nil {
			return false, e
		}
		count = len(page)
		for _, v := range page {
			last = v.ID
			raw, e := json.Marshal(v)
			if e != nil {
				return false, e
			}
			obs = append(obs, Observation{v.ID, "POINT_LEDGER", fmt.Sprint(v.User), "point", "核对账户及积分流水，禁止改写历史", raw, !v.Valid, false})
		}
	case "inventory":
		page, e := s.Inventory.InventoryPage(ctx, cursor.After, limit)
		if e != nil {
			return false, e
		}
		count = len(page)
		for _, v := range page {
			last = v.ID
			raw, e := json.Marshal(v)
			if e != nil {
				return false, e
			}
			obs = append(obs, Observation{v.ID, "STOCK_LEDGER", fmt.Sprintf("%s/%d", v.Warehouse, v.SKU), "inventory", "核查库存变动流水及调整单，禁止直接修改历史记录", raw, !v.Valid, false})
		}
	case "order":
		page, e := s.Orders.OrderPage(ctx, cursor.After, limit)
		if e != nil {
			return false, e
		}
		count = len(page)
		nos := make([]string, 0, count)
		for _, v := range page {
			nos = append(nos, v.No)
		}
		facts, e := s.Payments.PaymentFacts(ctx, nos)
		if e != nil {
			return false, e
		}
		for _, v := range page {
			last = v.ID
			checks, e := compare(v, facts[v.No])
			if e != nil {
				return false, e
			}
			obs = append(obs, checks...)
		}
	default:
		return false, errors.New("unknown inspection stream")
	}
	if cursor.Issue != 0 {
		if last != cursor.After+1 {
			return false, errors.New("inspection source unavailable")
		}
		for _, v := range obs {
			if v.Rule == cursor.Rule {
				return true, s.Journal.CommitPage(ctx, cursor, 0, []Observation{v})
			}
		}
		return false, errors.New("inspection rule unavailable")
	}
	if count < limit {
		last = 0
	}
	e = s.Journal.CommitPage(ctx, cursor, last, obs)
	if e == nil && s.Log != nil {
		for _, v := range obs {
			if v.Failed && v.Immediate {
				s.Log.Log("warn", "long-running order", map[string]any{"rule": v.Rule, "order_no": v.Biz})
			}
		}
	}
	return last != 0, e
}

func compare(v order.OrderCheck, p payment.PaymentCheck) ([]Observation, error) {
	failed := false
	var conflicts []payment.PaymentAmount
	for _, a := range p.Attempts {
		if a.Amount != v.Amount || a.Currency != v.Currency || a.Status == "SUCCEEDED" && a.Paid != a.Amount || a.Status != "SUCCEEDED" && a.Paid != 0 {
			conflicts = append(conflicts, a)
		}
	}
	sort.Slice(conflicts, func(i, j int) bool { return conflicts[i].No < conflicts[j].No })
	winner, found := p.Attempts[v.Winner]
	if v.Winner != "" || v.Paid > 0 || v.Status == "PAID" || v.Status == "REFUNDING" || v.Status == "REFUNDED" || v.Status == "PARTIALLY_REFUNDED" {
		failed = !found || winner.Status != "SUCCEEDED" || winner.Paid != v.Paid || v.Paid != v.Amount
	}
	badRefund := v.Refunded > v.Paid || v.Held > v.Paid-v.Refunded || v.Refunded != v.Settled || v.Refunded != p.Refunded
	raw, e := json.Marshal(struct {
		Order     order.OrderCheck
		Winner    payment.PaymentAmount
		Conflicts []payment.PaymentAmount
		Refunded  uint64
	}{v, winner, conflicts, p.Refunded})
	if e != nil {
		return nil, e
	}
	return []Observation{
		{v.ID, "LONG_CREATING", v.No, "order", "按订单号核实预占并检查创建恢复任务", raw, v.Status == "CREATING" && v.AgeMS >= 300000, true},
		{v.ID, "LONG_CLOSING", v.No, "order", "按原号查证支付与退款，结果未知不得释放库存", raw, v.Status == "CLOSING" && v.AgeMS >= 1800000, true},
		{v.ID, "PAYMENT_AMOUNT", v.No, "payment", "核对支付金额、币种及有效交易，查阅原号对账记录", raw, failed || len(conflicts) > 0, false},
		{v.ID, "REFUND_TOTAL", v.No, "payment", "核对售后明细和成功退款累计，排除系统异常退款", raw, badRefund, false},
	}, nil
}

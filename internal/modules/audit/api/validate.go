package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"ordersys/internal/shared/event"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var ErrInvalid = errors.New("invalid audit contract")

func ID(v string) bool {
	n, e := strconv.ParseUint(v, 10, 64)
	return e == nil && n > 0 && strconv.FormatUint(n, 10) == v
}
func Decode(e event.Envelope) (Payload, error) {
	var p Payload
	if !utf8.Valid(e.Payload) || !uniqueJSON(e.Payload) {
		return p, ErrInvalid
	}
	if e.Validate() != nil || e.EventType != "AdminOperationRecorded" || e.EventVersion != 1 {
		return p, ErrInvalid
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(e.Payload, &fields) != nil || len(fields) != 10 {
		return p, ErrInvalid
	}
	for _, k := range []string{"operator_type", "operator_id", "module", "action", "target_type", "target_id", "reason", "request_id", "before_data", "after_data"} {
		if _, ok := fields[k]; !ok {
			return p, ErrInvalid
		}
	}
	d := json.NewDecoder(bytes.NewReader(e.Payload))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(interface{})) != io.EOF {
		return p, ErrInvalid
	}
	if p.Module != e.Producer || p.TargetType != e.AggregateType || p.TargetID != e.AggregateID || !ID(string(p.TargetID)) || !utf8.ValidString(p.Reason) || len([]rune(p.Reason)) < 1 || len([]rune(p.Reason)) > 512 || len(p.RequestID) < 1 || len(p.RequestID) > 64 {
		return p, ErrInvalid
	}
	if p.OperatorType == "BOOTSTRAP" {
		if p.OperatorID != nil || p.Action != "admin.create" || p.Module != "admin" {
			return p, ErrInvalid
		}
	} else if p.OperatorType != "ADMIN" || p.OperatorID == nil || !ID(string(*p.OperatorID)) {
		return p, ErrInvalid
	}
	if p.Module == "admin" {
		reasons := map[string][]string{"admin.create": {"初始化管理员", "创建管理员"}, "admin.roles.set": {"调整管理员角色"}, "admin.status.set": {"启用管理员", "停用管理员", "锁定管理员"}}
		valid := false
		for _, v := range reasons[p.Action] {
			if v == p.Reason {
				valid = true
			}
		}
		if !valid {
			return p, ErrInvalid
		}
	}
	if p.Module == "level" || p.Action == "level.publish" || p.TargetType == "LevelRuleVersion" {
		var snap map[string]string
		if p.Module != "level" || p.Action != "level.publish" || p.TargetType != "LevelRuleVersion" || p.OperatorType != "ADMIN" || strings.TrimSpace(p.Reason) == "" || len([]rune(p.Reason)) > 500 || string(p.Before) != "null" || json.Unmarshal(p.After, &snap) != nil || len(snap) != 1 || snap["version"] != string(p.TargetID) {
			return p, ErrInvalid
		}
		return p, nil
	}
	if p.Module == "seckill" || strings.HasPrefix(p.Action, "seckill.") || strings.HasPrefix(p.TargetType, "Seckill") {
		var after map[string]string
		if p.Module != "seckill" || p.OperatorType != "ADMIN" || strings.TrimSpace(p.Reason) == "" || utf8.RuneCountInString(p.Reason) > 500 || string(p.Before) != "null" || json.Unmarshal(p.After, &after) != nil || len(after) != 1 || !ID(after["version"]) {
			return p, ErrInvalid
		}
		switch p.Action {
		case "seckill.create", "seckill.edit", "seckill.publish", "seckill.disable":
			if p.TargetType != "SeckillActivity" {
				return p, ErrInvalid
			}
		case "seckill.session":
			if p.TargetType != "SeckillSession" {
				return p, ErrInvalid
			}
		default:
			return p, ErrInvalid
		}
		return p, nil
	}
	if p.Action == "inspection.recheck" || p.TargetType == "InspectionReview" {
		var snap map[string]string
		if p.Action != "inspection.recheck" || p.TargetType != "InspectionReview" || p.Module != "tasks" || p.OperatorType != "ADMIN" || strings.TrimSpace(p.Reason) == "" || utf8.RuneCountInString(p.Reason) > 500 || string(p.Before) != "null" || json.Unmarshal(p.After, &snap) != nil || len(snap) != 1 || !ID(snap["issue_id"]) {
			return p, ErrInvalid
		}
		return p, nil
	}
	if p.Module == "tasks" || p.Action == "task.retry" || p.TargetType == "TaskRetry" {
		var snap map[string]string
		if p.Module != "tasks" || p.Action != "task.retry" || p.TargetType != "TaskRetry" || p.OperatorType != "ADMIN" || strings.TrimSpace(p.Reason) == "" || utf8.RuneCountInString(p.Reason) > 500 || string(p.Before) != "null" || json.Unmarshal(p.After, &snap) != nil || len(snap) != 1 || !taskNumber.MatchString(snap["task_no"]) {
			return p, ErrInvalid
		}
		return p, nil
	}
	if p.TargetType == "RefundOperation" {
		if !validRefund(p) {
			return p, ErrInvalid
		}
		return p, nil
	}
	if p.Module == "payment" {
		var snapshot map[string]string
		if p.Action != "payment.mock.trigger" || p.TargetType != "MockPaymentOperation" || string(p.Before) != "null" || strings.TrimSpace(p.Reason) == "" || json.Unmarshal(p.After, &snapshot) != nil || len(snapshot) != 2 || len(snapshot["payment_no"]) != 32 || strings.Trim(snapshot["payment_no"], "0123456789abcdef") != "" {
			return p, ErrInvalid
		}
		switch snapshot["scenario"] {
		case "SUCCESS", "FAILURE", "UNKNOWN", "DELAY", "DROP", "DUPLICATE", "OUT_OF_ORDER", "DOUBLE_CHARGE":
			return p, nil
		}
		return p, ErrInvalid
	}
	if p.Module == "inventory" {
		var snapshot map[string]json.RawMessage
		var no string
		if p.Action != "inventory.adjust" || p.TargetType != "InventoryAdjustment" || string(p.Before) != "null" || json.Unmarshal(p.After, &snapshot) != nil || len(snapshot) != 1 || json.Unmarshal(snapshot["adjustment_no"], &no) != nil || strings.TrimSpace(no) != no || no == "" || utf8.RuneCountInString(no) > 64 || strings.TrimSpace(p.Reason) == "" {
			return p, ErrInvalid
		}
		return p, nil
	}
	expected := map[string]string{"admin.create": "Admin", "admin.roles.set": "Admin", "admin.status.set": "Admin", "category.create": "Category", "category.update": "Category", "product.create": "Product", "product.update": "Product", "product.publish": "Product", "product.unpublish": "Product", "sku.create": "SKU", "sku.update": "SKU"}
	if expected[p.Action] != p.TargetType || (p.TargetType == "Admin" && p.Module != "admin") || (p.TargetType != "Admin" && p.Module != "product") {
		return p, ErrInvalid
	}
	for _, raw := range []json.RawMessage{p.Before, p.After} {
		if len(raw) == 0 {
			return p, ErrInvalid
		}
		if string(raw) == "null" {
			continue
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil || m == nil {
			return p, ErrInvalid
		}
		if !snapshotValid(p.TargetType, m) {
			return p, ErrInvalid
		}
		for k := range m {
			if p.Module == "admin" && k != "roles" && k != "account_status" {
				return p, ErrInvalid
			}
		}
	}
	return p, nil
}

func uniqueJSON(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	var walk func() bool
	walk = func() bool {
		t, e := d.Token()
		if e != nil {
			return false
		}
		if delim, ok := t.(json.Delim); ok {
			switch delim {
			case '{':
				seen := map[string]bool{}
				for d.More() {
					k, e := d.Token()
					if e != nil {
						return false
					}
					name, ok := k.(string)
					if !ok || seen[name] {
						return false
					}
					seen[name] = true
					if !walk() {
						return false
					}
				}
				end, e := d.Token()
				return e == nil && end == json.Delim('}')
			case '[':
				for d.More() {
					if !walk() {
						return false
					}
				}
				end, e := d.Token()
				return e == nil && end == json.Delim(']')
			default:
				return false
			}
		}
		return true
	}
	if !walk() {
		return false
	}
	_, e := d.Token()
	return e == io.EOF
}
func snapshotValid(target string, m map[string]json.RawMessage) bool {
	allowed := map[string]string{"Admin": "roles account_status", "Category": "name parent_id category_code sort_order status", "Product": "category_id name subtitle description images status", "SKU": "sku_code sku_name attributes sale_price market_price currency weight_gram status"}
	for k, raw := range m {
		if !strings.Contains(" "+allowed[target]+" ", " "+k+" ") {
			return false
		}
		nullable := k == "parent_id" || k == "subtitle" || k == "description" || k == "attributes" || k == "weight_gram"
		if string(raw) == "null" {
			if nullable {
				continue
			}
			return false
		}
		var str string
		_ = json.Unmarshal(raw, &str)
		switch k {
		case "category_id", "parent_id":
			if !ID(str) {
				return false
			}
		case "name", "subtitle", "description", "sku_code", "sku_name", "category_code":
			max := map[string]int{"name": 128, "subtitle": 512, "description": 65535, "sku_code": 64, "sku_name": 255, "category_code": 64}[k]
			if target == "Product" && k == "name" {
				max = 255
			}
			if json.Unmarshal(raw, &str) != nil || len([]rune(str)) > max || (str == "" && k != "description") || (k == "description" && len(str) > 65535) {
				return false
			}
		case "account_status":
			if str != "NORMAL" && str != "DISABLED" && str != "LOCKED" {
				return false
			}
		case "status":
			if target == "Product" {
				if str != "DRAFT" && str != "ON_SALE" {
					return false
				}
			} else if str != "ENABLED" && str != "DISABLED" {
				return false
			}
		case "roles":
			var roles []string
			if json.Unmarshal(raw, &roles) != nil || len(roles) > 4 {
				return false
			}
			seen := map[string]bool{}
			for _, r := range roles {
				if seen[r] || (r != "SUPER_ADMIN" && r != "INVENTORY_OPERATOR" && r != "PRODUCT_OPERATOR" && r != "AUDITOR") {
					return false
				}
				seen[r] = true
			}
		case "sale_price", "market_price", "weight_gram":
			var n uint64
			if json.Unmarshal(raw, &n) != nil || (k == "sale_price" && n == 0) || (k == "weight_gram" && n > 4294967295) {
				return false
			}
		case "sort_order":
			var n int32
			if json.Unmarshal(raw, &n) != nil {
				return false
			}
		case "currency":
			if str != "CNY" {
				return false
			}
		case "attributes":
			var attrs map[string]string
			if json.Unmarshal(raw, &attrs) != nil {
				return false
			}
			for _, v := range attrs {
				if len([]rune(v)) < 1 || len([]rune(v)) > 255 {
					return false
				}
			}
		case "images":
			var images []string
			if json.Unmarshal(raw, &images) != nil || len(images) > 9 {
				return false
			}
			for _, v := range images {
				u, e := url.Parse(v)
				if e != nil || u.Scheme != "https" || u.Host == "" || len([]rune(v)) > 512 {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

var taskNumber = regexp.MustCompile("^[TO][1-9][0-9]{0,19}$")

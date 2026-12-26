//go:build integration

package integration

import (
	"database/sql"
	"errors"
	"fmt"
	driver "github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
	"ordersys/test/support"
	"os"
	"regexp"
	"strings"
	"testing"
)

type field struct {
	Name     string         `db:"COLUMN_NAME"`
	Type     string         `db:"DATA_TYPE"`
	Nullable string         `db:"IS_NULLABLE"`
	Default  sql.NullString `db:"COLUMN_DEFAULT"`
	Extra    string         `db:"EXTRA"`
}

func seed(t *testing.T, db *sqlx.DB, table string, overrides map[string]string) string {
	t.Helper()
	var fields []field
	if e := db.Select(&fields, "SELECT COLUMN_NAME,DATA_TYPE,IS_NULLABLE,COLUMN_DEFAULT,EXTRA FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? ORDER BY ORDINAL_POSITION", table); e != nil {
		t.Fatal(e)
	}
	var names, values []string
	for _, f := range fields {
		value, override := overrides[f.Name]
		if !override {
			if strings.Contains(f.Extra, "auto_increment") || f.Default.Valid || f.Nullable == "YES" {
				continue
			}
			switch f.Type {
			case "bigint", "int", "tinyint":
				value = "1"
			case "datetime", "timestamp":
				value = "'2026-11-11 00:00:00.123'"
			case "json":
				value = "'{}'"
			default:
				value = "'fixture'"
			}
		}
		names = append(names, "`"+f.Name+"`")
		values = append(values, value)
	}
	return "INSERT INTO `" + table + "` (" + strings.Join(names, ",") + ") VALUES (" + strings.Join(values, ",") + ")"
}
func installDesign(t *testing.T, db *sqlx.DB) {
	t.Helper()
	b, e := os.ReadFile("../../docs/OrderSys 数据库详细设计方案.md")
	if e != nil {
		t.Fatal(e)
	}
	ss, e := support.DesignStatements(string(b))
	if e != nil {
		t.Fatal(e)
	}
	for i, s := range ss {
		if _, e = db.Exec(s); e != nil {
			t.Fatalf("DDL statement %d failed: %v", i+1, e)
		}
	}
}
func verifyRules(t *testing.T, db *sqlx.DB) {
	for _, table := range []string{"cart_main", "inventory_reservation", "inventory_adjustment", "order_main"} {
		var n int
		if e := db.Get(&n, "SELECT COUNT(*) FROM `"+table+"` WHERE id=1"); e != nil {
			t.Fatal(e)
		}
		if n == 0 {
			if _, e := db.Exec(seed(t, db, table, map[string]string{"id": "1"})); e != nil {
				t.Fatal(e)
			}
		}
	}

	t.Helper()
	cases := []struct{ table, column, bad string }{
		{"cart_item", "quantity", "0"}, {"inventory_stock", "total_stock", "1"}, {"inventory_adjustment_item", "delta", "0"}, {"inventory_reservation_item", "quantity", "0"}, {"inventory_seckill_quota", "total_quota", "2"}, {"order_item", "quantity", "0"}, {"outbox_events", "event_version", "0"}, {"outbox_events", "status", "'INVALID'"}, {"outbox_events", "status", "'PUBLISHING'"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprintf("rule_%d_%s", i, c.table), func(t *testing.T) {
			if _, e := db.Exec("DELETE FROM `" + c.table + "`"); e != nil {
				t.Fatal(e)
			}
			if _, e := db.Exec(seed(t, db, c.table, map[string]string{c.column: c.bad})); e == nil {
				t.Fatal("illegal insert accepted")
			} else {
				var server *driver.MySQLError
				if !errors.As(e, &server) || string(server.SQLState[:]) != "45000" {
					t.Fatal("wrong rejection reason", e)
				}
			}
			var count int
			if e := db.Get(&count, "SELECT COUNT(*) FROM `"+c.table+"`"); e != nil || count != 0 {
				t.Fatal(count, e)
			}
			if _, e := db.Exec(seed(t, db, c.table, nil)); e != nil {
				t.Fatal("valid insert", e)
			}
			var before, after string
			query := "SELECT CAST(`" + c.column + "` AS CHAR) FROM `" + c.table + "`"
			if e := db.Get(&before, query); e != nil {
				t.Fatal(e)
			}
			if _, e := db.Exec("UPDATE `" + c.table + "` SET `" + c.column + "`=" + c.bad); e == nil {
				t.Fatal("illegal update accepted")
			}
			if e := db.Get(&after, query); e != nil || before != after {
				t.Fatal("failed update changed original row")
			}
			if _, e := db.Exec("UPDATE `" + c.table + "` SET `" + c.column + "`=`" + c.column + "`"); e != nil {
				t.Fatal("valid update rejected", e)
			}
		})
	}
}
func TestConstraintRulesAndRestore(t *testing.T) {
	db, _ := database(t)
	installDesign(t, db)
	verifyRules(t, db)
	// Metadata schema export and row export are confined to the current scratch DB.
	restored, _ := database(t)
	var tables []string
	if e := db.Select(&tables, "SHOW TABLES"); e != nil {
		t.Fatal(e)
	}
	var ordered []string
	visited := map[string]bool{}
	visiting := map[string]bool{}
	var visit func(string)
	visit = func(table string) {
		if visited[table] {
			return
		}
		if visiting[table] {
			t.Fatal("cyclic schema dependency")
		}
		visiting[table] = true
		var parents []string
		if e := db.Select(&parents, "SELECT DISTINCT REFERENCED_TABLE_NAME FROM information_schema.key_column_usage WHERE table_schema=DATABASE() AND table_name=? AND REFERENCED_TABLE_NAME IS NOT NULL", table); e != nil {
			t.Fatal(e)
		}
		for _, parent := range parents {
			visit(parent)
		}
		visiting[table] = false
		visited[table] = true
		ordered = append(ordered, table)
	}
	for _, table := range tables {
		visit(table)
	}
	for _, table := range ordered {
		var name, ddl string
		if e := db.QueryRow("SHOW CREATE TABLE `"+table+"`").Scan(&name, &ddl); e != nil {
			t.Fatal(e)
		}
		if _, e := restored.Exec(ddl); e != nil {
			t.Fatal(e)
		}
		rows, e := db.Queryx("SELECT * FROM `" + table + "`")
		if e != nil {
			t.Fatal(e)
		}
		columns, e := rows.Columns()
		if e != nil {
			t.Fatal(e)
		}
		for rows.Next() {
			values, e := rows.SliceScan()
			if e != nil {
				t.Fatal(e)
			}
			quoted := make([]string, len(columns))
			marks := make([]string, len(columns))
			for i, col := range columns {
				quoted[i] = "`" + col + "`"
				marks[i] = "?"
			}
			if _, e = restored.Exec("INSERT INTO `"+table+"` ("+strings.Join(quoted, ",")+") VALUES ("+strings.Join(marks, ",")+")", values...); e != nil {
				t.Fatal(e)
			}
		}
		if e = rows.Err(); e != nil {
			t.Fatal(e)
		}
		rows.Close()
	}
	var triggers []struct {
		Name string `db:"TRIGGER_NAME"`
		Mode string `db:"SQL_MODE"`
	}
	if e := db.Select(&triggers, "SELECT TRIGGER_NAME,SQL_MODE FROM information_schema.triggers WHERE trigger_schema=DATABASE()"); e != nil {
		t.Fatal(e)
	}
	if len(triggers) != 14 {
		t.Fatal("incomplete trigger export")
	}
	definer := regexp.MustCompile("(?i)DEFINER=`[^`]+`@`[^`]+`\\s+")
	for _, trigger := range triggers {
		if !strings.Contains(trigger.Mode, "STRICT_TRANS_TABLES") {
			t.Fatal("trigger SQL mode")
		}
		row := map[string]interface{}{}
		if e := db.QueryRowx("SHOW CREATE TRIGGER `" + trigger.Name + "`").MapScan(row); e != nil {
			t.Fatal(e)
		}
		raw := row["SQL Original Statement"]
		var ddl string
		switch v := raw.(type) {
		case []byte:
			ddl = string(v)
		case string:
			ddl = v
		default:
			t.Fatal("missing trigger SQL")
		}
		ddl = definer.ReplaceAllString(ddl, "")
		if _, e := restored.Exec(ddl); e != nil {
			t.Fatal(e)
		}
	}
	var restoredCount int
	if e := restored.Get(&restoredCount, "SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema=DATABASE()"); e != nil || restoredCount != 14 {
		t.Fatal("restore trigger count", e)
	}
	verifyRules(t, restored)
}

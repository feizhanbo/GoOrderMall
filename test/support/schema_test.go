package support

import (
	"os"
	"strings"
	"testing"
)

func TestDesignStatements(t *testing.T) {
	b, e := os.ReadFile("../../docs/OrderSys 数据库详细设计方案.md")
	if e != nil {
		t.Fatal(e)
	}
	statements, e := DesignStatements(string(b))
	if e != nil {
		t.Fatal(e)
	}
	tables, triggers := 0, 0
	for _, s := range statements {
		if strings.HasPrefix(s, "CREATE TABLE") {
			tables++
		} else {
			triggers++
			if !strings.Contains(s, "SIGNAL SQLSTATE '45000'") {
				t.Fatal(s)
			}
		}
	}
	if tables < 40 || triggers != 14 {
		t.Fatal(tables, triggers)
	}
	t.Logf("tables=%d triggers=%d", tables, triggers)
}
func TestRejectUnexpectedSQL(t *testing.T) {
	for _, sql := range []string{"DROP DATABASE ordersys;", "CREATE TABLE foo (x INT)", "DELIMITER !!"} {
		_, e := DesignStatements("### 23.2 Tables\n```sql\n" + sql + "\n```\n## 24. Tests")
		if e == nil {
			t.Fatal(sql)
		}
	}
}

//go:build integration

package integration

import (
	"context"
	"io"
	"ordersys/internal/platform/migrate"
	"os"
	"path/filepath"
	"testing"
)

func TestConstraintFailureWindows(t *testing.T) {
	db, _ := database(t)
	installDesign(t, db)
	if _, e := db.Exec(seed(t, db, "inventory_reservation", map[string]string{"id": "100"})); e != nil {
		t.Fatal(e)
	}
	// All inventory arithmetic stays within a single row update, including MaxUint64.
	insert := seed(t, db, "inventory_stock", map[string]string{"total_stock": "18446744073709551615", "available_stock": "18446744073709551615"})
	if _, e := db.Exec(insert); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec("UPDATE inventory_stock SET reserved_stock=1"); e == nil {
		t.Fatal("overflowing sum accepted")
	}
	if _, e := db.Exec("UPDATE inventory_stock SET available_stock=available_stock-1,reserved_stock=reserved_stock+1 WHERE available_stock>=1"); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(seed(t, db, "outbox_events", nil)); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec("UPDATE outbox_events SET status='PUBLISHING',locked_by='fixture',locked_until=UTC_TIMESTAMP(3)+INTERVAL 1 MINUTE"); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec("UPDATE outbox_events SET status='PUBLISHED'"); e == nil {
		t.Fatal("lease retained outside publishing")
	}
	if _, e := db.Exec("UPDATE outbox_events SET status='PUBLISHED',locked_by=NULL,locked_until=NULL"); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec("CREATE TABLE transaction_probe(id INT PRIMARY KEY) ENGINE=InnoDB"); e != nil {
		t.Fatal(e)
	}
	tx, e := db.Beginx()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tx.Exec("INSERT INTO transaction_probe VALUES(1)"); e != nil {
		t.Fatal(e)
	}
	if _, e = tx.Exec("UPDATE inventory_stock SET total_stock=0"); e == nil {
		t.Fatal("invalid statement accepted")
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	var count int
	if e = db.Get(&count, "SELECT COUNT(*) FROM transaction_probe"); e != nil || count != 0 {
		t.Fatal("whole transaction rollback", count, e)
	}
	// A failed multirow statement cannot leave its first valid row behind.
	if _, e = db.Exec("INSERT INTO inventory_reservation_item(reservation_id,sku_id,quantity,source_type) VALUES(100,100,1,'NORMAL'),(100,101,0,'NORMAL')"); e == nil {
		t.Fatal("invalid multirow statement accepted")
	}
	if e = db.Get(&count, "SELECT COUNT(*) FROM inventory_reservation_item"); e != nil || count != 0 {
		t.Fatal("partial multirow write", count, e)
	}
}
func TestFailedMigrationDiagnostic(t *testing.T) {
	db, _ := database(t)
	dir := t.TempDir()
	sql := "-- +goose NO TRANSACTION\n-- +goose Up\nCREATE TABLE partial_probe(id INT) ENGINE=InnoDB;\nINSERT INTO nonexistent_fnd003_table VALUES(1);\n-- +goose Down\nDROP TABLE partial_probe;\n"
	if e := os.WriteFile(filepath.Join(dir, "00001_failed.sql"), []byte(sql), 0600); e != nil {
		t.Fatal(e)
	}
	if e := migrate.Run(context.Background(), db.DB, dir, "up", io.Discard); e == nil {
		t.Fatal("migration failure hidden")
	}
	var count int
	if e := db.Get(&count, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='partial_probe'"); e != nil || count != 1 {
		t.Fatal("DDL partial state not observable", e)
	}
}

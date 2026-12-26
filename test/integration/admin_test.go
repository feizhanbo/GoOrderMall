//go:build integration

package integration

import (
	"context"
	"io"
	"ordersys/internal/modules/admin"
	adminapi "ordersys/internal/modules/admin/api"
	"ordersys/internal/platform/migrate"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdminMigration(t *testing.T) {
	db, _ := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, cmd := range []string{"up", "up", "down", "up"} {
		if err := migrate.Run(ctx, db.DB, "../../migrations", cmd, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.GetContext(ctx, &n, "SELECT COUNT(*) FROM admin_account"); err != nil || n != 0 {
		t.Fatal("must not seed administrator", err, n)
	}
	if err := db.GetContext(ctx, &n, "SELECT COUNT(*) FROM admin_role_permission"); err != nil || n != 13 {
		t.Fatal("permission matrix", err, n)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO admin_account(username,password_hash) VALUES('admin_test','test-only-hash')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO admin_account(username,password_hash) VALUES('admin_test','test-only-hash')"); err == nil {
		t.Fatal("duplicate username accepted")
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO admin_account_role(admin_id,role_code) VALUES(1,'UNKNOWN')"); err == nil {
		t.Fatal("unknown role accepted")
	}
}

func TestAdminManagementAndSessions(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	svc, e := admin.New(ctx, f.db.DB, []byte(strings.Repeat("a", 32)), f.svc, 10*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	credentials := adminapi.Credentials{Account: "root_admin", Password: "strong-password-123"}
	root, e := svc.Manage(ctx, "", adminapi.Change{Operation: "bootstrap", Credentials: credentials})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = svc.Manage(ctx, "", adminapi.Change{Operation: "bootstrap", Credentials: credentials}); e == nil {
		t.Fatal("second bootstrap")
	}
	tokens, e := svc.Login(ctx, credentials, adminapi.Meta{IP: "192.0.2.10", RequestID: "admin-test"})
	if e != nil {
		t.Fatal(e)
	}
	identity, e := svc.ResolveSession(ctx, tokens.AccessToken)
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.Authorize(ctx, identity, "admin.manage"); e != nil {
		t.Fatal(e)
	}
	id, _ := strconv.ParseUint(string(root.ID), 10, 64)
	if _, e = svc.Manage(ctx, tokens.AccessToken, adminapi.Change{Operation: "status-set", TargetID: id, Status: "DISABLED"}); e == nil {
		t.Fatal("disabled last super")
	}
	auditor, e := svc.Manage(ctx, tokens.AccessToken, adminapi.Change{Operation: "create", Credentials: adminapi.Credentials{Account: "audit_user", Password: "strong-password-456"}, Roles: []string{"AUDITOR"}})
	if e != nil {
		t.Fatal(e)
	}
	if len(auditor.Roles) != 1 || auditor.Roles[0] != "AUDITOR" {
		t.Fatal("roles")
	}
	var n int
	if e = f.db.Get(&n, "SELECT COUNT(*) FROM outbox_events WHERE event_type='AdminOperationRecorded'"); e != nil || n != 2 {
		t.Fatal("transactional audit", n, e)
	}
	rotated, e := svc.Refresh(ctx, tokens.RefreshToken, adminapi.Meta{IP: "192.0.2.10", RequestID: "refresh-test"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = svc.Refresh(ctx, tokens.RefreshToken, adminapi.Meta{IP: "192.0.2.10", RequestID: "refresh-test"}); e == nil {
		t.Fatal("replayed refresh")
	}
	if _, e = svc.ResolveSession(ctx, rotated.AccessToken); e == nil {
		t.Fatal("replay did not revoke")
	}
}

func TestAdminConcurrentBootstrapAndAuditRollback(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	svc, e := admin.New(ctx, f.db.DB, []byte(strings.Repeat("b", 32)), f.svc, 15*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	var successes int32
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Manage(ctx, "", adminapi.Change{Operation: "bootstrap", Credentials: adminapi.Credentials{Account: "first_admin", Password: "strong-password-123"}})
			if err == nil {
				atomic.AddInt32(&successes, 1)
			}
		}()
	}
	wg.Wait()
	if successes != 1 {
		t.Fatal("bootstrap successes", successes)
	}
	tokens, e := svc.Login(ctx, adminapi.Credentials{Account: "first_admin", Password: "strong-password-123"}, adminapi.Meta{IP: "192.0.2.20", RequestID: "rollback-test"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec("CREATE TRIGGER reject_admin_audit BEFORE INSERT ON outbox_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test failure'"); e != nil {
		t.Fatal(e)
	}
	_, e = svc.Manage(ctx, tokens.AccessToken, adminapi.Change{Operation: "create", Credentials: adminapi.Credentials{Account: "rollback_admin", Password: "strong-password-456"}, Roles: []string{"AUDITOR"}})
	if e == nil {
		t.Fatal("outbox failure ignored")
	}
	var n int
	if e = f.db.Get(&n, "SELECT COUNT(*) FROM admin_account WHERE username='rollback_admin'"); e != nil || n != 0 {
		t.Fatal("account not rolled back", n, e)
	}
	if _, e = f.db.Exec("DROP TRIGGER reject_admin_audit"); e != nil {
		t.Fatal(e)
	}
	auditor, e := svc.Manage(ctx, tokens.AccessToken, adminapi.Change{Operation: "create", Credentials: adminapi.Credentials{Account: "readonly_admin", Password: "strong-password-456"}, Roles: []string{"AUDITOR"}})
	if e != nil {
		t.Fatal(e)
	}
	a, e := svc.Login(ctx, adminapi.Credentials{Account: "readonly_admin", Password: "strong-password-456"}, adminapi.Meta{IP: "192.0.2.21", RequestID: "auditor-test"})
	if e != nil {
		t.Fatal(e)
	}
	identity, e := svc.ResolveSession(ctx, a.AccessToken)
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.Authorize(ctx, identity, "audit.read"); e != nil {
		t.Fatal(e)
	}
	if e = svc.Authorize(ctx, identity, "admin.manage"); e == nil {
		t.Fatal("auditor can manage")
	}
	id, _ := strconv.ParseUint(string(auditor.ID), 10, 64)
	if _, e = svc.Manage(ctx, tokens.AccessToken, adminapi.Change{Operation: "status-set", TargetID: id, Status: "LOCKED"}); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.ResolveSession(ctx, a.AccessToken); e == nil {
		t.Fatal("locked session active")
	}
}

func TestAdminRoleAndDisableRaces(t *testing.T) {
	f := newRisk(t)
	ctx := context.Background()
	svc, e := admin.New(ctx, f.db.DB, []byte(strings.Repeat("d", 32)), f.svc, 15*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	root, e := svc.Manage(ctx, "", adminapi.Change{Operation: "bootstrap", Credentials: adminapi.Credentials{Account: "race_root", Password: "strong-password-123"}})
	if e != nil {
		t.Fatal(e)
	}
	login := func(name string) adminapi.Tokens {
		v, e := svc.Login(ctx, adminapi.Credentials{Account: name, Password: "strong-password-123"}, adminapi.Meta{IP: "192.0.2.30", RequestID: "race-admin"})
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	a := login("race_root")
	other, e := svc.Manage(ctx, a.AccessToken, adminapi.Change{Operation: "create", Credentials: adminapi.Credentials{Account: "race_other", Password: "strong-password-123"}, Roles: []string{"AUDITOR"}})
	if e != nil {
		t.Fatal(e)
	}
	b := login("race_other")
	id, _ := svc.ResolveSession(ctx, b.AccessToken)
	if e = svc.Authorize(ctx, id, "admin.manage"); e == nil {
		t.Fatal("auditor manage")
	}
	otherID, _ := strconv.ParseUint(string(other.ID), 10, 64)
	rootID, _ := strconv.ParseUint(string(root.ID), 10, 64)
	if _, e = svc.Manage(ctx, a.AccessToken, adminapi.Change{Operation: "roles-set", TargetID: otherID, Roles: []string{"SUPER_ADMIN"}}); e != nil {
		t.Fatal(e)
	}
	if e = svc.Authorize(ctx, id, "admin.manage"); e != nil {
		t.Fatal("role not live", e)
	}
	var wg sync.WaitGroup
	var successful int32
	for _, c := range []struct {
		token string
		id    uint64
	}{{a.AccessToken, otherID}, {b.AccessToken, rootID}} {
		wg.Add(1)
		go func(token string, id uint64) {
			defer wg.Done()
			if _, e := svc.Manage(ctx, token, adminapi.Change{Operation: "status-set", TargetID: id, Status: "DISABLED"}); e == nil {
				atomic.AddInt32(&successful, 1)
			}
		}(c.token, c.id)
	}
	wg.Wait()
	if successful != 1 {
		t.Fatal("disable competition", successful)
	}
	var n int
	if e = f.db.Get(&n, "SELECT COUNT(*) FROM admin_account a JOIN admin_account_role r ON r.admin_id=a.id WHERE a.status='NORMAL' AND r.role_code='SUPER_ADMIN'"); e != nil || n != 1 {
		t.Fatal("last super invariant", n, e)
	}
}

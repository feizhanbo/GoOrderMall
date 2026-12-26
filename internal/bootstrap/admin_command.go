package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"ordersys/internal/config"
	"ordersys/internal/modules/admin"
	adminapi "ordersys/internal/modules/admin/api"
	"ordersys/internal/modules/risk"
	"ordersys/internal/platform/logger"
	"strconv"
	"strings"
)

func AdminCommand(ctx context.Context, args []string, out io.Writer, secret func(string) (string, error)) int {
	fail := func(code string) int { fmt.Fprintln(out, code); return 1 }
	flags := flag.NewFlagSet("admin", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "configuration")
	operation := flags.String("operation", "", "bootstrap/create/roles-set/status-set")
	account := flags.String("account", "", "account")
	target := flags.String("target-id", "", "target")
	roles := flags.String("roles", "", "comma-separated role set")
	status := flags.String("status", "", "status")
	if e := flags.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			fmt.Fprintln(out, "admin -config path -operation bootstrap|create|roles-set|status-set [-account name] [-target-id id] [-roles role,...] [-status NORMAL|DISABLED|LOCKED]")
			return 0
		}
		return fail("VALIDATION_ERROR")
	}
	if flags.NArg() != 0 || secret == nil {
		return fail("VALIDATION_ERROR")
	}
	change := adminapi.Change{Operation: *operation, Status: *status}
	if *roles != "" {
		change.Roles = strings.Split(*roles, ",")
	}
	switch *operation {
	case "bootstrap", "create":
		if *account == "" || *target != "" || *status != "" || (*operation == "bootstrap" && *roles != "") {
			return fail("VALIDATION_ERROR")
		}
	case "roles-set", "status-set":
		id, e := strconv.ParseUint(*target, 10, 64)
		if e != nil || id == 0 || strconv.FormatUint(id, 10) != *target || *account != "" {
			return fail("VALIDATION_ERROR")
		}
		change.TargetID = id
		if (*operation == "roles-set" && (*roles == "" || *status != "")) || (*operation == "status-set" && (*status == "" || *roles != "")) {
			return fail("VALIDATION_ERROR")
		}
	default:
		return fail("VALIDATION_ERROR")
	}
	cfg, e := config.Load(*path, "api")
	if e != nil {
		return fail("CONFIGURATION_ERROR")
	}
	if e = cfg.ValidateAdminCommand(); e != nil {
		return fail("CONFIGURATION_ERROR")
	}
	var token string
	if *operation != "bootstrap" {
		token, e = secret("Administrator access token: ")
		if e != nil {
			return fail("INPUT_ERROR")
		}
	}
	if *operation == "bootstrap" || *operation == "create" {
		password, e := secret("New password: ")
		if e != nil {
			return fail("INPUT_ERROR")
		}
		confirm, e := secret("Confirm password: ")
		if e != nil || password != confirm {
			return fail("INPUT_ERROR")
		}
		change.Credentials = adminapi.Credentials{Account: *account, Password: password}
	}
	var b [16]byte
	if _, e = rand.Read(b[:]); e != nil {
		return fail("SYSTEM_BUSY")
	}
	change.RequestID = hex.EncodeToString(b[:])
	deps, e := openDependencies(ctx, cfg)
	if e != nil {
		return fail("SYSTEM_BUSY")
	}
	defer deps.Close()
	r, e := risk.New(ctx, deps.db, deps.redis, []byte(cfg.Risk.HashKey), "ordersys:risk:", cfg.DependencyTimeout, logger.New(io.Discard, "info", "admin-command"))
	if e != nil {
		return fail("SYSTEM_BUSY")
	}
	svc, e := admin.New(ctx, deps.db, []byte(cfg.Admin.SigningKey), r, cfg.Admin.Timeout)
	if e != nil {
		return fail("SYSTEM_BUSY")
	}
	result, e := svc.Manage(ctx, token, change)
	if e != nil {
		var f *adminapi.Fault
		if errors.As(e, &f) {
			return fail(f.Code)
		}
		return fail("SYSTEM_BUSY")
	}
	fmt.Fprintf(out, "admin_id=%s request_id=%s\n", result.ID, change.RequestID)
	return 0
}

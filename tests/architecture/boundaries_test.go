package architecture_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/alpercandemir/reflexive-showcase/internal/platform"
	"github.com/jackc/pgx/v5/pgconn"
)

const modulePrefix = "github.com/alpercandemir/reflexive-showcase/"

func TestImportBoundaries(t *testing.T) {
	root, err := platform.FindRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}

	forbidden := map[string][]string{
		"internal/domain": {
			modulePrefix + "internal/orders",
			modulePrefix + "internal/payments",
			modulePrefix + "internal/provider",
			modulePrefix + "internal/platform",
			modulePrefix + "internal/httpapi",
			"github.com/jackc/pgx",
			"net/http",
		},
		"internal/platform": {
			modulePrefix + "internal/orders",
			modulePrefix + "internal/payments",
			modulePrefix + "internal/provider",
			modulePrefix + "internal/httpapi",
		},
		"internal/orders": {
			modulePrefix + "internal/payments",
			modulePrefix + "internal/provider",
			modulePrefix + "internal/httpapi",
		},
		"internal/payments": {
			modulePrefix + "internal/orders",
			modulePrefix + "internal/httpapi",
		},
		"internal/provider": {
			modulePrefix + "internal/orders",
			modulePrefix + "internal/payments",
			modulePrefix + "internal/httpapi",
			"github.com/jackc/pgx",
		},
		"internal/httpapi": {
			"github.com/jackc/pgx",
		},
	}

	fset := token.NewFileSet()
	for pkgDir, disallowed := range forbidden {
		absDir := filepath.Join(root, pkgDir)
		err := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return walkErr
			}
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range f.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range disallowed {
					if impPath == bad || strings.HasPrefix(impPath, bad+"/") {
						t.Errorf("architecture violation: %s imports forbidden package %s", relPath(root, path), impPath)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", pkgDir, err)
		}
	}
}

func TestNoFloatingPointMoneyInDomainModules(t *testing.T) {
	root, err := platform.FindRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}

	dirs := []string{
		"internal/domain",
		"internal/orders",
		"internal/payments",
		"internal/provider",
		"internal/httpapi",
	}

	fset := token.NewFileSet()
	for _, dir := range dirs {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return walkErr
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				ident, ok := n.(*ast.Ident)
				if ok && (ident.Name == "float32" || ident.Name == "float64") {
					pos := fset.Position(ident.Pos())
					t.Errorf("monetary invariant violation: floating-point type %s found at %s:%d", ident.Name, relPath(root, path), pos.Line)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
}

func TestDependencyAllowlist(t *testing.T) {
	root, err := platform.FindRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}

	allowedDirect := map[string]bool{
		"github.com/jackc/pgx/v5": true,
	}

	raw, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	inRequire := false
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "require (") {
			inRequire = true
			continue
		}
		if inRequire && trimmed == ")" {
			inRequire = false
			continue
		}
		if strings.Contains(trimmed, "// indirect") || trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if strings.HasPrefix(trimmed, "require ") && !strings.Contains(trimmed, "(") {
			fields := strings.Fields(strings.TrimPrefix(trimmed, "require "))
			if len(fields) > 0 && !allowedDirect[fields[0]] {
				t.Errorf("unapproved direct dependency in go.mod: %s", fields[0])
			}
			continue
		}
		if inRequire {
			fields := strings.Fields(trimmed)
			if len(fields) > 0 && !allowedDirect[fields[0]] {
				t.Errorf("unapproved direct dependency in go.mod: %s", fields[0])
			}
		}
	}
}

func TestDatabaseRoleBoundaryEnforcement(t *testing.T) {
	ctx := context.Background()
	root, err := platform.FindRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}
	pools, err := platform.OpenPools(ctx, platform.DBConfigFromEnv())
	if err != nil {
		t.Fatalf("open db pools (ensure `make up` ran): %v", err)
	}
	defer pools.Close()

	if err := platform.RunMigrations(ctx, pools.Migrator, filepath.Join(root, "db", "migrations")); err != nil {
		t.Fatalf("run migrations: %v", err)
	}

	// 1. orders_role MUST be denied SELECT/INSERT/UPDATE/DELETE on payments.*
	_, err = pools.Orders.Exec(ctx, `SELECT count(*) FROM payments.payments`)
	assertInsufficientPrivilege(t, "orders_role SELECT payments.payments", err)

	_, err = pools.Orders.Exec(ctx, `
		INSERT INTO payments.payments (id, tenant_id, order_id, customer_id, amount_minor, currency, status, idempotency_key, provider_auth_key, created_at, updated_at)
		VALUES ('pay_illegal', 't1', 'o1', 'c1', 100, 'USD', 'PENDING', 'k1', 't1:auth:k1', NOW(), NOW())
	`)
	assertInsufficientPrivilege(t, "orders_role INSERT payments.payments", err)

	_, err = pools.Orders.Exec(ctx, `DELETE FROM payments.audit_events`)
	assertInsufficientPrivilege(t, "orders_role DELETE payments.audit_events", err)

	_, err = pools.Orders.Exec(ctx, `SELECT count(*) FROM payments.refunds`)
	assertInsufficientPrivilege(t, "orders_role SELECT payments.refunds", err)

	_, err = pools.Orders.Exec(ctx, `SELECT count(*) FROM payments.reconciliation_tasks`)
	assertInsufficientPrivilege(t, "orders_role SELECT payments.reconciliation_tasks", err)

	// 2. payments_role MUST be denied SELECT/INSERT/UPDATE/DELETE on orders.orders & orders.audit_events
	//    and denied INSERT/DELETE or non-handoff column UPDATE on orders.refund_instructions.
	_, err = pools.Payments.Exec(ctx, `SELECT count(*) FROM orders.orders`)
	assertInsufficientPrivilege(t, "payments_role SELECT orders.orders", err)

	_, err = pools.Payments.Exec(ctx, `
		INSERT INTO orders.orders (id, tenant_id, customer_id, amount_minor, currency, status, created_at, updated_at)
		VALUES ('ord_illegal', 't1', 'c1', 100, 'USD', 'CREATED', NOW(), NOW())
	`)
	assertInsufficientPrivilege(t, "payments_role INSERT orders.orders", err)

	_, err = pools.Payments.Exec(ctx, `UPDATE orders.orders SET status = 'PAID'`)
	assertInsufficientPrivilege(t, "payments_role UPDATE orders.orders", err)

	_, err = pools.Payments.Exec(ctx, `
		INSERT INTO orders.refund_instructions (id, tenant_id, order_id, customer_id, refund_id, amount_minor, currency, reason, status, next_attempt_at, created_at, updated_at)
		VALUES ('canc_illegal', 't1', 'o1', 'c1', 'ref_1', 100, 'USD', 'test', 'PENDING', NOW(), NOW(), NOW())
	`)
	assertInsufficientPrivilege(t, "payments_role INSERT orders.refund_instructions", err)

	_, err = pools.Payments.Exec(ctx, `UPDATE orders.refund_instructions SET amount_minor = 999999`)
	assertInsufficientPrivilege(t, "payments_role UPDATE amount_minor on orders.refund_instructions", err)

	_, err = pools.Payments.Exec(ctx, `DELETE FROM orders.refund_instructions`)
	assertInsufficientPrivilege(t, "payments_role DELETE orders.refund_instructions", err)

	_, err = pools.Payments.Exec(ctx, `SELECT count(*) FROM orders.audit_events`)
	assertInsufficientPrivilege(t, "payments_role SELECT orders.audit_events", err)
}

func TestProtectedWorkflowSecurityGuardrails(t *testing.T) {
	root, err := platform.FindRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}

	wfBytes, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "protected-verify.yml"))
	if err != nil {
		t.Fatalf("read protected-verify.yml: %v", err)
	}
	var activeLines []string
	for _, line := range strings.Split(string(wfBytes), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		activeLines = append(activeLines, line)
	}
	code := strings.Join(activeLines, "\n")

	if strings.Contains(code, "pull_request_target") {
		t.Errorf("security violation: protected-verify.yml must not execute PR code under pull_request_target")
	}
	if strings.Contains(code, "approved-baseline-update") {
		t.Errorf("security violation: protected-verify.yml must not support spoofable label bypass")
	}
	if !strings.Contains(code, `rm -rf -- "${path}"`) {
		t.Errorf("security violation: protected-verify.yml must remove PR-injected files before overlaying main baseline")
	}
	if !strings.Contains(code, "git rev-parse HEAD") {
		t.Errorf("audit violation: protected-verify.yml must record actual tested merge tree SHA via git rev-parse HEAD")
	}

	prTpl, err := os.ReadFile(filepath.Join(root, ".github", "pull_request_template.md"))
	if err != nil {
		t.Fatalf("read pull_request_template.md: %v", err)
	}
	if regexp.MustCompile(`(?i)did this pr modify protected`).Match(prTpl) {
		t.Errorf("policy violation: PR template must not use self-reported protected-path checkboxes")
	}
}

func TestMarkdownLocalLinksAndAgentRoutesExist(t *testing.T) {
	root, err := platform.FindRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}
	linkRe := regexp.MustCompile(`\[[^\]]+\]\(([^)]+)\)`)
	files := []string{"README.md", "AGENTS.md", "docs/architecture.md", "docs/domain.md", "docs/conventions.md"}
	for _, rel := range files {
		full := filepath.Join(root, rel)
		raw, err := os.ReadFile(full)
		if err != nil {
			t.Errorf("missing expected doc %s: %v", rel, err)
			continue
		}
		for _, m := range linkRe.FindAllStringSubmatch(string(raw), -1) {
			target := strings.TrimSpace(m[1])
			if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "#") {
				continue
			}
			clean := strings.Split(target, "#")[0]
			resolved := filepath.Join(filepath.Dir(full), clean)
			if _, err := os.Stat(resolved); err != nil {
				t.Errorf("broken local link in %s -> %s", rel, target)
			}
		}
	}

	// Verify routed repo paths cited in AGENTS.md backticks exist on disk.
	agentsRaw, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	routeRe := regexp.MustCompile("`((?:README\\.md|Makefile|docs/[^`\\s]+|contracts/[^`\\s]*|internal/[^`\\s]+|tests/[^`\\s]+))`")
	matches := routeRe.FindAllStringSubmatch(string(agentsRaw), -1)
	if len(matches) < 5 {
		t.Fatalf("expected >=5 routed repo paths in AGENTS.md, found %d", len(matches))
	}
	for _, m := range matches {
		p := strings.TrimRight(m[1], "*")
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Errorf("broken routed path in AGENTS.md: %s", m[1])
		}
	}
}

func assertInsufficientPrivilege(t *testing.T, label string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected PostgreSQL insufficient_privilege error (42501), got nil", label)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("%s: expected SQLSTATE 42501, got %v", label, err)
	}
}

func relPath(root, p string) string {
	r, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return r
}

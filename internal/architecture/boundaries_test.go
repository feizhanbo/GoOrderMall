package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func forbidden(source, dependency string) bool {
	const prefix = "ordersys/internal/modules/"
	if !strings.HasPrefix(source, prefix) {
		return false
	}
	src := strings.Split(strings.TrimPrefix(source, prefix), "/")
	if strings.HasPrefix(dependency, prefix) {
		dst := strings.Split(strings.TrimPrefix(dependency, prefix), "/")
		if dst[0] != src[0] && (len(dst) < 2 || dst[1] != "api") {
			return true
		}
	}
	if len(src) > 1 && (src[1] == "domain" || src[1] == "api") {
		for _, part := range []string{"github.com/gin-gonic/", "github.com/jmoiron/sqlx", "github.com/redis/", "github.com/go-redis/", "github.com/rabbitmq/", "github.com/streadway/", "database/sql", "ordersys/internal/platform/", "/infrastructure", "/transport", "/application"} {
			if strings.Contains(dependency, part) {
				return true
			}
		}
	}
	return false
}
func TestBoundaryRule(t *testing.T) {
	for _, c := range []struct {
		src, dep string
		bad      bool
	}{
		{"order/application", "inventory/api", false}, {"order/application", "inventory/infrastructure/mysql", true}, {"order/domain", "order/infrastructure", true}, {"order/api", "order/transport/http", true}, {"order/application", "order/infrastructure", false},
	} {
		if got := forbidden("ordersys/internal/modules/"+c.src, "ordersys/internal/modules/"+c.dep); got != c.bad {
			t.Fatal(c)
		}
	}
	for _, dep := range []string{"database/sql", "github.com/gin-gonic/gin", "github.com/jmoiron/sqlx", "github.com/redis/go-redis/v9", "github.com/rabbitmq/amqp091-go"} {
		if !forbidden("ordersys/internal/modules/order/domain", dep) {
			t.Fatal(dep)
		}
	}
}
func TestRepositoryImports(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			dep, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if forbidden("ordersys/"+filepath.ToSlash(rel), dep) {
				t.Errorf("%s imports forbidden %s", path, dep)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

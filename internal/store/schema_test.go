package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

// 流していない sql/ のファイルを名指しする。
func TestMissingSchema(t *testing.T) {
	full := func() map[string]string {
		return map[string]string{
			"cases.number": "varchar(110)", "cases.assignee_ref": "varchar(128)", "cases.category": "varchar(64)",
			"notify_deliveries.result":       "varchar(20)",
			"case_events.event_type":         "enum('status','approval','assignee','kind','category','approval_follow')",
			"notify_deliveries.trigger_type": "enum('status','approval','assignee','reply','new_case','approval_request')",
		}
	}
	without3 := full()
	delete(without3, "cases.category")
	without4 := full()
	without4["case_events.event_type"] = "enum('status','approval','assignee')"
	without4["notify_deliveries.trigger_type"] = "enum('status','approval','assignee','reply','new_case')"

	for _, c := range []struct {
		name string
		in   map[string]string
		want []string
	}{
		{"全部ある", full(), nil},
		{"0003 が無い", without3, []string{"sql/0003_category_and_filters.sql"}},
		{"0004 が無い", without4, []string{"sql/0004_triage_and_approval_request.sql"}},
		{"空のデータベース", nil, []string{
			"sql/0001_initial.sql", "sql/0002_component_and_notify.sql",
			"sql/0003_category_and_filters.sql", "sql/0004_triage_and_approval_request.sql",
		}},
	} {
		if got := missingSchema(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v（%v のはず）", c.name, got, c.want)
		}
	}
}

// sql/ にファイルを足したのに、確かめる列を足し忘れていないこと。
func TestSchemaNeedsCoverEveryFile(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "sql", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("sql/ が読めない: %v", err)
	}
	for _, f := range files {
		name := "sql/" + filepath.Base(f)
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		covered := false
		for _, n := range schemaNeeds {
			if n.file != name {
				continue
			}
			covered = true
			_, column, _ := strings.Cut(n.column, ".")
			if !strings.Contains(string(src), column) || !strings.Contains(string(src), n.value) {
				t.Errorf("%s に %s %s が無い", name, n.column, n.value)
			}
		}
		if !covered {
			t.Errorf("%s を流したかを確かめる列が schemaNeeds に無い", name)
		}
	}
}

// pingDriver は、つなぐところで決めたエラーを返す。
type pingDriver struct{ err error }

func (d pingDriver) Connect(context.Context) (driver.Conn, error) { return nil, d.err }
func (d pingDriver) Driver() driver.Driver                        { return nil }

// つながらない理由の見分けが付く。接続先・利用者名・パスワードは出さない。
func TestPingTellsWhy(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&mysql.MySQLError{Number: 1045, Message: "Access denied for user 'issuepost'@'192.0.2.9'"}, "1045"},
		{&net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}, "届かない"},
	} {
		err := (&Store{db: sql.OpenDB(pingDriver{c.err})}).Ping(context.Background())
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("理由が分からない: %v（%q を含むはず）", err, c.want)
		} else if strings.Contains(err.Error(), "192.0.2.9") || strings.Contains(err.Error(), "issuepost'") {
			t.Errorf("接続先か利用者名が出ている: %v", err)
		}
	}
}

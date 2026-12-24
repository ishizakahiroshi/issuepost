package store

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// このパッケージのテストはデータベースへ繋がない。
// 検査できるのは、接続文字列の組み立て・番号の形・SQL の組み立て方だけ。
// SQL そのもの（0002 の追加分を含む）は MariaDB のある環境で 1 回流すまで未検証のまま残る。

func testDatabase() Database {
	return Database{
		Host:     "127.0.0.1",
		Port:     3306,
		Name:     "issuepost",
		User:     "issuepost",
		Password: "synthetic-password-for-test",
	}
}

// DSN は接続のタイムゾーンを固定する。
// 日時がすべて UTC で保存されることが、ここに乗っている。
//
// 文字列の一致ではなくドライバに読み直させる。DSN は既定値と同じ項目を書き出さないので
// （loc は既定が UTC なので現れない）、文字列を探すと「書いてあるか」しか分からない。
// 見たいのは「繋いだときに何になるか」のほう。
func TestDSNFixesUTC(t *testing.T) {
	c := parseDSN(t, testDatabase())

	if c.Loc != time.UTC {
		t.Errorf("接続のタイムゾーンが UTC でない: %v", c.Loc)
	}
	if !c.ParseTime {
		t.Error("DATETIME が time.Time として読まれない")
	}
	// サーバ側の CURRENT_TIMESTAMP も UTC で入るようにする。
	// ParseTime だけだと、サーバが自分で入れる値はサーバの現地時刻のままになる。
	if got := c.Params["time_zone"]; got != "'+00:00'" {
		t.Errorf("サーバ側のタイムゾーンが固定されていない: %q", got)
	}
	if c.Collation != "utf8mb4_unicode_ci" {
		t.Errorf("照合順序がスキーマと揃っていない: %q", c.Collation)
	}
	if c.InterpolateParams {
		t.Error("値を文字列へ組み立て直させている")
	}
	if c.Addr != "127.0.0.1:3306" || c.DBName != "issuepost" {
		t.Errorf("接続先が違う: %s %s", c.Addr, c.DBName)
	}
}

// ポートを書かなかったときは既定の 3306 になる。
func TestDSNDefaultPort(t *testing.T) {
	d := testDatabase()
	d.Port = 0
	if got := parseDSN(t, d).Addr; got != "127.0.0.1:3306" {
		t.Errorf("既定のポートが入っていない: %s", got)
	}
}

// parseDSN は組み立てた DSN をドライバに読み直させる。
// 戻り値にパスワードが入るので、失敗しても DSN そのものは出さない。
func parseDSN(t *testing.T, d Database) *mysql.Config {
	t.Helper()
	c, err := mysql.ParseDSN(d.DSN())
	if err != nil {
		t.Fatalf("組み立てた DSN をドライバが読めない: %v", err)
	}
	return c
}

func TestDatabaseValidate(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Database)
		wantErr bool
	}{
		{"そのまま", func(*Database) {}, false},
		{"パスワードが空でも通る", func(d *Database) { d.Password = "" }, false},
		{"host が空", func(d *Database) { d.Host = "" }, true},
		{"name が空", func(d *Database) { d.Name = "" }, true},
		{"user が空", func(d *Database) { d.User = "" }, true},
		{"port が範囲外", func(d *Database) { d.Port = 70000 }, true},
		{"max_open_conns が負", func(d *Database) { d.MaxOpenConns = -1 }, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := testDatabase()
			c.mutate(&d)
			err := d.Validate()
			if c.wantErr && err == nil {
				t.Fatal("エラーになるはずが通った")
			}
			if !c.wantErr && err != nil {
				t.Fatalf("通るはずがエラー: %v", err)
			}
		})
	}
}

// 番号は <source>-<seq>。スキーマ側も CHECK で同じ形を縛っている。
func TestFormatNumber(t *testing.T) {
	if got := FormatNumber("app_one", 234); got != "app_one-234" {
		t.Errorf("番号の形が違う: %s", got)
	}
	if got := FormatNumber("app_two", 1); got != "app_two-1" {
		t.Errorf("番号の形が違う: %s", got)
	}
}

// 一覧の絞り込みは、範囲とは別の条件として足す。空なら何も足さない。
func TestMatchWhere(t *testing.T) {
	if q, args := (Match{}).where(); q != "" || len(args) != 0 {
		t.Errorf("空の絞り込みで条件が付いている: %q %v", q, args)
	}
	q, args := Match{ScreenID: "monthly-sheet", Statuses: []string{"new", "in_progress"}}.where()
	if q != " AND c.screen_id = ? AND c.status IN (?,?)" {
		t.Errorf("条件が違う: %q", q)
	}
	if len(args) != 3 || args[0] != "monthly-sheet" || args[2] != "in_progress" {
		t.Errorf("値が違う: %v", args)
	}
}

// 範囲に出どころを入れると、顧客の後ろに出どころの条件が付く。
func TestFilterWhereOrigins(t *testing.T) {
	q, args := Filter{Tenants: []string{"tenant_a"}, Origins: []string{"human"}}.where()
	if q != " AND c.tenant_ref IN (?) AND c.origin IN (?)" {
		t.Errorf("条件が違う: %q", q)
	}
	if len(args) != 2 || args[1] != "human" {
		t.Errorf("値が違う: %v", args)
	}
}

// 未読の問い合わせは、範囲の条件を 2 か所（報告した案件・同じですを押した案件）に入れる。
func TestUnreadSQLHasScopeTwice(t *testing.T) {
	scope, _ := Filter{Sources: []string{"app_one"}, Tenants: []string{"tenant_a"}}.where()
	q := fmt.Sprintf(unreadSQL, scope)
	if n := strings.Count(q, "c.tenant_ref IN"); n != 2 {
		t.Errorf("顧客の絞り込みが 2 か所に入っていない: %d", n)
	}
	// 人を 5 回、範囲の値を 2 回ずつ渡す形になっている（プレースホルダの数）。
	if n := strings.Count(q, "?"); n != 5+2*2 {
		t.Errorf("プレースホルダの数が違う: %d", n)
	}
}

// 知らせの結果はまとめて 1 回で入れる。宛先の無い行（運営側の部屋）と new_case は NULL で入る。
func TestDeliveriesInsert(t *testing.T) {
	q, args := deliveriesInsert([]Delivery{
		{CaseID: 12, Trigger: "status", TriggerID: 5, PersonRef: "u-1001", Route: "relay", Result: "ok"},
		{CaseID: 12, Trigger: "new_case", Route: "operator_room", Result: "network"},
	})
	if strings.Count(q, "(?,?,?,?,?,?,UTC_TIMESTAMP())") != 2 {
		t.Errorf("行の数が違う: %s", q)
	}
	if len(args) != 12 {
		t.Fatalf("値の数が違う: %d", len(args))
	}
	if args[8] != nil || args[9] != nil {
		t.Errorf("new_case の trigger_id と宛先が NULL になっていない: %v %v", args[8], args[9])
	}
	if args[2] != uint64(5) || args[3] != "u-1001" {
		t.Errorf("1 行目の値が違う: %v", args[:6])
	}
}

func TestNullIfEmpty(t *testing.T) {
	if nullIfEmpty("") != nil {
		t.Error("空文字は NULL になるはず")
	}
	if nullIfEmpty("u-10482") != any("u-10482") {
		t.Error("空でない値はそのまま入るはず")
	}
}

// 消し直しの対象は人が消した添付だけ。同じ実体を指すまだ在る添付があれば外す（別の案件の行でも外す）。
func TestRemovedAttachmentsSQL(t *testing.T) {
	q := strings.Join(strings.Fields(removedAttachmentsSQL), " ")
	for _, want := range []string{
		"a.deleted_reason = 'removed_by_user'",
		"AND NOT EXISTS (SELECT 1 FROM case_attachments o WHERE o.ref = a.ref AND o.deleted_at IS NULL)",
		"ORDER BY a.deleted_at DESC, a.id DESC LIMIT ?",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("%q が無い:\n%s", want, q)
		}
	}
}

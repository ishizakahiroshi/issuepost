package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ishizakahiroshi/doorpost/config"

	"github.com/ishizakahiroshi/issuepost/relay"
)

// テストの fixture はすべて合成データ。
// IP は RFC 5737 のドキュメント用（192.0.2.0/24 / 203.0.113.0/24）を使う。

const exampleTOML = `
listen = "127.0.0.1:8090"

[database]
host     = "127.0.0.1"
port     = 3306
name     = "issuepost"
user     = "issuepost"
password = "synthetic-password-for-test"
max_open_conns = 10

[[apps]]
name      = "app_one"
keys      = ["key-for-test----------------------------"]
envs      = ["production", "staging"]
allow_ips = ["192.0.2.1"]

[[apps]]
name      = "operator_console"
keys      = ["another-key-for-test--------------------"]
envs      = ["production"]
allow_ips = ["192.0.2.1"]

[[scopes]]
app    = "app_one"
source = ["app_one"]
tenant = ["tenant_a"]

[[scopes]]
app    = "operator_console"
source = ["*"]
tenant = ["*"]

[kinds]
values = ["bug", "request", "question", "note"]
requires_approval = ["request"]

[statuses]
values   = ["new", "investigated", "in_progress", "done", "wont_do"]
open     = ["new", "investigated", "in_progress"]
terminal = ["done", "wont_do"]
initial  = "new"
waiting  = { new = "us", investigated = "them", in_progress = "us", done = "none", wont_do = "none" }

[approval_states]
values       = ["not_required", "pending", "approved", "rejected", "on_hold"]
initial      = "pending"
initial_free = "not_required"
hold         = "on_hold"
`

func decode(t *testing.T, s string) (*Config, error) {
	t.Helper()
	var cfg Config
	err := config.Decode(strings.NewReader(s), &cfg)
	return &cfg, err
}

func TestDecodeExample(t *testing.T) {
	cfg, err := decode(t, exampleTOML)
	if err != nil {
		t.Fatalf("雛形と同じ形が読めない: %v", err)
	}
	if cfg.Statuses.Initial != "new" {
		t.Errorf("initial が読めていない: %q", cfg.Statuses.Initial)
	}
	if !cfg.Kinds.NeedsApproval("request") || cfg.Kinds.NeedsApproval("bug") {
		t.Error("requires_approval が読めていない")
	}
	if cfg.Approvals.For(true) != "pending" || cfg.Approvals.For(false) != "not_required" {
		t.Error("承認の初期値が読めていない")
	}
	if s := cfg.ScopeFor("app_one"); s == nil {
		t.Fatal("app_one の範囲が引けない")
	}
	if cfg.ScopeFor("unknown_app") != nil {
		t.Error("知らないアプリの範囲が引けてしまう")
	}
}

// リポジトリに置いてある雛形が、暗号の鍵を差し替えるだけで起動できる形であること。
// 雛形が通らない状態で配ると、最初に触る人が設定の書き方から疑うことになる。
//
// **鍵だけは、雛形のままでは起動しない。**雛形の鍵は公開されているので、写したまま
// 動かすと、受け取り先の URL が誰でも開ける鍵で暗号にされる。
func TestExampleFileLoads(t *testing.T) {
	path := filepath.Join("..", "..", "config.example.toml")
	var raw Config
	if err := config.Load(path, &raw); err == nil || !strings.Contains(err.Error(), "見本の設定の値のまま") {
		t.Fatalf("雛形のままで起動できてしまう: %v", err)
	}

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s が読めない: %v", path, err)
	}
	// 合言葉も見本のままでは起動しない（下の試験）ので、合成の値に差し替える。
	src = regexp.MustCompile(`keys(\s*)= \["replace-me-[^"]*"\]`).ReplaceAllFunc(src, func(m []byte) []byte {
		sum := sha256.Sum256(m)
		return []byte(`keys = ["` + hex.EncodeToString(sum[:]) + `"]`)
	})
	const sample = `key_base64 = "cmVwbGFjZS1tZS13aXRoLTMyLXJhbmRvbS1ieXRlcyE="`
	if !strings.Contains(string(src), sample) {
		t.Fatal("雛形の鍵の行が見つからない")
	}
	// 合成の 32 バイト（"synthetic-key-for-tests-only-32b"）に差し替える。
	keysOnly := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(keysOnly, src, 0o600); err != nil {
		t.Fatalf("写しを書けない: %v", err)
	}
	if err := config.Load(keysOnly, &raw); err == nil || !strings.Contains(err.Error(), "notify.keys[0]") {
		t.Fatalf("雛形の暗号の鍵のままで起動できてしまう: %v", err)
	}
	replaced := strings.Replace(string(src), sample, `key_base64 = "c3ludGhldGljLWtleS1mb3ItdGVzdHMtb25seS0zMmI="`, 1)
	copyPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(copyPath, []byte(replaced), 0o600); err != nil {
		t.Fatalf("写しを書けない: %v", err)
	}
	var cfg Config
	if err := config.Load(copyPath, &cfg); err != nil {
		t.Fatalf("鍵を差し替えた雛形が読めない: %v", err)
	}
	// 雛形は、案件を入れられる合言葉と、横断で見るだけの合言葉の両方を示す。
	if s := cfg.ScopeFor("app_one"); s == nil {
		t.Fatal("雛形に案件を入れられる合言葉が無い")
	} else if _, ok := s.IntakeSource(); !ok {
		t.Error("雛形の app_one で案件を入れられない")
	}
	if s := cfg.ScopeFor("operator_console"); s == nil {
		t.Fatal("雛形に横断で見る合言葉が無い")
	} else if _, ok := s.IntakeSource(); ok {
		t.Error("横断の合言葉で案件を入れられてしまう")
	}
	// 雛形は、知らせと画面の言葉の書き方も示す。
	if !cfg.Notify.Enabled || !cfg.Notify.EndpointsAllowed() {
		t.Error("雛形の知らせの節が読めていない")
	}
	// 運営側の部屋の切り替え（enabled）が読めていること。
	if r := cfg.Notify.OperatorRoom; r.Enabled == nil || !*r.Enabled || !r.On() {
		t.Error("雛形の運営側の部屋の enabled が読めていない")
	}
	if cfg.Label("ja", "bug") == "bug" {
		t.Error("雛形の言葉が読めていない")
	}
}

// 見本の合言葉は公開されている。1 つでも書き換え忘れたら起動しない（どのアプリのものかは伝え、値は出さない）。
func TestSampleAppKeysAreRejected(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	samples := regexp.MustCompile(`"replace-me-with-a[^"]*"|"replace-me-with-openssl[^"]*"`).FindAllString(string(src), -1)
	if len(samples) != 3 {
		t.Fatalf("雛形の合言葉が %d 個見つかった（3 個のはず）", len(samples))
	}
	for _, sample := range samples {
		_, err := decode(t, strings.Replace(exampleTOML, `"`+keyConsole+`"`, sample, 1))
		if err == nil || !strings.Contains(err.Error(), "見本の設定の値のまま") || !strings.Contains(err.Error(), "operator_console") {
			t.Errorf("見本の合言葉のままで起動できてしまう: %v", err)
		} else if strings.Contains(err.Error(), "replace-me") {
			t.Errorf("合言葉の値がエラー文に出ている: %v", err)
		}
	}
}

// 言葉が無い言語・識別子は、識別子をそのまま返す。
func TestLabelFallsBackToID(t *testing.T) {
	cfg, err := decode(t, exampleTOML+"\n[labels.ja]\nbug = \"不具合\"\n")
	if err != nil {
		t.Fatalf("設定が読めない: %v", err)
	}
	if got := cfg.Label("ja", "bug"); got != "不具合" {
		t.Errorf("言葉が引けない: %q", got)
	}
	if got := cfg.Label("ja", "request"); got != "request" {
		t.Errorf("言葉の無い識別子が識別子のままでない: %q", got)
	}
	if got := cfg.Label("en", "bug"); got != "bug" {
		t.Errorf("設定に無い言語が識別子のままでない: %q", got)
	}
}

// 知らないキーで起動しない。綴りを間違えた設定が黙って既定値で動き出さないため。
func TestDecodeRejectsUnknownKey(t *testing.T) {
	_, err := decode(t, exampleTOML+"\nunknown_key = 1\n")
	if err == nil {
		t.Fatal("知らないキーが通ってしまった")
	}
}

// 設定の壊れ方を 1 つずつ見る。どれも起動しないことが正しい。
func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name string
		toml string
	}{
		{
			"範囲の無いアプリがある",
			strings.Replace(exampleTOML, `[[scopes]]
app    = "operator_console"
source = ["*"]
tenant = ["*"]
`, "", 1),
		},
		{
			"知らないアプリの範囲がある",
			exampleTOML + "\n[[scopes]]\napp = \"ghost\"\nsource = [\"ghost\"]\ntenant = [\"*\"]\n",
		},
		{
			"同じアプリの範囲が 2 つある",
			exampleTOML + "\n[[scopes]]\napp = \"app_one\"\nsource = [\"app_one\"]\ntenant = [\"*\"]\n",
		},
		{
			"範囲が空",
			strings.Replace(exampleTOML, `source = ["app_one"]`, `source = []`, 1),
		},
		{
			"全部と具体値を混ぜている",
			strings.Replace(exampleTOML, `source = ["app_one"]`, `source = ["app_one", "*"]`, 1),
		},
		{
			"範囲に空の要素がある",
			strings.Replace(exampleTOML, `tenant = ["tenant_a"]`, `tenant = ["tenant_a", ""]`, 1),
		},
		{
			"initial が open に無い",
			strings.Replace(exampleTOML, `initial  = "new"`, `initial  = "done"`, 1),
		},
		{
			"open と terminal が重なっている",
			strings.Replace(exampleTOML, `terminal = ["done", "wont_do"]`, `terminal = ["done", "wont_do", "new"]`, 1),
		},
		{
			"terminal に一覧に無い値がある",
			strings.Replace(exampleTOML, `terminal = ["done", "wont_do"]`, `terminal = ["done", "archived"]`, 1),
		},
		{
			"requires_approval に一覧に無い種別がある",
			strings.Replace(exampleTOML, `requires_approval = ["request"]`, `requires_approval = ["improvement"]`, 1),
		},
		{
			"承認の初期値が一覧に無い",
			strings.Replace(exampleTOML, `initial      = "pending"`, `initial      = "waiting"`, 1),
		},
		{
			"waiting に抜けがある",
			strings.Replace(exampleTOML,
				`waiting  = { new = "us", investigated = "them", in_progress = "us", done = "none", wont_do = "none" }`,
				`waiting  = { new = "us" }`, 1),
		},
		{
			"種別の一覧が空",
			strings.Replace(exampleTOML, `values = ["bug", "request", "question", "note"]`, `values = []`, 1),
		},
		{
			"種別が表の列（32 文字）より長い",
			strings.Replace(exampleTOML, `values = ["bug",`, `values = ["`+strings.Repeat("k", 33)+`", "bug",`, 1),
		},
		{
			"承認状態に改行がある",
			strings.Replace(exampleTOML, `"rejected", "on_hold"]`, `"rejected", "on_hold", "a\nb"]`, 1),
		},
		{
			"案件を入れる source が、番号に使えない文字",
			strings.Replace(exampleTOML, `source = ["app_one"]`, `source = ["アプリ"]`, 1),
		},
		{
			"案件を入れる source が、表の列（100 文字）より長い",
			strings.Replace(exampleTOML, `source = ["app_one"]`, `source = ["`+strings.Repeat("a", 101)+`"]`, 1),
		},
		{
			"データベースの名前が空",
			strings.Replace(exampleTOML, `name     = "issuepost"`, `name     = ""`, 1),
		},
		{
			"言葉が一覧に無い識別子に付いている",
			exampleTOML + "\n[labels.ja]\ndefect = \"不具合\"\n",
		},
		{
			"言葉が空",
			exampleTOML + "\n[labels.ja]\nbug = \"\"\n",
		},
		{
			"言語の名前として読めない",
			exampleTOML + "\n[labels.\"j a\"]\nbug = \"不具合\"\n",
		},
		{
			"知らせの設定に知らないキーがある",
			exampleTOML + "\n[notify]\nenabled = true\nsend_timeout = 10\n",
		},
		{
			"知らせの鍵が 32 バイトでない",
			exampleTOML + "\n[notify]\nenabled = true\n[[notify.keys]]\nid = \"k1\"\nkey_base64 = \"c2hvcnQ=\"\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := decode(t, c.toml); err == nil {
				t.Fatal("起動してはいけない設定が通った")
			}
		})
	}
}

func TestScopeMatching(t *testing.T) {
	fixed := &Scope{App: "a", Source: []string{"app_one"}, Tenant: []string{"tenant_a", "tenant_b"}}
	wild := &Scope{App: "b", Source: []string{"*"}, Tenant: []string{"*"}}

	if !fixed.AllowsSource("app_one") || fixed.AllowsSource("app_two") {
		t.Error("source の範囲が効いていない")
	}
	if !fixed.AllowsTenant("tenant_b") || fixed.AllowsTenant("tenant_c") {
		t.Error("tenant の範囲が効いていない")
	}
	if !wild.AllowsSource("anything") || !wild.AllowsTenant("anything") {
		t.Error("全部の範囲が効いていない")
	}

	if s, ok := fixed.IntakeSource(); !ok || s != "app_one" {
		t.Errorf("案件を入れる source が決まらない: %q %v", s, ok)
	}
	if _, ok := wild.IntakeSource(); ok {
		t.Error("横断の合言葉で案件を入れられてしまう")
	}

	// 顧客が 2 つある範囲は、本文が書かないと決まらない。
	if _, ok := fixed.DefaultTenant(); ok {
		t.Error("顧客が複数あるのに既定が決まってしまう")
	}
	if v, ok := wild.DefaultTenant(); !ok || v != "" {
		t.Errorf("顧客で分かれていないアプリは空になるはず: %q %v", v, ok)
	}
	single := &Scope{App: "c", Source: []string{"app_one"}, Tenant: []string{"tenant_a"}}
	if v, ok := single.DefaultTenant(); !ok || v != "tenant_a" {
		t.Errorf("顧客が 1 つならそれになるはず: %q %v", v, ok)
	}
}

// 表の列の長さちょうどの値は、起動できる。
func TestVocabularyAtColumnLimitPasses(t *testing.T) {
	toml := strings.Replace(exampleTOML, `values = ["bug",`, `values = ["`+strings.Repeat("種", 32)+`", "bug",`, 1)
	toml = strings.Replace(toml, `source = ["app_one"]`, `source = ["`+strings.Repeat("a", 100)+`"]`, 1)
	if _, err := decode(t, toml); err != nil {
		t.Errorf("保存できる長さなのに起動しない: %v", err)
	}
}

// source の列は ASCII なら空白も入る。前から動いている設定を、版を上げただけで断らない。
func TestSourceWithSpacePasses(t *testing.T) {
	cfg, err := decode(t, strings.Replace(exampleTOML, `source = ["app_one"]`, `source = ["app one"]`, 1))
	if err != nil {
		t.Fatalf("表に入る source を断っている: %v", err)
	}
	if got, ok := cfg.Scopes[0].IntakeSource(); !ok || got != "app one" {
		t.Errorf("source = %q, %v", got, ok)
	}
	if got := cfg.SourcesClosedToRelay(); len(got) != 1 || got[0] != "app one" {
		t.Errorf("中継の口から開けない source を挙げていない: %q", got)
	}
}

// 英数字と「_」「-」「.」だけの source と、番号を採らない範囲（"*"）は挙げない。同じ source は 1 回だけ。
func TestSourcesClosedToRelay(t *testing.T) {
	cfg := &Config{Scopes: []Scope{
		{Source: []string{"App_one-2.x"}}, {Source: []string{"*"}}, {Source: []string{"a b", "c"}},
		{Source: []string{"app/two"}}, {Source: []string{"app two"}}, {Source: []string{"app two"}},
	}}
	if got := cfg.SourcesClosedToRelay(); strings.Join(got, ",") != "app/two,app two" {
		t.Errorf("挙げた source が違う: %q", got)
	}
}

// 挙げるかどうかが、中継の口の実際の通し方とそろっている（片方だけ直して食い違わないように）。
func TestSourcesClosedToRelayMatchesRelay(t *testing.T) {
	reached := false
	ledger := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer ledger.Close()
	h, err := relay.New(relay.Config{LedgerURL: ledger.URL, Token: keyAppOne, Base: "/kaizen",
		Identify: func(*http.Request) (relay.Identity, error) { return relay.Identity{Person: "u-1001"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	for c := byte(' '); c <= '~'; c++ {
		src := "a" + string(rune(c)) + "b"
		reached = false
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/kaizen/v1/cases/"+url.PathEscape(src+"-1"), nil))
		closed := len((&Config{Scopes: []Scope{{Source: []string{src}}}}).SourcesClosedToRelay()) == 1
		if closed == reached {
			t.Errorf("source %q: 挙げたか=%v、中継の口を通ったか=%v", src, closed, reached)
		}
	}
}

package relay

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// テストの fixture はすべて合成データ（example.com・tenant_a・u-1001）。
const testToken = "synthetic-app-token-for-tests-only------"

// upstream は台帳の代わり。届いた要求を覚えて、決めた応答を返す。
type upstream struct {
	srv  *httptest.Server
	hits atomic.Int32
	mu   sync.Mutex
	last *http.Request
	body string
	h    func(w http.ResponseWriter, r *http.Request)
}

func newUpstream(t *testing.T) *upstream {
	t.Helper()
	u := &upstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.last = r.Clone(r.Context())
		u.body = string(b)
		h := u.h
		u.mu.Unlock()
		if h != nil {
			h(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Set-Cookie", "ledger=secret")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func signedIn(r *http.Request) (Identity, error) {
	return Identity{Person: "u-1001", Tenant: "tenant_a", Roles: []string{RoleOperate, RoleApprove}}, nil
}

func newRelay(t *testing.T, u *upstream, mutate func(*Config)) http.Handler {
	t.Helper()
	cfg := Config{LedgerURL: u.srv.URL, Token: testToken, Base: "/kaizen", Identify: signedIn}
	if mutate != nil {
		mutate(&cfg)
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatalf("中継の口を作れない: %v", err)
	}
	return h
}

// sameSite は部品が同じサイトから書き込むときに付くヘッダー（JSON の本文）。
var sameSite = []string{"Sec-Fetch-Site", "same-origin", "X-Requested-With", RequestedWith, "Content-Type", "application/json"}

// write は部品と同じヘッダーで書き込む。
func write(h http.Handler, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	return do(h, method, path, body, append(append([]string{}, sameSite...), headers...)...)
}

func do(h http.Handler, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Add(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// 先頭の Base を外し、合言葉と身元を付けて送る。ブラウザの X-Issuepost-*・Authorization・Cookie は送らない。
// **本文は読み替えない**（人の欄は台帳が捨てて、ヘッダーの人に置き換える）。
func TestForwardsWithIdentity(t *testing.T) {
	u := newUpstream(t)
	h := newRelay(t, u, nil)
	body := `{"status":"done","actor_ref":"u-9999"}`
	w := write(h, http.MethodPatch, "/kaizen/v1/cases/app_one-12?x=1", body,
		"Authorization", "Bearer browser-supplied",
		"Cookie", "session=abc",
		HeaderPerson, "u-9999",
		HeaderTenant, "tenant_z",
		HeaderRoles, "approve,assign,operate",
		"X-Issuepost-Extra", "x",
	)
	if w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	r := u.last
	if r.URL.Path != "/v1/cases/app_one-12" || r.URL.RawQuery != "x=1" {
		t.Errorf("送った道が違う: %s?%s", r.URL.Path, r.URL.RawQuery)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
		t.Errorf("合言葉が付いていない（ブラウザのものが残っている？）: %q", got)
	}
	if r.Header.Get(HeaderPerson) != "u-1001" || r.Header.Get(HeaderTenant) != "tenant_a" ||
		r.Header.Get(HeaderRoles) != "operate,approve" {
		t.Errorf("身元がログインの状態から付いていない: %v", r.Header)
	}
	if len(r.Header.Values(HeaderPerson)) != 1 || r.Header.Get("X-Issuepost-Extra") != "" {
		t.Errorf("ブラウザの X-Issuepost-* が残っている: %v", r.Header)
	}
	if r.Header.Get("Cookie") != "" {
		t.Error("Cookie を台帳へ送っている")
	}
	if r.Header.Get("Content-Type") != "application/json" {
		t.Error("本文の種類を送っていない")
	}
	if r.Header.Get("X-Requested-With") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		t.Errorf("ブラウザの確かめ用のヘッダーを台帳へ送っている: %v", r.Header)
	}
	if u.body != body {
		t.Errorf("本文を読み替えている: %q", u.body)
	}
	if w.Header().Get("Set-Cookie") != "" {
		t.Error("台帳の Set-Cookie をブラウザへ返している")
	}
	if w.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Errorf("応答の種類を返していない: %q", w.Header().Get("Content-Type"))
	}
}

// 人ごとの応答は、台帳が何を付けても共有キャッシュに残させない。部品のファイルは台帳の指定のまま。
func TestPersonalResponsesAreNotCached(t *testing.T) {
	u := newUpstream(t)
	u.h = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=600")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}
	h := newRelay(t, u, nil)
	for _, path := range []string{"/kaizen/v1/people/me", "/kaizen/v1/people/me/notify", "/kaizen/v1/cases", "/kaizen/v1/vocab"} {
		w := do(h, http.MethodGet, path, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status が違う: %d", path, w.Code)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control が no-store でない: %q", path, got)
		}
		if got := w.Header().Get("Vary"); got != "Cookie" {
			t.Errorf("%s: Vary が Cookie でない: %q", path, got)
		}
	}
	if got := do(h, http.MethodGet, "/kaizen/v1/component.js", "").Header().Get("Cache-Control"); got != "public, max-age=600" {
		t.Errorf("部品のファイルの Cache-Control を変えている: %q", got)
	}
}

// 顧客で分かれていないアプリは、顧客のヘッダーを付けない。役割が無ければ空。
func TestEmptyTenantAndRoles(t *testing.T) {
	u := newUpstream(t)
	h := newRelay(t, u, func(c *Config) {
		c.Identify = func(*http.Request) (Identity, error) { return Identity{Person: "u-1001"}, nil }
	})
	if w := do(h, http.MethodGet, "/kaizen/v1/people/me", ""); w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d", w.Code)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, has := u.last.Header[HeaderTenant]; has {
		t.Error("顧客の無いアプリで顧客のヘッダーを付けている")
	}
	if v, has := u.last.Header[HeaderRoles]; !has || v[0] != "" {
		t.Errorf("役割が無いときに空で付いていない: %v", v)
	}
}

// 添付を開く口は、台帳が付けた Content-Disposition と Content-Security-Policy をそのまま返す。
// Set-Cookie は返さない。人ごとの応答なので no-store。
func TestAttachmentResponseHeaders(t *testing.T) {
	u := newUpstream(t)
	u.h = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Disposition", "inline; filename=a.png")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Set-Cookie", "ledger=secret")
		_, _ = io.WriteString(w, "png-bytes")
	}
	h := newRelay(t, u, nil)
	w := do(h, http.MethodGet, "/kaizen/v1/cases/app_one-12/attachments/11", "")
	if w.Code != http.StatusOK || w.Body.String() != "png-bytes" {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	u.mu.Lock()
	got := u.last.URL.Path
	u.mu.Unlock()
	if got != "/v1/cases/app_one-12/attachments/11" {
		t.Errorf("送った道が違う: %s", got)
	}
	for k, want := range map[string]string{
		"Content-Type":                 "image/png",
		"Content-Disposition":          "inline; filename=a.png",
		"Content-Security-Policy":      "default-src 'none'; sandbox",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Cache-Control":                "no-store",
		"X-Content-Type-Options":       "nosniff",
		"Set-Cookie":                   "",
	} {
		if v := w.Header().Get(k); v != want {
			t.Errorf("%s が違う: %q（%q のはず）", k, v, want)
		}
	}
}

// 決まった口だけを通す。それ以外は台帳へ届かずに「無い」。
func TestOnlyListedRoutes(t *testing.T) {
	u := newUpstream(t)
	h := newRelay(t, u, nil)
	allowed := []struct{ method, path string }{
		{http.MethodGet, "/kaizen/v1/component.js"},
		{http.MethodGet, "/kaizen/v1/component.css"},
		{http.MethodGet, "/kaizen/v1/vocab?lang=ja"},
		{http.MethodGet, "/kaizen/v1/cases?screen_id=monthly-sheet&open=1"},
		{http.MethodPost, "/kaizen/v1/cases"},
		{http.MethodGet, "/kaizen/v1/cases/app_one-12"},
		{http.MethodPatch, "/kaizen/v1/cases/app_one-12"},
		{http.MethodPost, "/kaizen/v1/cases/app_one-12/people"},
		{http.MethodPost, "/kaizen/v1/cases/app_one-12/replies"},
		{http.MethodPost, "/kaizen/v1/cases/app_one-12/attachments"},
		{http.MethodPost, "/kaizen/v1/cases/app_one-12/reads"},
		{http.MethodGet, "/kaizen/v1/cases/app_one-12/attachments/11"},
		{http.MethodGet, "/kaizen/v1/people/me"},
		{http.MethodGet, "/kaizen/v1/people/me/unread"},
		{http.MethodGet, "/kaizen/v1/people/me/notify"},
		{http.MethodPut, "/kaizen/v1/people/me/notify"},
		{http.MethodPost, "/kaizen/v1/people/me/notify/test"},
	}
	for _, c := range allowed {
		ct := "application/json"
		if strings.HasSuffix(c.path, "/attachments") {
			ct = "multipart/form-data; boundary=x"
		}
		w := do(h, c.method, c.path, "", "Sec-Fetch-Site", "same-origin", "X-Requested-With", RequestedWith, "Content-Type", ct)
		if w.Code != http.StatusOK {
			t.Errorf("%s %s: 通るはずが %d", c.method, c.path, w.Code)
		}
	}
	before := u.hits.Load()
	denied := []struct{ method, path string }{
		{http.MethodPost, "/kaizen/v1/cases/app_one-12/links"},
		{http.MethodDelete, "/kaizen/v1/cases/app_one-12/attachments/11"},
		{http.MethodDelete, "/kaizen/v1/people/me/notify"},
		{http.MethodGet, "/kaizen/v1/people/u-1002/unread"},
		{http.MethodGet, "/kaizen/v1/health"},
		{http.MethodDelete, "/kaizen/v1/cases/app_one-12"},
		{http.MethodGet, "/v1/cases"},                                                     // Base の外
		{http.MethodGet, "/kaizenx/v1/cases"},                                             // Base の前方一致ではない
		{http.MethodGet, "/kaizen/v1/cases/app_one-12/../x"},                              // 番号の形でない
		{http.MethodGet, "/kaizen/v1/cases/app%2Fone-12"},                                 // 符号にした区切り
		{http.MethodGet, "/kaizen/v1/cases/app_one-12/extra"},                             // 一覧に無い
		{http.MethodGet, "/kaizen/v1/cases/app_one-12/attachments/abc"},                   // 添付の id が数でない
		{http.MethodGet, "/kaizen/v1/cases/app_one-12/attachments/123456789012345678901"}, // 21 桁
		{http.MethodGet, "/kaizen/v1/cases/app_one-12/attachments"},                       // 一覧の口は無い
	}
	for _, c := range denied {
		w := write(h, c.method, c.path, "")
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s: 通してはいけない口が %d", c.method, c.path, w.Code)
		}
	}
	if u.hits.Load() != before {
		t.Errorf("通してはいけない口が台帳へ届いた: %d 回", u.hits.Load()-before)
	}
}

// ログインしていなければ 401。部品のファイルだけはログインが無くても通す（合言葉は付ける）。
func TestNotSignedIn(t *testing.T) {
	u := newUpstream(t)
	h := newRelay(t, u, func(c *Config) {
		c.Identify = func(*http.Request) (Identity, error) { return Identity{}, errors.New("no session") }
	})
	w := do(h, http.MethodGet, "/kaizen/v1/cases", "")
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "not_signed_in") {
		t.Errorf("ログインしていないのに通した: %d %s", w.Code, w.Body.String())
	}
	if u.hits.Load() != 0 {
		t.Error("ログインしていないのに台帳へ送った")
	}

	if w := do(h, http.MethodGet, "/kaizen/v1/component.js", ""); w.Code != http.StatusOK {
		t.Fatalf("部品のファイルが取れない: %d", w.Code)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.last.Header.Get("Authorization") != "Bearer "+testToken || u.last.Header.Get(HeaderPerson) != "" {
		t.Errorf("部品のファイルの要求のヘッダーが違う: %v", u.last.Header)
	}
}

// 304（部品が変わっていない）は通し、それ以外の転送は追わずに失敗にする。
func TestRedirectNotFollowed(t *testing.T) {
	u := newUpstream(t)
	u.h = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/component.js" {
			w.Header().Set("ETag", `"abc"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		http.Redirect(w, r, "https://elsewhere.example.com/", http.StatusFound)
	}
	h := newRelay(t, u, nil)

	w := do(h, http.MethodGet, "/kaizen/v1/cases", "")
	if w.Code != http.StatusBadGateway {
		t.Errorf("転送を台帳の応答として返している: %d", w.Code)
	}
	if w.Header().Get("Location") != "" {
		t.Error("転送先をブラウザへ返している")
	}
	if u.hits.Load() != 1 {
		t.Errorf("転送を追っている: %d 回", u.hits.Load())
	}

	w = do(h, http.MethodGet, "/kaizen/v1/component.js", "", "If-None-Match", `"abc"`)
	if w.Code != http.StatusNotModified || w.Header().Get("ETag") != `"abc"` {
		t.Errorf("304 を通していない: %d", w.Code)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.last.Header.Get("If-None-Match") != `"abc"` {
		t.Error("If-None-Match を送っていない")
	}
}

// 本文が上限を超えたら台帳へ送らずに 413。
func TestBodyLimit(t *testing.T) {
	u := newUpstream(t)
	h := newRelay(t, u, func(c *Config) { c.MaxBodyBytes = 16 })
	w := write(h, http.MethodPost, "/kaizen/v1/cases", strings.Repeat("x", 17))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("上限を超えた本文を通した: %d", w.Code)
	}
	if u.hits.Load() != 0 {
		t.Error("上限を超えた本文を台帳へ送った")
	}
	if w := write(h, http.MethodPost, "/kaizen/v1/cases", strings.Repeat("x", 16)); w.Code != http.StatusOK {
		t.Errorf("上限ちょうどが通らない: %d", w.Code)
	}
}

// 台帳が時間の上限までに答えなければ 504、届かなければ 502。
func TestLedgerFailures(t *testing.T) {
	u := newUpstream(t)
	release := make(chan struct{})
	u.h = func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}
	h := newRelay(t, u, func(c *Config) { c.Timeout = 200 * time.Millisecond })
	w := do(h, http.MethodGet, "/kaizen/v1/cases", "")
	close(release)
	if w.Code != http.StatusGatewayTimeout {
		t.Errorf("時間切れが 504 になっていない: %d", w.Code)
	}

	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	h2, err := New(Config{LedgerURL: deadURL, Token: testToken, Base: "/kaizen", Identify: signedIn})
	if err != nil {
		t.Fatal(err)
	}
	if w := do(h2, http.MethodGet, "/kaizen/v1/cases", ""); w.Code != http.StatusBadGateway {
		t.Errorf("届かないのに 502 になっていない: %d", w.Code)
	}
}

// よそのサイトからの書き込みを通さない。身元を引く前・台帳へ送る前に止める。
func TestCrossSiteWritesRejected(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		headers []string
		want    int
	}{
		{"よそのサイト", "/kaizen/v1/cases",
			[]string{"Sec-Fetch-Site", "cross-site", "X-Requested-With", RequestedWith, "Content-Type", "application/json"}, http.StatusForbidden},
		{"同じサイトの別の起点", "/kaizen/v1/cases",
			[]string{"Sec-Fetch-Site", "same-site", "X-Requested-With", RequestedWith, "Content-Type", "application/json"}, http.StatusForbidden},
		{"Sec-Fetch-Site が無く Origin がよそ", "/kaizen/v1/cases",
			[]string{"Origin", "https://evil.example.net", "X-Requested-With", RequestedWith, "Content-Type", "application/json"}, http.StatusForbidden},
		{"Sec-Fetch-Site も Origin も無い", "/kaizen/v1/cases",
			[]string{"X-Requested-With", RequestedWith, "Content-Type", "application/json"}, http.StatusForbidden},
		{"Origin が null", "/kaizen/v1/cases",
			[]string{"Origin", "null", "X-Requested-With", RequestedWith, "Content-Type", "application/json"}, http.StatusForbidden},
		{"X-Requested-With が無い", "/kaizen/v1/cases",
			[]string{"Sec-Fetch-Site", "same-origin", "Content-Type", "application/json"}, http.StatusForbidden},
		{"X-Requested-With が違う", "/kaizen/v1/cases",
			[]string{"Sec-Fetch-Site", "same-origin", "X-Requested-With", "XMLHttpRequest", "Content-Type", "application/json"}, http.StatusForbidden},
		{"本文が text/plain", "/kaizen/v1/cases",
			[]string{"Sec-Fetch-Site", "same-origin", "X-Requested-With", RequestedWith, "Content-Type", "text/plain"}, http.StatusUnsupportedMediaType},
		{"本文がフォーム", "/kaizen/v1/cases",
			[]string{"Sec-Fetch-Site", "same-origin", "X-Requested-With", RequestedWith, "Content-Type", "application/x-www-form-urlencoded"}, http.StatusUnsupportedMediaType},
		{"本文の種類が無い", "/kaizen/v1/cases",
			[]string{"Sec-Fetch-Site", "same-origin", "X-Requested-With", RequestedWith}, http.StatusUnsupportedMediaType},
		{"添付の口以外で multipart", "/kaizen/v1/cases",
			[]string{"Sec-Fetch-Site", "same-origin", "X-Requested-With", RequestedWith, "Content-Type", "multipart/form-data; boundary=x"}, http.StatusUnsupportedMediaType},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u := newUpstream(t)
			var identified atomic.Int32
			h := newRelay(t, u, func(cfg *Config) {
				cfg.AllowedOrigins = []string{"https://app-one.example.com"}
				cfg.Identify = func(r *http.Request) (Identity, error) {
					identified.Add(1)
					return signedIn(r)
				}
			})
			w := do(h, http.MethodPost, c.path, `{"kind":"bug"}`, c.headers...)
			if w.Code != c.want {
				t.Errorf("status が違う: got %d want %d (%s)", w.Code, c.want, w.Body.String())
			}
			if identified.Load() != 0 || u.hits.Load() != 0 {
				t.Errorf("断る前に身元を引いたか台帳へ送った: %d %d", identified.Load(), u.hits.Load())
			}
		})
	}
}

// 同じサイトからの書き込みは通る。Sec-Fetch-Site の無いブラウザは Origin がアプリ自身なら通る。
// 添付の口だけは multipart を通す。
func TestSameSiteWritesAllowed(t *testing.T) {
	u := newUpstream(t)
	h := newRelay(t, u, func(c *Config) { c.AllowedOrigins = []string{"https://App-One.example.com:443"} })
	for _, c := range []struct {
		name, path string
		headers    []string
	}{
		{"Sec-Fetch-Site が same-origin", "/kaizen/v1/cases",
			[]string{"Sec-Fetch-Site", "same-origin", "X-Requested-With", RequestedWith, "Content-Type", "application/json; charset=utf-8"}},
		{"Origin がアプリ自身", "/kaizen/v1/cases",
			[]string{"Origin", "https://app-one.example.com", "X-Requested-With", RequestedWith, "Content-Type", "application/json"}},
		{"添付は multipart", "/kaizen/v1/cases/app_one-12/attachments",
			[]string{"Sec-Fetch-Site", "same-origin", "X-Requested-With", RequestedWith, "Content-Type", "multipart/form-data; boundary=x"}},
	} {
		if w := do(h, http.MethodPost, c.path, "{}", c.headers...); w.Code != http.StatusOK {
			t.Errorf("%s: 通るはずが %d (%s)", c.name, w.Code, w.Body.String())
		}
	}
	// 読み出し（GET）は確かめない。よそのページは応答を読めない（CORS を許していない）。
	if w := do(h, http.MethodGet, "/kaizen/v1/cases", ""); w.Code != http.StatusOK {
		t.Errorf("読み出しが止まっている: %d", w.Code)
	}
}

// 部品は既読と試しの 1 通を、JSON の種類と空の本文で送る。そのまま通す。
func TestEmptyJSONBody(t *testing.T) {
	u := newUpstream(t)
	u.h = func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }
	h := newRelay(t, u, nil)
	for _, path := range []string{"/kaizen/v1/cases/app_one-12/reads", "/kaizen/v1/people/me/notify/test"} {
		w := write(h, http.MethodPost, path, "")
		if w.Code != http.StatusNoContent {
			t.Errorf("%s: 空の本文が通らない: %d (%s)", path, w.Code, w.Body.String())
		}
		u.mu.Lock()
		if u.body != "" || u.last.Header.Get("Content-Type") != "application/json" || u.last.Header.Get(HeaderPerson) != "u-1001" {
			t.Errorf("%s: 台帳へ送った形が違う: %q %v", path, u.body, u.last.Header)
		}
		u.mu.Unlock()
	}
}

// 身元の値に改行などがあれば送らない（ヘッダーを足されないように）。
func TestIdentityWithControlChars(t *testing.T) {
	u := newUpstream(t)
	h := newRelay(t, u, func(c *Config) {
		c.Identify = func(*http.Request) (Identity, error) {
			return Identity{Person: "u-1001\r\nX-Issuepost-Roles: approve"}, nil
		}
	})
	if w := do(h, http.MethodGet, "/kaizen/v1/cases", ""); w.Code != http.StatusInternalServerError {
		t.Errorf("改行を含む身元を送った: %d", w.Code)
	}
	if u.hits.Load() != 0 {
		t.Error("改行を含む身元で台帳へ送った")
	}
}

// 読んでよい顧客は、ログインの状態から付ける。ブラウザが送ったものは捨てる。
// 付けるものが無ければヘッダーごと付けない。カンマや改行を含む値は送らない。
func TestReadTenants(t *testing.T) {
	u := newUpstream(t)
	h := newRelay(t, u, func(c *Config) {
		c.Identify = func(*http.Request) (Identity, error) {
			return Identity{Person: "u-1001", Tenant: "tenant_a", ReadTenants: []string{"tenant_b", " ", "tenant_c"}}, nil
		}
	})
	r := httptest.NewRequest(http.MethodGet, "/kaizen/v1/cases", nil)
	r.Header.Set(HeaderReadTenants, "tenant_z")
	h.ServeHTTP(httptest.NewRecorder(), r)
	u.mu.Lock()
	got := u.last.Header.Values(HeaderReadTenants)
	u.mu.Unlock()
	if len(got) != 1 || got[0] != "tenant_b,tenant_c" {
		t.Errorf("読んでよい顧客が違う: %q", got)
	}

	// 無ければ付けない。ブラウザのものも送らない。
	h = newRelay(t, u, nil)
	r = httptest.NewRequest(http.MethodGet, "/kaizen/v1/cases", nil)
	r.Header.Set(HeaderReadTenants, "tenant_z")
	h.ServeHTTP(httptest.NewRecorder(), r)
	u.mu.Lock()
	got = u.last.Header.Values(HeaderReadTenants)
	u.mu.Unlock()
	if len(got) != 0 {
		t.Errorf("ブラウザの読んでよい顧客を送った: %q", got)
	}

	for _, bad := range []string{"tenant_b,tenant_z", "tenant_b\r\nX-Issuepost-Roles: operate"} {
		before := u.hits.Load()
		h = newRelay(t, u, func(c *Config) {
			c.Identify = func(*http.Request) (Identity, error) {
				return Identity{Person: "u-1001", ReadTenants: []string{bad}}, nil
			}
		})
		if w := do(h, http.MethodGet, "/kaizen/v1/cases", ""); w.Code != http.StatusInternalServerError {
			t.Errorf("%q: 送ってはいけない値で通した: %d", bad, w.Code)
		}
		if u.hits.Load() != before {
			t.Errorf("%q: 台帳へ送った", bad)
		}
	}
}

// 承認できる人も、ログインの状態から付ける。送れない値は、その人だけを外す（報告は止めない）。
// 付けるのは、報告と案件の変更だけ。人数は台帳の上限で切る。
func TestApprovers(t *testing.T) {
	u := newUpstream(t)
	send := func(method, path string, list []string) []string {
		h := newRelay(t, u, func(c *Config) {
			c.Identify = func(*http.Request) (Identity, error) {
				return Identity{Person: "u-1001", Approvers: list}, nil
			}
		})
		r := httptest.NewRequest(method, "/kaizen/"+path, strings.NewReader("{}"))
		r.Header.Set(HeaderApprovers, "u-9999")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("X-Requested-With", "issuepost")
		h.ServeHTTP(httptest.NewRecorder(), r)
		u.mu.Lock()
		defer u.mu.Unlock()
		return u.last.Header.Values(HeaderApprovers)
	}
	list := []string{"u-1", " ", "u-2,u-3", "u-4\r\nX-Issuepost-Roles: operate", "u-5", "u-1"}
	for _, c := range [][2]string{{http.MethodPost, "v1/cases"}, {http.MethodPatch, "v1/cases/app_one-1"}} {
		if got := send(c[0], c[1], list); len(got) != 1 || got[0] != "u-1,u-5" {
			t.Errorf("%v: 承認できる人が違う: %q", c, got)
		}
		if got := send(c[0], c[1], nil); len(got) != 0 {
			t.Errorf("%v: ブラウザの承認できる人を送った: %q", c, got)
		}
	}
	if got := send(http.MethodGet, "v1/cases", list); len(got) != 0 {
		t.Errorf("読むだけの要求に付けた: %q", got)
	}
	var many []string
	for i := 0; i < maxApprovers+9; i++ {
		many = append(many, "u-"+strings.Repeat("1", i+1))
	}
	if got := send(http.MethodPost, "v1/cases", many); len(got) != 1 || strings.Count(got[0], ",") != maxApprovers-1 {
		t.Errorf("人数を切っていない: %q", got)
	}
}

// 設定が足りなければ口を作らない。
func TestNewRejectsBadConfig(t *testing.T) {
	for _, c := range []Config{
		{LedgerURL: "http://ledger.example.com", Token: testToken, Identify: signedIn}, // 平文
		{LedgerURL: "https://ledger.example.com", Identify: signedIn},                  // 合言葉が無い
		{LedgerURL: "https://ledger.example.com", Token: testToken},                    // 身元の取り方が無い
		{LedgerURL: "https://ledger.example.com", Token: testToken, Identify: signedIn, Base: "kaizen"},
		{LedgerURL: "https://ledger.example.com", Token: testToken, Identify: signedIn, Base: "/kaizen/"},
		{LedgerURL: "not a url", Token: testToken, Identify: signedIn},
		{LedgerURL: "https://ledger.example.com", Token: testToken, Identify: signedIn,
			AllowedOrigins: []string{"https://app-one.example.com/kaizen"}}, // 起点に道が付いている
		{LedgerURL: "https://ledger.example.com", Token: testToken, Identify: signedIn,
			AllowedOrigins: []string{"http://app-one.example.com"}}, // 平文の起点
	} {
		if _, err := New(c); err == nil {
			t.Errorf("作ってはいけない口ができた: %+v", c)
		}
	}
}

// 名前の口はアプリの Names が答え、台帳へは送らない。頼んだ識別子の、空でない名前だけを返す。
func TestNamesAnsweredByApp(t *testing.T) {
	u := newUpstream(t)
	var gotID Identity
	var gotRefs []string
	h := newRelay(t, u, func(c *Config) {
		c.Names = func(r *http.Request, id Identity, refs []string) (map[string]string, error) {
			gotID, gotRefs = id, refs
			return map[string]string{"u-1001": "見本 一郎", "u-2002": " ", "u-9999": "頼んでいない人"}, nil
		}
	})
	w := do(h, http.MethodGet, "/kaizen/v1/names?refs=u-1001,u-2002,%20u-1001%20,&refs=u-3003", "")
	if w.Code != http.StatusOK {
		t.Fatalf("状態 %d・本文 %s", w.Code, w.Body.String())
	}
	if u.hits.Load() != 0 {
		t.Fatalf("台帳へ送った（%d 回）", u.hits.Load())
	}
	if gotID.Person != "u-1001" || gotID.Tenant != "tenant_a" {
		t.Fatalf("本人が違う: %+v", gotID)
	}
	if strings.Join(gotRefs, ",") != "u-1001,u-2002,u-3003" {
		t.Fatalf("識別子の並び・重なりの除き方が違う: %v", gotRefs)
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"names":{"u-1001":"見本 一郎"},"ok":true}` {
		t.Fatalf("本文が違う: %s", got)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Vary") != "Cookie" {
		t.Fatalf("人ごとの応答のヘッダーが無い: %v", w.Header())
	}
}

// Names が無ければ 404（部品は識別子をそのまま出す）。台帳へも送らない。
func TestNamesNotConfigured(t *testing.T) {
	u := newUpstream(t)
	h := newRelay(t, u, nil)
	w := do(h, http.MethodGet, "/kaizen/v1/names?refs=u-1001", "")
	if w.Code != http.StatusNotFound || u.hits.Load() != 0 {
		t.Fatalf("状態 %d・台帳へ %d 回", w.Code, u.hits.Load())
	}
}

// ログインしていなければ 401。多すぎる・長すぎる・制御文字の識別子は 400。Names のエラーは 500。
func TestNamesRejects(t *testing.T) {
	u := newUpstream(t)
	calls := 0
	names := func(r *http.Request, id Identity, refs []string) (map[string]string, error) {
		calls++
		return nil, errors.New("名簿を読めない")
	}
	anon := newRelay(t, u, func(c *Config) {
		c.Names = names
		c.Identify = func(*http.Request) (Identity, error) { return Identity{}, errors.New("ログインしていない") }
	})
	if w := do(anon, http.MethodGet, "/kaizen/v1/names?refs=u-1001", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("ログインしていないのに %d", w.Code)
	}
	h := newRelay(t, u, func(c *Config) { c.Names = names })
	many := make([]string, MaxNameRefs+1)
	for i := range many {
		many[i] = "u-" + strings.Repeat("1", 1) + string(rune('a'+i%26)) + strings.Repeat("x", i/26)
	}
	for _, q := range []string{
		"refs=" + strings.Join(many, ","),
		"refs=" + strings.Repeat("a", maxNameRefLen+1),
		"refs=u-1%0d%0aX",
	} {
		if w := do(h, http.MethodGet, "/kaizen/v1/names?"+q, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%.40s… が %d", q, w.Code)
		}
	}
	if calls != 0 {
		t.Fatalf("断るべき要求で Names を呼んだ（%d 回）", calls)
	}
	if w := do(h, http.MethodGet, "/kaizen/v1/names?refs=u-1001", ""); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), errNamesUnavailable) {
		t.Fatalf("Names のエラーが %d・%s", w.Code, w.Body.String())
	}
	// 識別子が無ければ Names を呼ばずに空で返す
	if w := do(h, http.MethodGet, "/kaizen/v1/names", ""); w.Code != http.StatusOK || calls != 1 {
		t.Fatalf("空の問い合わせが %d・呼んだ回数 %d", w.Code, calls)
	}
	if u.hits.Load() != 0 {
		t.Fatalf("台帳へ送った（%d 回）", u.hits.Load())
	}
}

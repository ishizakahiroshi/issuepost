package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ishizakahiroshi/doorpost/oplog"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// テストの fixture はすべて合成データ（example.com・app_one・tenant_a・u-1001）。
// 鍵は合成の 32 バイト（"synthetic-key-for-tests-only-32b" と "second-synthetic-key-for-tests!!"）。
const (
	testKey1 = "c3ludGhldGljLWtleS1mb3ItdGVzdHMtb25seS0zMmI="
	testKey2 = "c2Vjb25kLXN5bnRoZXRpYy1rZXktZm9yLXRlc3RzISE="

	reporter = "u-1001"
	sameHere = "u-1002"
	operator = "u-9001"
)

// fakeStore は知らせの側から見た台帳の代わり。
type fakeStore struct {
	mu        sync.Mutex
	notice    store.Notice
	disabled  map[string]bool
	endpoints map[string]store.Endpoint
	statuses  map[string]string
	rows      []store.Delivery
	delivered []uint64
	// cases は案件ごとの中身。書いていない番号は notice を返す。
	cases map[uint64]store.Notice
	// closed は終わった案件。
	closed map[uint64]bool
	// knowsErr は、同じ異常の知らせを引くときの失敗。
	knowsErr error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		notice: store.Notice{
			Number: "app_one-12", Source: "app_one", TenantRef: "tenant_a",
			Title: "月次の画面が保存できない", ReporterRef: reporter, People: []string{sameHere},
		},
		disabled:  map[string]bool{},
		endpoints: map[string]store.Endpoint{},
		statuses:  map[string]string{},
	}
}

func (s *fakeStore) CaseForNotice(_ context.Context, id uint64) (store.Notice, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.cases[id]; ok {
		return c, true, nil
	}
	return s.notice, true, nil
}

func (s *fakeStore) DisabledAmong(_ context.Context, _ string, refs []string) (map[string]bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]bool{}
	for _, r := range refs {
		if s.disabled[r] {
			out[r] = true
		}
	}
	return out, nil
}

func (s *fakeStore) EndpointsFor(_ context.Context, _ string, refs []string) (map[string]store.Endpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]store.Endpoint{}
	for _, r := range refs {
		if e, ok := s.endpoints[r]; ok {
			out[r] = e
		}
	}
	return out, nil
}

func (s *fakeStore) Endpoint(_ context.Context, _, p string) (store.Endpoint, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.endpoints[p]
	return e, ok, nil
}

func (s *fakeStore) SetEndpointStatus(_ context.Context, _, p, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statuses[p] = status
	return nil
}

func (s *fakeStore) RecordDeliveries(_ context.Context, rows []store.Delivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = append(s.rows, rows...)
	return nil
}

func (s *fakeStore) MarkReplyDelivered(_ context.Context, id uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delivered = append(s.delivered, id)
	return nil
}

// result は宛先と届け方ごとの結果を引く。無ければ空。
func (s *fakeStore) result(p, route string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if r.PersonRef == p && r.Route == route {
			return r.Result
		}
	}
	return ""
}

func (s *fakeStore) rowsFor(p string) []store.Delivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Delivery
	for _, r := range s.rows {
		if r.PersonRef == p {
			out = append(out, r)
		}
	}
	return out
}

// endpointServer は本人の登録の代わり（https）。届いた欄を覚える。
type endpointServer struct {
	srv   *httptest.Server
	hits  atomic.Int32
	mu    sync.Mutex
	forms []url.Values
}

func newEndpointServer(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *endpointServer {
	t.Helper()
	es := &endpointServer{}
	es.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		es.hits.Add(1)
		_ = r.ParseForm()
		es.mu.Lock()
		es.forms = append(es.forms, r.PostForm)
		es.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(es.srv.Close)
	return es
}

// host は許すホストの一覧に書く形（127.0.0.1:ポート）。
func (es *endpointServer) host() string { return strings.TrimPrefix(es.srv.URL, "https://") }

func (es *endpointServer) url(path string) string { return es.srv.URL + path }

// testConfig は検証を通した設定を作る。
func testConfig(t *testing.T, mutate func(*Config)) *Config {
	t.Helper()
	cfg := &Config{
		Enabled:              true,
		SendTimeoutSeconds:   2,
		EndpointAllowedHosts: []string{"chat.example.com"},
		EndpointPathPrefixes: []string{"/api/webhook/"},
		Keys:                 []Key{{ID: "k1", KeyBase64: testKey1}},
		CaseURLs:             []CaseURL{{Source: "app_one", Template: "https://app-one.example.com/kaizen#{number}"}},
	}
	if mutate != nil {
		mutate(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("設定が通らない: %v", err)
	}
	return cfg
}

func newTestNotifier(cfg *Config, st Store, transport http.RoundTripper) (*Notifier, *bytes.Buffer) {
	logs := &bytes.Buffer{}
	labels := map[string]string{"new": "未対応", "done": "完成"}
	return New(cfg, st, func(id string) string {
		if v, ok := labels[id]; ok {
			return v
		}
		return id
	}, oplog.New(logs), transport), logs
}

// seal は本人の登録を、保存される形にする。
func seal(t *testing.T, cfg *Config, raw, p string) store.Endpoint {
	t.Helper()
	ct, id, err := cfg.Seal(raw, "tenant_a", p)
	if err != nil {
		t.Fatalf("暗号にできない: %v", err)
	}
	return store.Endpoint{Ciphertext: ct, KeyID: id, Tail: Tail(raw)}
}

func statusEvent() Event {
	return Event{
		CaseID: 12, Trigger: TriggerStatus, TriggerID: 5, Actor: operator,
		Changes: []Change{{What: TriggerStatus, From: "new", To: "done"}},
	}
}

// --- 宛先 ---------------------------------------------------------------------

// 変更した本人は除く。同じ人は 1 回だけ。空は数えない。
func TestRecipients(t *testing.T) {
	got := Recipients(reporter, []string{sameHere, reporter, "", operator, sameHere}, operator)
	if strings.Join(got, ",") != reporter+","+sameHere {
		t.Errorf("宛先が違う: %v", got)
	}
	// 報告した人が自分で変えたら、自分には送らない（受入条件 26）。
	if got := Recipients(reporter, nil, reporter); len(got) != 0 {
		t.Errorf("自分の操作が自分に届く: %v", got)
	}
}

// 受け取らない設定の人には送らず、skipped_disabled を残す。変更した本人には行も作らない。
func TestDisabledAndActorAreNotSent(t *testing.T) {
	var got relayRequest
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"ok":true,"results":[{"to":"u-1001","status":"sent"}]}`)
	}))
	defer relay.Close()

	cfg := testConfig(t, func(c *Config) {
		c.Relays = []Relay{{Tenant: "*", URL: relay.URL + "/v1/send", Key: "synthetic-relay-key", Env: "staging"}}
	})
	st := newFakeStore()
	st.disabled[sameHere] = true
	st.notice.People = []string{sameHere, operator}
	n, _ := newTestNotifier(cfg, st, nil)
	n.Dispatch(statusEvent())
	n.Wait()

	if strings.Join(got.To, ",") != reporter {
		t.Errorf("中継へ渡した宛先が違う: %v", got.To)
	}
	if r := st.result(sameHere, RouteRelay); r != ResultSkippedDisabled {
		t.Errorf("受け取らない人の記録が違う: %q", r)
	}
	if rows := st.rowsFor(operator); len(rows) != 0 {
		t.Errorf("変更した本人の行がある: %+v", rows)
	}
	if r := st.result(reporter, RouteRelay); r != ResultOK {
		t.Errorf("報告した人の結果が違う: %q", r)
	}
}

// 中継が止まっていても、待てる数を超えた出来事は積まずに捨てる。働き手は増えない。
// 待つあいだ本文を丸ごと持たない（載せる 300 文字ぶんだけ残す）。
func TestDispatchQueueIsBounded(t *testing.T) {
	release := make(chan struct{})
	var (
		mu     sync.Mutex
		bodies []string
	)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got relayRequest
		_ = json.NewDecoder(r.Body).Decode(&got)
		mu.Lock()
		bodies = append(bodies, got.Body)
		mu.Unlock()
		<-release
		_, _ = io.WriteString(w, `{"ok":true,"results":[{"to":"u-1001","status":"sent"}]}`)
	}))
	defer relay.Close()

	cfg := testConfig(t, func(c *Config) {
		c.SendTimeoutSeconds = 30
		c.Relays = []Relay{{Tenant: "*", URL: relay.URL + "/v1/send", Key: "synthetic-relay-key", Env: "staging"}}
	})
	n, logs := newTestNotifier(cfg, newFakeStore(), nil)

	big := strings.Repeat("あ", 1<<18)
	const extra = 5
	total := queueSize + maxConcurrent + extra
	before := runtime.NumGoroutine()
	for i := 0; i < total; i++ {
		n.Dispatch(Event{CaseID: 12, Trigger: TriggerReply, TriggerID: uint64(i + 1), Actor: operator, Text: big})
	}
	// 働き手 8 つと、その 8 本の通信（送る側と受ける側）のぶんだけ増える。
	// 出来事ごとに流れを起こす形なら、出来事の数（269）を超えて増える。
	if grown := runtime.NumGoroutine() - before; grown > queueSize/2 {
		t.Errorf("出来事の数だけ流れが増えている: +%d", grown)
	}
	for _, ev := range drainCopy(n.queue) {
		if utf8.RuneCountInString(ev.Text) > maxTextRunes+1 {
			t.Fatalf("待つあいだ本文を丸ごと持っている: %d 文字", utf8.RuneCountInString(ev.Text))
		}
	}
	close(release)
	n.Wait()

	dropped := strings.Count(logs.String(), "queue_full")
	if dropped < extra || dropped > extra+maxConcurrent {
		t.Errorf("溢れた数が違う: %d（%d〜%d のはず）", dropped, extra, extra+maxConcurrent)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != total-dropped {
		t.Errorf("送った数が違う: %d want %d", len(bodies), total-dropped)
	}
	if b := bodies[0]; !strings.Contains(b, strings.Repeat("あ", maxTextRunes)+"…") || strings.Contains(b, strings.Repeat("あ", maxTextRunes+1)) {
		t.Errorf("返事を 300 文字で切っていない: %d 文字", utf8.RuneCountInString(b))
	}
}

// 正常送信・通知無効・キュー溢れ（送信前に処理できなかった場合）を案件の配送履歴で区別できる（#1）。
func TestDispatchRecordsUnattemptedWhenQueueFull(t *testing.T) {
	// 1. 通知無効: 配送履歴を何も残さない
	disabledCfg := testConfig(t, func(c *Config) { c.Enabled = false })
	disabledStore := newFakeStore()
	disabledN, _ := newTestNotifier(disabledCfg, disabledStore, nil)
	disabledN.Dispatch(statusEvent())
	disabledN.Wait()
	if len(disabledStore.rows) != 0 {
		t.Fatalf("通知無効なのに配送履歴が残った: %+v", disabledStore.rows)
	}

	// 2. 正常送信: ok が記録され、not_attempted は残らない
	okRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"results":[{"to":"u-1001","status":"sent"},{"to":"u-1002","status":"sent"}]}`)
	}))
	defer okRelay.Close()
	okCfg := testConfig(t, func(c *Config) {
		c.Relays = []Relay{{Tenant: "*", URL: okRelay.URL, Key: "synthetic-relay-key"}}
	})
	okStore := newFakeStore()
	okN, _ := newTestNotifier(okCfg, okStore, nil)
	okN.Dispatch(statusEvent())
	okN.Wait()
	if r := okStore.result(reporter, RouteRelay); r != ResultOK {
		t.Fatalf("正常送信の結果が違う: %q", r)
	}
	for _, row := range okStore.rows {
		if row.Result == ResultNotAttempted {
			t.Fatalf("正常送信なのに not_attempted が残った: %+v", row)
		}
	}

	// 3. キュー溢れ: 案件単位で not_attempted が配送履歴に残り、試行済み失敗と区別できる
	release := make(chan struct{})
	slowRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
		_, _ = io.WriteString(w, `{"ok":true,"results":[{"to":"u-1001","status":"sent"}]}`)
	}))
	defer slowRelay.Close()
	fullCfg := testConfig(t, func(c *Config) {
		c.SendTimeoutSeconds = 30
		c.Relays = []Relay{{Tenant: "*", URL: slowRelay.URL, Key: "synthetic-relay-key"}}
	})
	fullStore := newFakeStore()
	fullN, logs := newTestNotifier(fullCfg, fullStore, nil)
	const extra = 3
	total := queueSize + maxConcurrent + extra
	for i := 0; i < total; i++ {
		fullN.Dispatch(Event{CaseID: 12, Trigger: TriggerReply, TriggerID: uint64(i + 1), Actor: operator, Text: "synthetic-body"})
	}
	close(release)
	fullN.Wait()

	droppedLogs := strings.Count(logs.String(), "queue_full")
	if droppedLogs < extra {
		t.Fatalf("queue_full の件数が足りない: %d", droppedLogs)
	}
	unattempted := 0
	for _, row := range fullStore.rows {
		if row.CaseID == 12 && row.Result == ResultNotAttempted && row.PersonRef == "" {
			unattempted++
		}
	}
	if unattempted != droppedLogs {
		t.Errorf("未試行の配送履歴件数が queue_full と一致しない: got %d want %d", unattempted, droppedLogs)
	}
}

// drainCopy は列に積まれているものを、取り出さずに写す（同じ数だけ取り出して戻す）。
func drainCopy(q chan Event) []Event {
	var out []Event
	for i := len(q); i > 0; i-- {
		select {
		case ev := <-q:
			out = append(out, ev)
			q <- ev
		default:
			return out
		}
	}
	return out
}

// --- 中継 ---------------------------------------------------------------------

// 中継の語を記録の語へ寄せる。no_destination の人だけ、本人の登録へ回す。
func TestRelayResultMapping(t *testing.T) {
	var (
		auth string
		got  relayRequest
	)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"ok":true,"results":[
		  {"to":"u-1001","status":"no_destination"},
		  {"to":"u-1002","status":"failed","detail":"x"},
		  {"to":"u-1003","status":"sent"},
		  {"to":"u-1004","status":"no_destination"}]}`)
	}))
	defer relay.Close()
	ep := newEndpointServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	})

	cfg := testConfig(t, func(c *Config) {
		c.EndpointAllowedHosts = []string{ep.host()}
		c.Relays = []Relay{{Tenant: "tenant_a", URL: relay.URL + "/v1/send", Key: "synthetic-relay-key", Env: "本番"}}
	})
	st := newFakeStore()
	st.notice.People = []string{"u-1002", "u-1003", "u-1004", "u-1005"}
	st.endpoints[reporter] = seal(t, cfg, ep.url("/api/webhook/tok-abcd"), reporter)
	n, _ := newTestNotifier(cfg, st, ep.srv.Client().Transport)
	n.Dispatch(statusEvent())
	n.Wait()

	if auth != "Bearer synthetic-relay-key" {
		t.Errorf("中継の合言葉が付いていない: %q", auth)
	}
	if got.Env != "本番" || !strings.HasPrefix(got.Subject, "[app_one-12] ") || len(got.To) != 5 {
		t.Errorf("中継へ渡した中身が違う: %+v", got)
	}

	cases := []struct {
		p, route, want string
	}{
		{reporter, RouteRelay, ResultNoRoute},
		{reporter, RouteEndpoint, ResultOK}, // 本人の登録へ回った
		{"u-1002", RouteRelay, ResultHTTPError},
		{"u-1003", RouteRelay, ResultOK},
		{"u-1004", RouteRelay, ResultNoRoute},
		{"u-1005", RouteRelay, ResultBadResponse}, // 中継が答えなかった
	}
	for _, c := range cases {
		if r := st.result(c.p, c.route); r != c.want {
			t.Errorf("%s/%s: got %q want %q", c.p, c.route, r, c.want)
		}
	}
	// 本人の登録が無い人は、中継の no_route の 1 行だけ。
	if rows := st.rowsFor("u-1004"); len(rows) != 1 {
		t.Errorf("登録の無い人の行の数が違う: %+v", rows)
	}
	if ep.hits.Load() != 1 {
		t.Errorf("本人の登録へ送った回数が違う: %d", ep.hits.Load())
	}
	if st.statuses[reporter] != ResultOK {
		t.Errorf("直近の結果が残っていない: %q", st.statuses[reporter])
	}
}

// 中継が 2xx でない・形の違う応答・ok が false のとき、全員が同じ結果になる。
func TestRelayFailureModes(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"500", http.StatusInternalServerError, `{"ok":false}`, ResultHTTPError},
		{"JSON でない", http.StatusOK, `<html>`, ResultBadResponse},
		{"ok が無い", http.StatusOK, `{"results":[]}`, ResultBadResponse},
		{"ok が false", http.StatusOK, `{"ok":false,"results":[]}`, ResultHTTPError},
		{"転送", http.StatusFound, ``, ResultHTTPError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int32
			relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if c.status == http.StatusFound {
					http.Redirect(w, r, "/elsewhere", http.StatusFound)
					return
				}
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}))
			defer relay.Close()
			cfg := testConfig(t, func(cf *Config) {
				cf.Relays = []Relay{{Tenant: "*", URL: relay.URL, Key: "synthetic-relay-key"}}
			})
			st := newFakeStore()
			n, _ := newTestNotifier(cfg, st, nil)
			n.Dispatch(statusEvent())
			n.Wait()
			for _, p := range []string{reporter, sameHere} {
				if r := st.result(p, RouteRelay); r != c.want {
					t.Errorf("%s: got %q want %q", p, r, c.want)
				}
			}
			if hits.Load() != 1 {
				t.Errorf("中継へ送った回数が違う（転送を追っている？）: %d", hits.Load())
			}
		})
	}
}

// 中継が時間の上限までに答えなければ timeout。
func TestRelayTimeout(t *testing.T) {
	release := make(chan struct{})
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer relay.Close()
	defer close(release)

	cfg := testConfig(t, func(c *Config) {
		c.SendTimeoutSeconds = 1
		c.Relays = []Relay{{Tenant: "*", URL: relay.URL, Key: "synthetic-relay-key"}}
	})
	st := newFakeStore()
	n, _ := newTestNotifier(cfg, st, nil)
	started := time.Now()
	n.Dispatch(statusEvent())
	n.Wait()
	if r := st.result(reporter, RouteRelay); r != ResultTimeout {
		t.Errorf("時間切れが timeout になっていない: %q", r)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("時間の上限で切れていない: %v", took)
	}
}

// --- 本人の登録 ---------------------------------------------------------------

// 欄の名前は設定で変えられる。2xx で JSON の ok が true なら ok、false なら bad_response。
func TestEndpointPostAndResult(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"ok が true", http.StatusOK, `{"ok":true}`, ResultOK},
		{"JSON でない 2xx", http.StatusNoContent, ``, ResultOK},
		{"ok の無い JSON", http.StatusOK, `{"id":1}`, ResultOK},
		{"ok が false", http.StatusOK, `{"ok":false,"error":"x"}`, ResultBadResponse},
		{"400", http.StatusBadRequest, `bad`, ResultHTTPError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ep := newEndpointServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			})
			cfg := testConfig(t, func(cf *Config) {
				cf.EndpointAllowedHosts = []string{ep.host()}
				cf.EndpointTitleField = "subject"
				cf.EndpointTextField = "message"
			})
			st := newFakeStore()
			st.notice.People = nil
			st.endpoints[reporter] = seal(t, cfg, ep.url("/api/webhook/tok-abcd"), reporter)
			n, _ := newTestNotifier(cfg, st, ep.srv.Client().Transport)
			n.Dispatch(statusEvent())
			n.Wait()

			if r := st.result(reporter, RouteEndpoint); r != c.want {
				t.Errorf("got %q want %q", r, c.want)
			}
			ep.mu.Lock()
			form := ep.forms[0]
			ep.mu.Unlock()
			if !strings.HasPrefix(form.Get("subject"), "[app_one-12] ") || form.Get("message") == "" {
				t.Errorf("欄の名前が設定どおりでない: %v", form)
			}
		})
	}
}

// **転送を追わない。**追った先は、登録した相手とは限らない。
func TestEndpointRedirectNotFollowed(t *testing.T) {
	ep := newEndpointServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/webhook/elsewhere", http.StatusTemporaryRedirect)
	})
	cfg := testConfig(t, func(c *Config) { c.EndpointAllowedHosts = []string{ep.host()} })
	st := newFakeStore()
	st.notice.People = nil
	st.endpoints[reporter] = seal(t, cfg, ep.url("/api/webhook/tok-abcd"), reporter)
	n, _ := newTestNotifier(cfg, st, ep.srv.Client().Transport)
	n.Dispatch(statusEvent())
	n.Wait()

	if ep.hits.Load() != 1 {
		t.Errorf("転送を追っている: %d 回", ep.hits.Load())
	}
	if r := st.result(reporter, RouteEndpoint); r != ResultHTTPError {
		t.Errorf("転送が成功として扱われている: %q", r)
	}
}

// 登録した後に許すホストが変わったら、古い登録へは送らない。
func TestEndpointRecheckedBeforeSend(t *testing.T) {
	ep := newEndpointServer(t, func(w http.ResponseWriter, _ *http.Request) {})
	cfg := testConfig(t, func(c *Config) { c.EndpointAllowedHosts = []string{ep.host()} })
	sealed := seal(t, cfg, ep.url("/api/webhook/tok-abcd"), reporter)

	// 設定が変わった（同じ鍵で、許すホストだけが違う）。
	changed := testConfig(t, nil)
	st := newFakeStore()
	st.notice.People = nil
	st.endpoints[reporter] = sealed
	n, _ := newTestNotifier(changed, st, ep.srv.Client().Transport)
	n.Dispatch(statusEvent())
	n.Wait()
	if ep.hits.Load() != 0 {
		t.Error("許されなくなった宛先へ送っている")
	}
	if r := st.result(reporter, RouteEndpoint); r != ResultNotAllowed {
		t.Errorf("got %q", r)
	}
	if st.statuses[reporter] != ResultNotAllowed {
		t.Errorf("直近の結果が残っていない: %q", st.statuses[reporter])
	}
}

// 中継も本人の登録も無ければ no_route を残す。
func TestNoRoute(t *testing.T) {
	cfg := testConfig(t, nil)
	st := newFakeStore()
	n, _ := newTestNotifier(cfg, st, nil)
	n.Dispatch(statusEvent())
	n.Wait()
	for _, p := range []string{reporter, sameHere} {
		if r := st.result(p, RouteEndpoint); r != ResultNoRoute {
			t.Errorf("%s: got %q", p, r)
		}
	}
}

// 元栓が閉じていれば、何も送らず何も残さない。
func TestDisabledConfigSendsNothing(t *testing.T) {
	cfg := testConfig(t, func(c *Config) { c.Enabled = false })
	st := newFakeStore()
	n, _ := newTestNotifier(cfg, st, nil)
	n.Dispatch(statusEvent())
	n.Wait()
	if len(st.rows) != 0 {
		t.Errorf("閉じているのに記録した: %+v", st.rows)
	}
	if r, _ := n.SendTest(context.Background(), "tenant_a", reporter); r != ResultNotAllowed {
		t.Errorf("閉じているのに試しの 1 通を送ろうとした: %q", r)
	}
}

// 返事が報告した人へ ok で届いたときだけ、届いた日時を入れる。
func TestReplyDeliveredOnlyWhenReporterGotIt(t *testing.T) {
	for _, c := range []struct {
		status string
		marked bool
	}{{"sent", true}, {"failed", false}} {
		relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"ok":true,"results":[{"to":"u-1001","status":"`+c.status+`"},{"to":"u-1002","status":"sent"}]}`)
		}))
		cfg := testConfig(t, func(cf *Config) {
			cf.Relays = []Relay{{Tenant: "*", URL: relay.URL, Key: "synthetic-relay-key"}}
		})
		st := newFakeStore()
		n, _ := newTestNotifier(cfg, st, nil)
		n.Dispatch(Event{CaseID: 12, Trigger: TriggerReply, TriggerID: 77, Actor: operator, Text: "直りました。"})
		n.Wait()
		relay.Close()

		marked := len(st.delivered) == 1 && st.delivered[0] == 77
		if marked != c.marked {
			t.Errorf("中継の %s: 届いた日時の扱いが違う: %v", c.status, st.delivered)
		}
		for _, r := range st.rows {
			if r.Trigger != TriggerReply || r.TriggerID != 77 || r.CaseID != 12 {
				t.Errorf("記録の出来事が違う: %+v", r)
			}
		}
	}
}

// 新しい人の報告は運営側の部屋へ 1 通。宛先の人は空。
func TestOperatorRoom(t *testing.T) {
	var form url.Values
	room := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = r.PostForm
	}))
	defer room.Close()
	cfg := testConfig(t, func(c *Config) { c.OperatorRoom = Room{URL: room.URL + "/api/webhook/room"} })
	st := newFakeStore()
	n, _ := newTestNotifier(cfg, st, nil)
	n.Dispatch(Event{CaseID: 12, Trigger: TriggerNewCase, Actor: reporter})
	n.Wait()

	if len(st.rows) != 1 {
		t.Fatalf("記録の数が違う: %+v", st.rows)
	}
	r := st.rows[0]
	if r.Route != RouteOperatorRoom || r.PersonRef != "" || r.Result != ResultOK || r.Trigger != TriggerNewCase {
		t.Errorf("記録が違う: %+v", r)
	}
	if form.Get("title") != "[app_one-12] 新しい報告が届きました" {
		t.Errorf("件名が違う: %q", form.Get("title"))
	}
}

// enabled = false の部屋へは送らず、記録も残さない。URL は残したまま止められる。
func TestOperatorRoomSwitchedOff(t *testing.T) {
	posted := 0
	room := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posted++
	}))
	defer room.Close()
	off := false
	cfg := testConfig(t, func(c *Config) {
		c.OperatorRoom = Room{URL: room.URL + "/api/webhook/room", Enabled: &off}
	})
	st := newFakeStore()
	n, _ := newTestNotifier(cfg, st, nil)
	n.Dispatch(Event{CaseID: 12, Trigger: TriggerNewCase, Actor: reporter})
	n.Wait()

	if posted != 0 || len(st.rows) != 0 {
		t.Errorf("止めた部屋へ送った: posted=%d rows=%+v", posted, st.rows)
	}
}

// 送るかどうかは、URL があって止める設定が無いときだけ。
func TestRoomOn(t *testing.T) {
	on, off := true, false
	cases := []struct {
		name string
		room Room
		want bool
	}{
		{"URL だけ", Room{URL: "https://chat.example.com/r"}, true},
		{"URL と enabled = true", Room{URL: "https://chat.example.com/r", Enabled: &on}, true},
		{"URL と enabled = false", Room{URL: "https://chat.example.com/r", Enabled: &off}, false},
		{"URL が無い", Room{Enabled: &on}, false},
		{"URL が空白だけ", Room{URL: "  "}, false},
	}
	for _, c := range cases {
		if got := c.room.On(); got != c.want {
			t.Errorf("%s: On() = %v, want %v", c.name, got, c.want)
		}
	}
}

// 試しの 1 通。登録が無ければ no_endpoint、あれば送って直近の結果を残す。
func TestSendTest(t *testing.T) {
	ep := newEndpointServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	cfg := testConfig(t, func(c *Config) { c.EndpointAllowedHosts = []string{ep.host()} })
	st := newFakeStore()
	n, _ := newTestNotifier(cfg, st, ep.srv.Client().Transport)

	if r, err := n.SendTest(context.Background(), "tenant_a", reporter); err != nil || r != ResultNoEndpoint {
		t.Errorf("登録が無いときの結果が違う: %q %v", r, err)
	}
	st.endpoints[reporter] = seal(t, cfg, ep.url("/api/webhook/tok-abcd"), reporter)
	if r, err := n.SendTest(context.Background(), "tenant_a", reporter); err != nil || r != ResultOK {
		t.Errorf("試しの 1 通の結果が違う: %q %v", r, err)
	}
	if st.statuses[reporter] != ResultOK || ep.hits.Load() != 1 {
		t.Errorf("直近の結果か送った回数が違う: %q %d", st.statuses[reporter], ep.hits.Load())
	}
}

// --- 中身 ---------------------------------------------------------------------

// 件名は 60 文字、返事か理由は 300 文字で切る。本文・ほかの人の識別子は載せない。
func TestComposeMessage(t *testing.T) {
	long := strings.Repeat("あ", 70)
	n := store.Notice{Number: "app_one-12", Source: "app_one", Title: long, ReporterRef: reporter, People: []string{sameHere}}
	ev := Event{
		Trigger: TriggerStatus,
		Changes: []Change{
			{What: TriggerStatus, From: "new", To: "done"},
			{What: TriggerAssignee, From: "", To: "u-7777"},
		},
		Text: strings.Repeat("い", 310),
	}
	label := func(id string) string { return map[string]string{"new": "未対応", "done": "完成"}[id] }
	m := compose(n, ev, label, "https://app-one.example.com/kaizen#app_one-12")

	if m.Subject != "[app_one-12] 状態が変わりました" {
		t.Errorf("件名が違う: %q", m.Subject)
	}
	for _, want := range []string{
		"件名: " + strings.Repeat("あ", 60) + "…",
		"変わったこと: 状態 未対応 → 完成",
		"変わったこと: 担当が変わりました",
		"理由: " + strings.Repeat("い", 300) + "…",
		"開く: https://app-one.example.com/kaizen#app_one-12",
	} {
		if !strings.Contains(m.Body, want) {
			t.Errorf("本文に %q が無い:\n%s", want, m.Body)
		}
	}
	for _, forbidden := range []string{"u-7777", reporter, sameHere} {
		if strings.Contains(m.Body, forbidden) || strings.Contains(m.Subject, forbidden) {
			t.Errorf("人の識別子 %q が載っている:\n%s", forbidden, m.Body)
		}
	}

	reply := compose(n, Event{Trigger: TriggerReply, Text: "直りました。"}, label, "")
	if reply.Subject != "[app_one-12] 返事が届きました" || !strings.Contains(reply.Body, "返事: 直りました。") {
		t.Errorf("返事の中身が違う: %+v", reply)
	}
	if strings.Contains(reply.Body, "開く:") {
		t.Error("開く先が無いのに行がある")
	}
	// 場所の材料が無いときは、場所の行を出さない。
	if strings.Contains(reply.Body, "場所:") {
		t.Errorf("場所が無いのに場所の行がある:\n%s", reply.Body)
	}
}

// 新しい案件の知らせは、どこで起きたか（環境・画面）と種別を載せる。
// 検知した異常の見出しは「異常を検知しました」、人の報告は「新しい報告が届きました」。
func TestComposeNewCase(t *testing.T) {
	label := func(id string) string {
		return map[string]string{"bug": "不具合", "request": "要望", "staging": "検証"}[id]
	}
	detected := store.Notice{Number: "app_one-17", Source: "app_one", Title: "GET /api/v1/x 500",
		Origin: "detected", Kind: "bug", Environment: "staging", ScreenID: "SCR-001"}
	m := compose(detected, Event{Trigger: TriggerNewCase}, label, "")
	if m.Subject != "[app_one-17] 異常を検知しました" {
		t.Errorf("検知した異常の見出しが違う: %q", m.Subject)
	}
	for _, want := range []string{"場所: 環境 検証・画面 SCR-001", "種別: 不具合"} {
		if !strings.Contains(m.Body, want) {
			t.Errorf("本文に %q が無い:\n%s", want, m.Body)
		}
	}

	human := store.Notice{Number: "app_one-18", Source: "app_one", Title: "保存できない",
		ReporterRef: reporter, Origin: "human", Kind: "request", Environment: "staging"}
	h := compose(human, Event{Trigger: TriggerNewCase, Actor: reporter}, label, "")
	if h.Subject != "[app_one-18] 新しい報告が届きました" {
		t.Errorf("人の報告の見出しが違う: %q", h.Subject)
	}
	if !strings.Contains(h.Body, "場所: 環境 検証") || strings.Contains(h.Body, "画面") {
		t.Errorf("画面が無いときの場所の行が違う:\n%s", h.Body)
	}
	if !strings.Contains(h.Body, "種別: 要望") || strings.Contains(h.Body, reporter) {
		t.Errorf("人の報告の本文が違う:\n%s", h.Body)
	}
}

// 開く先は source ごとの形に番号を入れる。形が無ければ空。
func TestCaseURL(t *testing.T) {
	cfg := testConfig(t, nil)
	if got := cfg.CaseURL("app_one", "app_one-12"); got != "https://app-one.example.com/kaizen#app_one-12" {
		t.Errorf("開く先が違う: %q", got)
	}
	if got := cfg.CaseURL("app_two", "app_two-1"); got != "" {
		t.Errorf("形の無いアプリに開く先がある: %q", got)
	}
}

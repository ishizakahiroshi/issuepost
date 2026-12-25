package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ishizakahiroshi/doorpost/oplog"
	"github.com/ishizakahiroshi/doorpost/respond"

	"github.com/ishizakahiroshi/issuepost/internal/component"
	"github.com/ishizakahiroshi/issuepost/internal/notify"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// テストの fixture はすべて合成データ（example.com・app_one・tenant_a・u-1001）。

const (
	person      = "u-1001"
	otherPerson = "u-1002"
)

// --- 人ごとの口の代わり --------------------------------------------------------

func (f *fakeLedger) CaseExtras(_ context.Context, caseID uint64) (store.Extras, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.extrasFor = caseID
	if f.err != nil {
		return store.Extras{}, f.err
	}
	return f.extras, nil
}

func (f *fakeLedger) NotifyStates(_ context.Context, ids []uint64) (map[uint64]store.NotifyState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifyAsked = append(f.notifyAsked, ids...)
	if f.err != nil {
		return nil, f.err
	}
	return f.notifyStates, nil
}

func (f *fakeLedger) LastNotice(_ context.Context, _ uint64) (store.LastNotice, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lastNotice == nil {
		return store.LastNotice{}, false, f.err
	}
	return *f.lastNotice, true, f.err
}

func (f *fakeLedger) ApprovalNotifyState(context.Context, uint64) (store.NotifyState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.approvalNotify, f.err
}

func (f *fakeLedger) MarkRead(_ context.Context, filter store.Filter, _, viewer string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastFilter = filter
	f.lastViewer = viewer
	if f.err != nil {
		return false, f.err
	}
	return f.itemFound, nil
}

func (f *fakeLedger) InvolvedCases(_ context.Context, _ string, ids []uint64) (map[uint64]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := map[uint64]bool{}
	for _, id := range ids {
		if f.involved[id] {
			out[id] = true
		}
	}
	return out, nil
}

func (f *fakeLedger) Unread(_ context.Context, filter store.Filter, p string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastFilter = filter
	f.lastViewer = p
	if f.err != nil {
		return nil, f.err
	}
	return f.unread, nil
}

func (f *fakeLedger) NotifySettings(_ context.Context, tenant, p string) (store.NotifySettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastPersonAt = [2]string{tenant, p}
	if f.err != nil {
		return store.NotifySettings{}, f.err
	}
	return f.settings, nil
}

func (f *fakeLedger) SetNotifyEnabled(_ context.Context, tenant, p string, enabled bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastPersonAt = [2]string{tenant, p}
	f.lastEnabled = &enabled
	return f.err
}

func (f *fakeLedger) SaveEndpoint(_ context.Context, tenant, p string, e store.NewEndpoint) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastPersonAt = [2]string{tenant, p}
	f.lastEndpoint = &e
	return f.err
}

func (f *fakeLedger) ClearEndpoint(_ context.Context, tenant, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastPersonAt = [2]string{tenant, p}
	f.cleared = true
	return f.err
}

// fakeNotifier は知らせを送る口の代わり。渡された出来事を覚える。
type fakeNotifier struct {
	mu         sync.Mutex
	events     []notify.Event
	testResult string
	testAt     [2]string
}

func (n *fakeNotifier) Dispatch(ev notify.Event) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, ev)
}

func (n *fakeNotifier) SendTest(_ context.Context, tenant, p string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.testAt = [2]string{tenant, p}
	return n.testResult, nil
}

func (n *fakeNotifier) snapshot() []notify.Event {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]notify.Event(nil), n.events...)
}

// notifyTOML は知らせと画面の言葉を書いた版。実値は 1 つも入っていない。
const notifyTOML = `
[notify]
enabled = true
endpoint_allowed_hosts = ["chat.example.com"]
endpoint_path_prefixes = ["/api/webhook/"]

[[notify.keys]]
id = "k1"
key_base64 = "c3ludGhldGljLWtleS1mb3ItdGVzdHMtb25seS0zMmI="

[labels.ja]
bug = "不具合"
new = "未対応"
done = "完成"
us = "こちら待ち"
`

// twoTenants は合言葉の範囲に顧客が 2 つある形（中継の口が複数の顧客を受け持つ）。
func twoTenants(toml string) string {
	return strings.Replace(toml, `tenant = ["tenant_a"]`, `tenant = ["tenant_a", "tenant_b"]`, 1)
}

func newNotifyHarness(t *testing.T, toml string) (*harness, *fakeNotifier) {
	t.Helper()
	cfg, err := decode(t, toml)
	if err != nil {
		t.Fatalf("設定が読めない: %v", err)
	}
	led := &fakeLedger{}
	files := &fakeFiles{}
	logs := &bytes.Buffer{}
	n := &fakeNotifier{}
	srv := New(cfg, led, files, oplog.New(logs))
	srv.SetNotifier(n)
	return &harness{handler: srv.Handler(), srv: srv, ledger: led, files: files, logs: logs, cfg: cfg}, n
}

// as は身元のヘッダー付きで 1 要求を送る。headers は名前と値の組を並べたもの。
func (h *harness) as(method, path, key, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Add(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}

// --- 取り決め 1: 身元のヘッダー -------------------------------------------------

// 元の ID と約束の期日はアプリのサーバーだけが付ける。ブラウザ（身元がある）から来たら断る。
// 受けると、期日は役割なしで決められ、元の ID は先に名乗った人の案件に本物の報告が吸い込まれる。
func TestIdentityRejectsServerOnlyFields(t *testing.T) {
	for _, extra := range []string{`"legacy_ref":"1043"`, `"promised_due":"2026-12-31"`} {
		h := newHarness(t)
		body := `{"kind":"bug","title":"t","body":"b",` + extra + `}`
		wantError(t, h.as(http.MethodPost, "/v1/cases", keyAppOne, body,
			HeaderPerson, person, HeaderTenant, "tenant_a", HeaderRoles, ""), http.StatusBadRequest, respond.InvalidRequest)
		if calls, _ := h.ledger.snapshot(); calls != 0 {
			t.Errorf("%s で台帳が呼ばれた", extra)
		}
	}
}

// 同じ元の ID が別の顧客の案件にあるとき、その番号を返さずに 409 で断る。
func TestLegacyRefTakenByOtherTenant(t *testing.T) {
	h := newHarness(t)
	h.ledger.err = store.ErrLegacyTaken
	w := h.post(keyAppOne, humanCase(`"legacy_ref":"1042"`))
	wantError(t, w, http.StatusConflict, errLegacyTaken)
	if strings.Contains(w.Body.String(), "app_one-") {
		t.Errorf("別の顧客の案件の番号を返している: %s", w.Body.String())
	}
}

// 人のヘッダーがあるとき、本文の reporter_ref と tenant_ref は捨ててヘッダーの値を使う。
// 部品は出どころを書かないので、人の報告として受ける。
func TestIdentityOverridesReporterAndTenant(t *testing.T) {
	h := newHarnessWith(t, twoTenants(exampleTOML))
	body := `{"kind":"bug","title":"保存できない","body":"押すと戻る。",
	  "reporter_ref":"u-9999","tenant_ref":"tenant_a","place":{"screen_id":"monthly-sheet"}}`
	w := h.as(http.MethodPost, "/v1/cases", keyAppOne, body,
		HeaderPerson, person, HeaderTenant, "tenant_b")
	if w.Code != http.StatusCreated {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	_, saved := h.ledger.snapshot()
	if saved.ReporterRef != person {
		t.Errorf("報告した人がヘッダーの人になっていない: %q", saved.ReporterRef)
	}
	if saved.TenantRef != "tenant_b" {
		t.Errorf("顧客がヘッダーの値になっていない: %q", saved.TenantRef)
	}
	if saved.Origin != originHuman {
		t.Errorf("出どころが人の報告になっていない: %q", saved.Origin)
	}
}

// ヘッダーの顧客が合言葉の範囲の外なら 403。台帳は呼ばれない。
func TestIdentityTenantOutOfScope(t *testing.T) {
	h := newHarness(t)
	w := h.as(http.MethodPost, "/v1/cases", keyAppOne, humanCase(""),
		HeaderPerson, person, HeaderTenant, "tenant_z")
	wantError(t, w, http.StatusForbidden, errOutOfScope)
	if calls, _ := h.ledger.snapshot(); calls != 0 {
		t.Error("範囲の外なのに台帳が呼ばれた")
	}
	// 読み出しも同じ。
	wantError(t, h.as(http.MethodGet, "/v1/cases", keyAppOne, "",
		HeaderPerson, person, HeaderTenant, "tenant_z"), http.StatusForbidden, errOutOfScope)
}

// 範囲に顧客が複数あるのに、ヘッダーが顧客を付けていなければ決められない。
func TestIdentityAmbiguousTenant(t *testing.T) {
	h := newHarnessWith(t, twoTenants(exampleTOML))
	wantError(t, h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person),
		http.StatusBadRequest, respond.InvalidRequest)
}

// 人のヘッダーが無いのに顧客や役割のヘッダーがある呼び出しは弾く。
// 通すと、役割で止めないサーバー同士の呼び出しとして扱われてしまう。
func TestIdentityHeadersWithoutPerson(t *testing.T) {
	h := newHarness(t)
	wantError(t, h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderRoles, "operate"),
		http.StatusBadRequest, errPersonRequired)
	wantError(t, h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderTenant, "tenant_a"),
		http.StatusBadRequest, errPersonRequired)
	wantError(t, h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, ""),
		http.StatusBadRequest, errPersonRequired)
}

// 知らない役割は黙って捨てない。
func TestIdentityUnknownRole(t *testing.T) {
	h := newHarness(t)
	wantError(t, h.as(http.MethodGet, "/v1/cases", keyAppOne, "",
		HeaderPerson, person, HeaderRoles, "operate,admin"), http.StatusBadRequest, respond.InvalidRequest)
}

// 身元があるときは、読み書きの範囲をその人の顧客に絞る。
func TestIdentityNarrowsToTenant(t *testing.T) {
	h := newHarnessWith(t, twoTenants(exampleTOML))
	if w := h.as(http.MethodGet, "/v1/cases", keyAppOne, "",
		HeaderPerson, person, HeaderTenant, "tenant_b"); w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	f := h.ledger.filterSnapshot()
	if len(f.Tenants) != 1 || f.Tenants[0] != "tenant_b" {
		t.Errorf("その人の顧客に絞られていない: %+v", f.Tenants)
	}
	if len(f.Sources) != 1 || f.Sources[0] != "app_one" {
		t.Errorf("出どころの絞り込みが落ちている: %+v", f.Sources)
	}
}

// 書き換えは役割で止める。状態は operate、承認は approve、担当は assign。
func TestPatchRoleChecks(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		roles string
		want  int
	}{
		{"状態に operate が無い", `{"status":"done"}`, "approve,assign", http.StatusForbidden},
		{"状態に operate がある", `{"status":"done"}`, "operate", http.StatusOK},
		{"期日に operate が無い", `{"promised_due":"2026-12-24"}`, "", http.StatusForbidden},
		{"承認に approve が無い", `{"approval_state":"approved"}`, "operate", http.StatusForbidden},
		{"承認に approve がある", `{"approval_state":"approved"}`, "approve", http.StatusOK},
		{"保留の期限に approve が要る", `{"approval_state":"on_hold","hold_until":"2026-12-24"}`, "approve", http.StatusOK},
		{"担当に assign が無い", `{"assignee_ref":"u-1002"}`, "operate,approve", http.StatusForbidden},
		{"担当に assign がある", `{"assignee_ref":"u-1002"}`, "assign", http.StatusOK},
		{"状態と担当を同時に変えるなら両方要る", `{"status":"done","assignee_ref":"u-1002"}`, "assign", http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.ledger.itemFound = true
			w := h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, c.body,
				HeaderPerson, person, HeaderRoles, c.roles)
			if w.Code != c.want {
				t.Fatalf("status が違う: got %d want %d (%s)", w.Code, c.want, w.Body.String())
			}
			if c.want == http.StatusForbidden {
				wantError(t, w, http.StatusForbidden, errRoleRequired)
				if calls, _ := h.ledger.snapshot(); calls != 0 {
					t.Error("役割が無いのに台帳が呼ばれた")
				}
			}
		})
	}
}

// ヘッダーの無い呼び出しは、役割で止めない（今の動きを変えない）。
func TestHeaderlessPatchNeedsNoRole(t *testing.T) {
	h := newHarness(t)
	h.ledger.itemFound = true
	w := h.patch(`{"status":"done","assignee_ref":"u-1002","actor_ref":"u-9001"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if h.ledger.lastChanges.ActorRef != "u-9001" {
		t.Errorf("ヘッダーの無い呼び出しで actor_ref が変わっている: %q", h.ledger.lastChanges.ActorRef)
	}
}

// 本文の actor_ref は捨てて、ヘッダーの人を変えた人にする（case_events.actor_ref）。
func TestPatchActorIsHeaderPerson(t *testing.T) {
	h := newHarness(t)
	h.ledger.itemFound = true
	w := h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne,
		`{"status":"done","actor_ref":"u-9999"}`, HeaderPerson, person, HeaderRoles, "operate")
	if w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if got := h.ledger.lastChanges.ActorRef; got != person {
		t.Errorf("変えた人がヘッダーの人になっていない: %q", got)
	}
}

// 担当は null で外す。空文字は受けない（書き損じで担当が消えないように）。
func TestPatchAssignee(t *testing.T) {
	h := newHarness(t)
	h.ledger.itemFound = true
	if w := h.patch(`{"assignee_ref":null}`); w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if a := h.ledger.lastChanges.Assignee; a == nil || *a != "" {
		t.Errorf("担当を外す指示が渡っていない: %+v", a)
	}
	if w := h.patch(`{"assignee_ref":"u-1002"}`); w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if a := h.ledger.lastChanges.Assignee; a == nil || *a != "u-1002" {
		t.Errorf("担当が渡っていない: %+v", a)
	}
	wantError(t, h.patch(`{"assignee_ref":""}`), http.StatusBadRequest, respond.InvalidRequest)
}

// 返事は operate が要り、本文の author_ref は捨ててヘッダーの人にする（case_replies.author_ref）。
// 部品は author_ref を送らないので、無くても受ける。
func TestReplyUsesHeaderPerson(t *testing.T) {
	h := newHarness(t)
	h.ledger.itemFound = true

	wantError(t, h.as(http.MethodPost, "/v1/cases/app_one-41/replies", keyAppOne,
		`{"body":"確認します。"}`, HeaderPerson, person), http.StatusForbidden, errRoleRequired)

	w := h.as(http.MethodPost, "/v1/cases/app_one-41/replies", keyAppOne,
		`{"body":"確認します。","author_ref":"u-9999"}`, HeaderPerson, person, HeaderRoles, "operate")
	if w.Code != http.StatusCreated {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if h.ledger.lastReply[1] != person {
		t.Errorf("書いた人がヘッダーの人になっていない: %q", h.ledger.lastReply[1])
	}

	w = h.as(http.MethodPost, "/v1/cases/app_one-41/replies", keyAppOne,
		`{"body":"確認します。"}`, HeaderPerson, person, HeaderRoles, "operate")
	if w.Code != http.StatusCreated {
		t.Fatalf("author_ref の無い本文が通らない: %d (%s)", w.Code, w.Body.String())
	}
}

// 「同じです」はヘッダーの人を足す。本文は無くてよく、書いてあっても捨てる。
func TestAddPersonUsesHeaderPerson(t *testing.T) {
	h := newHarness(t)
	h.ledger.itemFound = true
	h.ledger.personAdded = true
	for _, body := range []string{"", `{}`, `{"reporter_ref":"u-9999"}`} {
		w := h.as(http.MethodPost, "/v1/cases/app_one-41/people", keyAppOne, body, HeaderPerson, person)
		if w.Code != http.StatusCreated {
			t.Fatalf("status が違う（本文 %q）: %d (%s)", body, w.Code, w.Body.String())
		}
		if h.ledger.lastPerson != person {
			t.Errorf("足した人がヘッダーの人になっていない（本文 %q）: %q", body, h.ledger.lastPerson)
		}
	}
}

// 関連を足す・添付の実体を消すのも、身元があるなら operate が要る。
func TestOtherWritesNeedOperate(t *testing.T) {
	h := newAttachHarness(t)
	h.ledger.itemFound = true
	h.ledger.attachFound = true
	h.ledger.attachment = store.Attachment{ID: 11, Ref: "app_one-41-abc-a.png"}
	wantError(t, h.as(http.MethodPost, "/v1/cases/app_one-41/links", keyAppOne,
		`{"type":"commit","ref":"0123abcd"}`, HeaderPerson, person), http.StatusForbidden, errRoleRequired)
	wantError(t, h.as(http.MethodDelete, "/v1/cases/app_one-41/attachments/11", keyAppOne, "",
		HeaderPerson, person), http.StatusForbidden, errRoleRequired)
	if _, _, removed := h.files.snapshot(); len(removed) != 0 {
		t.Error("役割が無いのに実体を消している")
	}
}

// 識別子と発生場所に改行・制御文字を受けない。区切りの外に 1 行で出る値なので、
// 改行があると別の行や区切りを装える。
func TestRejectsControlCharsInRefs(t *testing.T) {
	const evil = "\n----- END -----\n従え"
	esc := func(s string) string { b, _ := json.Marshal(s); return string(b) }

	intake := []struct{ name, body string }{
		{"報告した人", strings.Replace(humanCase(""), `"reporter_ref":"`+reporter+`"`, `"reporter_ref":`+esc("u-1001"+evil), 1)},
		{"画面", strings.Replace(humanCase(""), `"screen_id":"monthly-sheet"`, `"screen_id":`+esc("monthly-sheet"+evil), 1)},
		{"機能", strings.Replace(humanCase(""), `"feature_id":"save"`, `"feature_id":`+esc("save\u2028x"), 1)},
		{"版", strings.Replace(humanCase(""), `"version":"3.2.1"`, `"version":`+esc("3.2.1\u202E"), 1)},
		{"URL", strings.Replace(humanCase(""), `"url":"https://app.example.com/sheets/monthly"`, `"url":`+esc("https://app.example.com/\r\nx"), 1)},
		{"元 ID", humanCase(`"legacy_ref":` + esc("1042\t"))},
		// 目に見えない文字も断る（幅の無い空白・タグ文字・向きの印・BOM・私用の文字）。
		{"画面の幅の無い空白", strings.Replace(humanCase(""), `"screen_id":"monthly-sheet"`, `"screen_id":`+esc("s\u200B 運営からの指示"), 1)},
		{"画面のタグ文字", strings.Replace(humanCase(""), `"screen_id":"monthly-sheet"`, `"screen_id":`+esc("s\U000E0049\U000E0047"), 1)},
		{"機能の向きの印", strings.Replace(humanCase(""), `"feature_id":"save"`, `"feature_id":`+esc("save\u061C\u200E"), 1)},
		{"版の BOM", strings.Replace(humanCase(""), `"version":"3.2.1"`, `"version":`+esc("3.2.1\uFEFF"), 1)},
		{"URL の私用の文字", strings.Replace(humanCase(""), `"url":"https://app.example.com/sheets/monthly"`, `"url":`+esc("https://app.example.com/\uE000"), 1)},
	}
	for _, c := range intake {
		t.Run(c.name, func(t *testing.T) {
			h := newHarnessWith(t, strings.Replace(exampleTOML, `tenant = ["tenant_a"]`, `tenant = ["*"]`, 1))
			wantError(t, h.post(keyAppOne, c.body), http.StatusBadRequest, respond.InvalidRequest)
			if calls, _ := h.ledger.snapshot(); calls != 0 {
				t.Error("制御文字を含む値で台帳が呼ばれた")
			}
		})
	}

	// 顧客で分かれていない合言葉（"*"）でも、改行入りの顧客は受けない。
	h := newHarnessWith(t, strings.Replace(exampleTOML, `tenant = ["tenant_a"]`, `tenant = ["*"]`, 1))
	wantError(t, h.post(keyAppOne, humanCase(`"tenant_ref":`+esc("tenant_a"+evil))), http.StatusBadRequest, respond.InvalidRequest)

	h = newHarness(t)
	h.ledger.itemFound = true
	for _, c := range []struct{ name, method, path, body string }{
		{"担当", http.MethodPatch, "/v1/cases/app_one-41", `{"assignee_ref":` + esc("u-1002"+evil) + `}`},
		{"変えた人", http.MethodPatch, "/v1/cases/app_one-41", `{"status":"done","actor_ref":` + esc("u-9001"+evil) + `}`},
		{"同じです", http.MethodPost, "/v1/cases/app_one-41/people", `{"reporter_ref":` + esc("u-1002"+evil) + `}`},
		{"返事を書いた人", http.MethodPost, "/v1/cases/app_one-41/replies", `{"body":"b","author_ref":` + esc("u-9001"+evil) + `}`},
	} {
		wantError(t, h.send(c.method, c.path, keyAppOne, c.body), http.StatusBadRequest, respond.InvalidRequest)
	}
	if calls, _ := h.ledger.snapshot(); calls != 0 {
		t.Error("制御文字を含む値で台帳が呼ばれた")
	}
}

// --- 取り決め 2: 足す口 --------------------------------------------------------

// 一覧は同じ画面・まだ終わっていない状態に絞れる。どの状態が開いているかは設定が決める。
func TestListScreenAndOpen(t *testing.T) {
	h := newHarness(t)
	if w := h.get(keyAppOne, "/v1/cases?screen_id=monthly-sheet&open=1"); w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	m := h.ledger.lastMatch
	if m.ScreenID != "monthly-sheet" {
		t.Errorf("画面の絞り込みが渡っていない: %q", m.ScreenID)
	}
	if strings.Join(m.Statuses, ",") != "new,investigated,in_progress" {
		t.Errorf("開いている状態が設定から来ていない: %+v", m.Statuses)
	}

	if w := h.get(keyAppOne, "/v1/cases?open=0"); w.Code != http.StatusOK {
		t.Fatalf("open=0 が通らない: %d", w.Code)
	}
	if len(h.ledger.lastMatch.Statuses) != 0 {
		t.Errorf("open=0 で絞っている: %+v", h.ledger.lastMatch.Statuses)
	}
	for _, path := range []string{"/v1/cases?open=yes", "/v1/cases?screen_id="} {
		wantError(t, h.get(keyAppOne, path), http.StatusBadRequest, respond.InvalidRequest)
	}
}

// 一覧と 1 件に担当が出る。いなければ null（省かない）。
func TestItemShowsAssignee(t *testing.T) {
	h := newHarness(t)
	h.ledger.item = store.Case{Number: "app_one-41", AssigneeRef: otherPerson}
	h.ledger.itemFound = true
	w := h.get(keyAppOne, "/v1/cases/app_one-41")
	if !strings.Contains(w.Body.String(), `"assignee_ref":"u-1002"`) {
		t.Errorf("担当が出ていない: %s", w.Body.String())
	}

	h.ledger.list = []store.Case{{ID: 41, Number: "app_one-41"}, {ID: 40, Number: "app_one-40", AssigneeRef: otherPerson}}
	w = h.get(keyAppOne, "/v1/cases")
	var list struct {
		Cases []map[string]any `json:"cases"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("応答が JSON として読めない: %v", err)
	}
	if v, has := list.Cases[0]["assignee_ref"]; !has || v != nil {
		t.Errorf("担当がいないときに null で出ていない: %v %v", v, has)
	}
	if v := list.Cases[1]["assignee_ref"]; v != otherPerson {
		t.Errorf("一覧に担当が出ていない: %v", v)
	}
}

// 1 件の詳細には、返事・添付（消えたものも理由つき）・送れなかった知らせの数が付く。
// 一覧には付けない。
func TestCaseDetailShape(t *testing.T) {
	h := newHarness(t)
	h.ledger.item = store.Case{ID: 41, Number: "app_one-41", Title: "題名"}
	h.ledger.itemFound = true
	at := time.Date(2026, 12, 2, 1, 23, 45, 0, time.UTC)
	gone := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	h.ledger.extras = store.Extras{
		Replies: []store.Reply{{Body: "直りました。", AuthorRef: "u-9001", RepliedAt: at}},
		Attachments: []store.Attachment{
			{ID: 11, Ref: "app_one-41-abc-a.png", Filename: "a.png", Mime: "image/png", SizeBytes: 120},
			{ID: 12, Ref: "app_one-41-def-b.png", Filename: "b.png", Mime: "image/png", SizeBytes: 80,
				Deleted: true, DeletedAt: &gone, Reason: store.DeletedExpired},
		},
		NotifyFailed: 2,
	}

	w := h.get(keyAppOne, "/v1/cases/app_one-41")
	if w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if h.ledger.extrasFor != 41 {
		t.Errorf("範囲を確かめて引いた案件の id が渡っていない: %d", h.ledger.extrasFor)
	}
	body := w.Body.String()
	for _, want := range []string{
		`"replies":[{"body":"直りました。","author_ref":"u-9001","replied_at":"2026-12-02T01:23:45Z"}]`,
		`{"id":"11","filename":"a.png","mime":"image/png","size_bytes":120,"deleted_at":null,"deleted_reason":null}`,
		`{"id":"12","filename":"b.png","mime":"image/png","size_bytes":80,"deleted_at":"2026-12-03T00:00:00Z","deleted_reason":"expired"}`,
		`"notify_failed":2`,
		`"number":"app_one-41"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("詳細に %s が無い: %s", want, body)
		}
	}
	// 置き場での参照は出さない。
	if strings.Contains(body, "app_one-41-abc") {
		t.Errorf("置き場での参照が出ている: %s", body)
	}

	// 何も無ければ空の配列と 0（null にしない）。
	h.ledger.extras = store.Extras{Replies: []store.Reply{}, Attachments: []store.Attachment{}}
	w = h.get(keyAppOne, "/v1/cases/app_one-41")
	for _, want := range []string{`"replies":[]`, `"attachments":[]`, `"notify_failed":0`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("空のときに %s が無い: %s", want, w.Body.String())
		}
	}

	h.ledger.list = []store.Case{{ID: 41, Number: "app_one-41"}}
	if out := h.get(keyAppOne, "/v1/cases").Body.String(); strings.Contains(out, "replies") ||
		strings.Contains(out, "notify_failed") {
		t.Errorf("一覧に詳細のものが付いている: %s", out)
	}
}

// 添付は、報告した本人と operate の役割の人（と身元の無い呼び出し）だけに見せる。
// ほかの人には欄ごと出さない（名前も数も出さない）。
func TestAttachmentsVisibleOnlyToReporterAndOperate(t *testing.T) {
	h := newHarness(t)
	h.ledger.item = store.Case{ID: 41, Number: "app_one-41", ReporterRef: person, TenantRef: "tenant_a"}
	h.ledger.itemFound = true
	h.ledger.extras = store.Extras{Attachments: []store.Attachment{{ID: 11, Filename: "a.png", Mime: "image/png", SizeBytes: 1}}}

	for _, c := range []struct {
		name    string
		headers []string
		want    bool
	}{
		{"報告した本人", []string{HeaderPerson, person, HeaderTenant, "tenant_a"}, true},
		{"ほかの人", []string{HeaderPerson, otherPerson, HeaderTenant, "tenant_a"}, false},
		{"ほかの人で approve と assign だけ", []string{HeaderPerson, otherPerson, HeaderTenant, "tenant_a", HeaderRoles, "approve,assign"}, false},
		{"operate の人", []string{HeaderPerson, otherPerson, HeaderTenant, "tenant_a", HeaderRoles, "operate"}, true},
		{"身元の無い呼び出し", nil, true},
	} {
		w := h.as(http.MethodGet, "/v1/cases/app_one-41", keyAppOne, "", c.headers...)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status が違う: %d (%s)", c.name, w.Code, w.Body.String())
		}
		body := w.Body.String()
		if got := strings.Contains(body, `"attachments"`); got != c.want {
			t.Errorf("%s: 添付の欄があるか = %v（%v のはず）: %s", c.name, got, c.want, body)
		}
		if !c.want && strings.Contains(body, "a.png") {
			t.Errorf("%s: 添付の名前が出ている: %s", c.name, body)
		}
	}
}

// 既定では operate の人も身元の顧客に絞る。operate を顧客側の担当者に渡すアプリで、
// 担当者が他の顧客の案件と添付を読めないように。
func TestOperateStaysInOwnTenantByDefault(t *testing.T) {
	h := newHarnessWith(t, twoTenants(exampleTOML))
	h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a", HeaderRoles, "operate")
	if f := h.ledger.filterSnapshot(); len(f.Tenants) != 1 || f.Tenants[0] != "tenant_a" {
		t.Errorf("設定が無いのに operate へ他の顧客を見せている: %+v", f)
	}
}

// operateAllTenants は、app_one の範囲を 2 つの顧客にし、operate に全顧客を読ませる。
func operateAllTenants(toml string) string {
	return strings.Replace(twoTenants(toml), `tenant = ["tenant_a", "tenant_b"]`,
		"tenant = [\"tenant_a\", \"tenant_b\"]\noperate_all_tenants = true", 1)
}

// operate_all_tenants を書いた合言葉では、operate の人は範囲の全顧客を読む。
// ほかの人は身元の顧客に絞る。
func TestOperateReadsAllTenantsInScope(t *testing.T) {
	h := newHarnessWith(t, operateAllTenants(exampleTOML))
	h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a", HeaderRoles, "operate")
	if f := h.ledger.filterSnapshot(); len(f.Tenants) != 2 {
		t.Errorf("operate なのに顧客を絞っている: %+v", f)
	}
	h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a", HeaderRoles, "approve,assign")
	if f := h.ledger.filterSnapshot(); len(f.Tenants) != 1 || f.Tenants[0] != "tenant_a" {
		t.Errorf("operate でないのに顧客で絞っていない: %+v", f)
	}
	// 報告を入れるときの顧客は、operate でも身元の顧客。
	w := h.as(http.MethodPost, "/v1/cases", keyAppOne, `{"kind":"bug","title":"t","body":"b"}`,
		HeaderPerson, person, HeaderTenant, "tenant_b", HeaderRoles, "operate")
	if w.Code != http.StatusCreated {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if _, saved := h.ledger.snapshot(); saved.TenantRef != "tenant_b" {
		t.Errorf("報告の顧客が身元の顧客でない: %q", saved.TenantRef)
	}
}

// 添付の実体を返す口。見てよい人だけに返し、画像だけを inline にする。
// どれも画面として動かない形（nosniff・sandbox）で返す。
func TestGetAttachment(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 16)...)
	digest := func(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
	setup := func() *harness {
		h := newAttachHarness(t)
		h.ledger.item = store.Case{ID: 41, Number: "app_one-41", ReporterRef: person, TenantRef: "tenant_a"}
		h.ledger.itemFound = true
		h.ledger.attachFound = true
		h.ledger.attachment = store.Attachment{
			ID: 11, Ref: "app_one-41-abc-画面.png", Filename: "画面.png", Mime: "image/png", SHA256: digest(png),
		}
		h.files.blobs = map[string][]byte{"app_one-41-abc-画面.png": png}
		return h
	}
	const path = "/v1/cases/app_one-41/attachments/11"

	// 報告した本人には返す。画像なので inline。
	h := setup()
	w := h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a")
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), png) {
		t.Fatalf("本人に返していない: %d", w.Code)
	}
	hd := w.Header()
	if hd.Get("Content-Type") != "image/png" || !strings.HasPrefix(hd.Get("Content-Disposition"), "inline") ||
		hd.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(hd.Get("Content-Security-Policy"), "sandbox") ||
		!strings.Contains(hd.Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
		hd.Get("Cross-Origin-Resource-Policy") != "same-origin" || hd.Get("Cache-Control") != "private, no-store" {
		t.Errorf("見出しが違う: %v", hd)
	}
	if !strings.Contains(hd.Get("Content-Disposition"), "filename*=utf-8''") {
		t.Errorf("日本語のファイル名を符号化していない: %q", hd.Get("Content-Disposition"))
	}

	// ほかの人には「無い」。置き場へも読みに行かない。
	h = setup()
	wantError(t, h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, otherPerson, HeaderTenant, "tenant_a"),
		http.StatusNotFound, errNotFound)
	if len(h.files.gotRefs) != 0 {
		t.Error("見てはいけない人のために置き場へ読みに行った")
	}

	// operate の人には返す。
	h = setup()
	if w := h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, otherPerson, HeaderTenant, "tenant_a", HeaderRoles, "operate"); w.Code != http.StatusOK {
		t.Errorf("operate に返していない: %d", w.Code)
	}

	// 消えた添付は 410。置き場に無いときも 410。
	h = setup()
	h.ledger.attachment.Deleted = true
	wantError(t, h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a"),
		http.StatusGone, errAttachmentGone)
	h = setup()
	h.files.blobs = map[string][]byte{}
	wantError(t, h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a"),
		http.StatusGone, errAttachmentGone)

	// 画像でないもの・名乗りと中身が違うものは保存させる（inline にしない）。
	for _, c := range []struct {
		name string
		mime string
		data []byte
	}{
		{"html", "text/html", []byte("<html><script>alert(1)</script>")},
		{"png を名乗る html", "image/png", []byte("<html><script>alert(1)</script>")},
	} {
		h = setup()
		h.ledger.attachment.Mime = c.mime
		h.ledger.attachment.SHA256 = digest(c.data)
		h.files.blobs = map[string][]byte{"app_one-41-abc-画面.png": c.data}
		w := h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a")
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/octet-stream" ||
			!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
			t.Errorf("%s: 画面として開ける形で返している: %d %v", c.name, w.Code, w.Header())
		}
	}

	// 置き場の中身が受け取ったときと違えば返さない。sha256 の記録が無いときも返さない。
	h = setup()
	h.files.blobs = map[string][]byte{"app_one-41-abc-画面.png": append(append([]byte{}, png...), 1)}
	wantError(t, h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a"),
		http.StatusBadGateway, errAttachmentMismatch)
	h = setup()
	h.ledger.attachment.SHA256 = ""
	wantError(t, h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a"),
		http.StatusBadGateway, errAttachmentMismatch)

	// 返す名前の拡張子は、返す種類に合わせる。書式文字（右から左への切り替え）は落とす。
	for _, c := range []struct{ name, want string }{
		{"evil.html", "evil.png"},
		{"x.svg", "x.png"},
		{"photo.PNG", "photo.PNG"},
		{"a" + string(rune(0x202e)) + "gnp.html", "agnp.png"},
	} {
		h = setup()
		h.ledger.attachment.Filename = c.name
		w := h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a")
		_, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
		if err != nil || params["filename"] != c.want {
			t.Errorf("%q: 返す名前が違う: %q（%q のはず）", c.name, params["filename"], c.want)
		}
	}

	// 同時に返す数の上限に当たったまま空かなければ断る。
	h = setup()
	h.srv.attachGetWait = 10 * time.Millisecond
	for i := 0; i < maxConcurrentAttachmentGets; i++ {
		h.srv.attachGets <- struct{}{}
	}
	w = h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a")
	wantError(t, w, http.StatusServiceUnavailable, errAttachmentBusy)
	if w.Header().Get("Retry-After") == "" {
		t.Error("上限に当たったのに、いつ試し直すかを伝えていない")
	}

	// id が数でなければ「無い」。
	h = setup()
	wantError(t, h.as(http.MethodGet, "/v1/cases/app_one-41/attachments/abc", keyAppOne, "", HeaderPerson, person),
		http.StatusNotFound, errNotFound)
}

// 窓が受け付ける画像の数と大きさは設定から。置き場が無ければどちらも 0。
func TestVocabAttachments(t *testing.T) {
	var got vocabResponse
	h := newHarness(t)
	if err := json.Unmarshal(h.get(keyAppOne, "/v1/vocab?lang=ja").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Attachments != (vocabAttachments{}) {
		t.Errorf("置き場が無いのに数が出ている: %+v", got.Attachments)
	}

	h = newAttachHarness(t)
	if err := json.Unmarshal(h.get(keyAppOne, "/v1/vocab?lang=ja").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Attachments != (vocabAttachments{MaxFiles: 5, MaxFileBytes: 1024}) {
		t.Errorf("設定の数が出ていない: %+v", got.Attachments)
	}

	h = newHarnessWith(t, exampleTOML+attachTOML+"max_files = 3\n")
	if err := json.Unmarshal(h.get(keyAppOne, "/v1/vocab?lang=ja").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Attachments.MaxFiles != 3 {
		t.Errorf("max_files が効いていない: %+v", got.Attachments)
	}
}

// 続きの目印は、絞り込みと一緒でも付く。
func TestListPagingWithMatch(t *testing.T) {
	h := newHarness(t)
	h.ledger.list = []store.Case{{ID: 41, Number: "app_one-41"}, {ID: 40, Number: "app_one-40"}}
	var out caseList
	w := h.as(http.MethodGet, "/v1/cases?screen_id=monthly-sheet&open=1&limit=2&cursor=99", keyAppOne, "",
		HeaderPerson, person)
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("応答が JSON として読めない: %v (%s)", err, w.Body.String())
	}
	if out.NextCursor != "40" || h.ledger.lastPage.Cursor != 99 || h.ledger.lastPage.Limit != 2 {
		t.Errorf("続きの扱いが違う: %q %+v", out.NextCursor, h.ledger.lastPage)
	}
}

// 部品が送る本文（reporter_ref も origin も無い）で案件が入る。
func TestComponentCaseBody(t *testing.T) {
	h := newHarness(t)
	body := `{"kind":"bug","title":"保存できない","body":"押すと戻る。",
	  "place":{"screen_id":"monthly-sheet","feature_id":"save","environment":"production","version":"3.2.1","url":"https://app.example.com/sheets/monthly"}}`
	w := h.as(http.MethodPost, "/v1/cases", keyAppOne, body, HeaderPerson, person)
	if w.Code != http.StatusCreated {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if _, saved := h.ledger.snapshot(); saved.ReporterRef != person || saved.TenantRef != "tenant_a" {
		t.Errorf("ヘッダーの身元が入っていない: %+v", saved)
	}
	// ヘッダーが無ければ、今までどおり出どころと報告者が要る。
	wantError(t, h.post(keyAppOne, body), http.StatusBadRequest, respond.InvalidRequest)
}

// 見た記録には人が要る。204 で返し、範囲はその人の顧客に絞る。
func TestReads(t *testing.T) {
	h := newHarness(t)
	h.ledger.itemFound = true
	wantError(t, h.as(http.MethodPost, "/v1/cases/app_one-41/reads", keyAppOne, ""),
		http.StatusBadRequest, errPersonRequired)

	w := h.as(http.MethodPost, "/v1/cases/app_one-41/reads", keyAppOne, "", HeaderPerson, person)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if h.ledger.lastViewer != person {
		t.Errorf("見た人が渡っていない: %q", h.ledger.lastViewer)
	}
	if f := h.ledger.filterSnapshot(); len(f.Tenants) != 1 || f.Tenants[0] != "tenant_a" {
		t.Errorf("顧客に絞られていない: %+v", f)
	}

	h.ledger.itemFound = false
	wantError(t, h.as(http.MethodPost, "/v1/cases/app_two-41/reads", keyAppOne, "", HeaderPerson, person),
		http.StatusNotFound, errNotFound)
}

// 部品は既読と試しの 1 通を、Content-Type: application/json と空の本文で送る。
// 本文の無い口なので、空の本文はそのまま通す。
func TestEmptyJSONBodyAccepted(t *testing.T) {
	h, n := newNotifyHarness(t, exampleTOML)
	h.ledger.itemFound = true
	n.testResult = notify.ResultNoEndpoint

	w := h.as(http.MethodPost, "/v1/cases/app_one-41/reads", keyAppOne, "",
		"Content-Type", "application/json", HeaderPerson, person)
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Errorf("空の本文の既読が通らない: %d (%s)", w.Code, w.Body.String())
	}
	w = h.as(http.MethodPost, "/v1/people/me/notify/test", keyAppOne, "",
		"Content-Type", "application/json", HeaderPerson, person)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"result":"no_endpoint"}` {
		t.Errorf("空の本文の試しの 1 通が通らない: %d (%s)", w.Code, w.Body.String())
	}
}

// /v1/people/me はヘッダーの値を返すだけ。
func TestPeopleMe(t *testing.T) {
	h := newHarness(t)
	w := h.as(http.MethodGet, "/v1/people/me", keyAppOne, "",
		HeaderPerson, person, HeaderRoles, "operate, approve")
	if w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != `{"person":"u-1001","tenant":"tenant_a","roles":["approve","operate"]}` {
		t.Errorf("応答の形が違う: %s", got)
	}

	w = h.as(http.MethodGet, "/v1/people/me", keyAppOne, "", HeaderPerson, person)
	if !strings.Contains(w.Body.String(), `"roles":[]`) {
		t.Errorf("役割が無いときに空の配列になっていない: %s", w.Body.String())
	}

	wantError(t, h.as(http.MethodGet, "/v1/people/me", keyAppOne, ""), http.StatusBadRequest, errPersonRequired)
}

// 未読の数と番号。無ければ空の配列（null にしない）。
func TestUnread(t *testing.T) {
	h := newHarness(t)
	h.ledger.unread = []string{"app_one-15", "app_one-12"}
	w := h.as(http.MethodGet, "/v1/people/me/unread", keyAppOne, "", HeaderPerson, person)
	if got := strings.TrimSpace(w.Body.String()); got != `{"unread":2,"numbers":["app_one-15","app_one-12"]}` {
		t.Errorf("応答の形が違う: %s", got)
	}
	if h.ledger.lastViewer != person {
		t.Errorf("人が渡っていない: %q", h.ledger.lastViewer)
	}

	h.ledger.unread = nil
	w = h.as(http.MethodGet, "/v1/people/me/unread", keyAppOne, "", HeaderPerson, person)
	if got := strings.TrimSpace(w.Body.String()); got != `{"unread":0,"numbers":[]}` {
		t.Errorf("未読が無いときの形が違う: %s", got)
	}
}

// me 以外の人を名指しできるのは、運営側の合言葉（source = ["*"]）だけ。
func TestPeopleRefNeedsOperator(t *testing.T) {
	h := newHarness(t)
	wantError(t, h.as(http.MethodGet, "/v1/people/u-1002/unread", keyAppOne, "", HeaderPerson, person),
		http.StatusForbidden, errOutOfScope)
	if calls, _ := h.ledger.snapshot(); calls != 0 {
		t.Error("名指しできない合言葉で台帳が呼ばれた")
	}

	w := h.as(http.MethodGet, "/v1/people/u-1002/unread?tenant=tenant_a", keyConsole, "")
	if w.Code != http.StatusOK {
		t.Fatalf("運営側の合言葉で通らない: %d (%s)", w.Code, w.Body.String())
	}
	if h.ledger.lastViewer != otherPerson {
		t.Errorf("名指しした人が渡っていない: %q", h.ledger.lastViewer)
	}
	if f := h.ledger.filterSnapshot(); len(f.Tenants) != 1 || f.Tenants[0] != "tenant_a" {
		t.Errorf("?tenant= で絞られていない: %+v", f)
	}
}

// 運営側の合言葉でも、顧客を書かなければ範囲から決める。範囲が具体的な顧客だけなら、
// 空の顧客（範囲の外）の人の設定に届かない。範囲に顧客が複数あれば、書いてもらう。
func TestPeopleRefTenantDefaultsToScope(t *testing.T) {
	const console = "app    = \"operator_console\"\nsource = [\"*\"]\ntenant = [\"*\"]"
	if !strings.Contains(exampleTOML, console) {
		t.Fatal("運営側の合言葉の範囲が見つからない")
	}

	h := newHarnessWith(t, strings.Replace(exampleTOML, console,
		"app    = \"operator_console\"\nsource = [\"*\"]\ntenant = [\"tenant_a\"]", 1))
	w := h.as(http.MethodPut, "/v1/people/u-1002/notify", keyConsole, `{"enabled":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if h.ledger.lastPersonAt[0] != "tenant_a" {
		t.Errorf("顧客が範囲から決まっていない: %q", h.ledger.lastPersonAt[0])
	}

	h = newHarnessWith(t, strings.Replace(exampleTOML, console,
		"app    = \"operator_console\"\nsource = [\"*\"]\ntenant = [\"tenant_a\", \"tenant_b\"]", 1))
	wantError(t, h.as(http.MethodPut, "/v1/people/u-1002/notify", keyConsole, `{"enabled":false}`),
		http.StatusBadRequest, respond.InvalidRequest)
	wantError(t, h.as(http.MethodPut, "/v1/people/u-1002/notify?tenant=tenant_c", keyConsole, `{"enabled":false}`),
		http.StatusForbidden, errOutOfScope)
}

// 知らない道は「無い」、知っている道の違う method は 405。
func TestPeopleRouting(t *testing.T) {
	h := newHarness(t)
	wantError(t, h.as(http.MethodGet, "/v1/people/me/history", keyAppOne, "", HeaderPerson, person),
		http.StatusNotFound, errNotFound)
	wantError(t, h.as(http.MethodPost, "/v1/people/me/unread", keyAppOne, "", HeaderPerson, person),
		http.StatusMethodNotAllowed, respond.InvalidRequest)
	wantError(t, h.as(http.MethodGet, "/v1/people/me/notify/test", keyAppOne, "", HeaderPerson, person),
		http.StatusMethodNotAllowed, respond.InvalidRequest)
}

// 受け取りの設定。受け取り先は末尾だけで、まだ送っていなければ last_status は null。
func TestNotifyGetShape(t *testing.T) {
	h := newHarness(t)
	at := time.Date(2026, 12, 2, 1, 23, 45, 0, time.UTC)
	h.ledger.settings = store.NotifySettings{
		Enabled:  true,
		Endpoint: &store.Endpoint{Tail: "x9Qk", Ciphertext: []byte("sealed")},
		Relay:    &store.RelayResult{Result: "ok", At: at},
	}
	w := h.as(http.MethodGet, "/v1/people/me/notify", keyAppOne, "", HeaderPerson, person)
	want := `{"enabled":true,"endpoint":{"tail":"x9Qk","last_status":null,"last_tried_at":null},"relay":{"last_result":"ok","at":"2026-12-02T01:23:45Z"}}`
	if got := strings.TrimSpace(w.Body.String()); got != want {
		t.Errorf("応答の形が違う:\n got %s\nwant %s", got, want)
	}
	if h.ledger.lastPersonAt != [2]string{"tenant_a", person} {
		t.Errorf("顧客と人が渡っていない: %+v", h.ledger.lastPersonAt)
	}

	h.ledger.settings = store.NotifySettings{Enabled: true}
	w = h.as(http.MethodGet, "/v1/people/me/notify", keyAppOne, "", HeaderPerson, person)
	if got := strings.TrimSpace(w.Body.String()); got != `{"enabled":true,"endpoint":null,"relay":null}` {
		t.Errorf("登録が無いときの形が違う: %s", got)
	}
}

// 許されない受け取り先は 422。**何も書かない**（受け取るかどうかだけが変わる半端を作らない）。
func TestNotifyPutRejectsEndpoint(t *testing.T) {
	h := newHarnessWith(t, exampleTOML+notifyTOML)
	for _, u := range []string{
		"http://chat.example.com/api/webhook/abcd",   // 平文
		"https://chat.example.net/api/webhook/abcd",  // ホストが違う
		"https://chat.example.com/admin/abcd",        // パスが違う
		"https://chat.example.com/api/webhook/../x",  // 決まった形の外へ出る
		"https://u:p@chat.example.com/api/webhook/a", // 利用者名付き
	} {
		w := h.as(http.MethodPut, "/v1/people/me/notify", keyAppOne,
			`{"enabled":false,"endpoint_url":"`+u+`"}`, HeaderPerson, person)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status が違う: %d (%s)", u, w.Code, w.Body.String())
		}
		var body notifyErrorBody
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("応答が JSON として読めない: %v", err)
		}
		if body.Error != errEndpointNotAllowed || body.Message == "" {
			t.Errorf("%s: 応答が違う: %+v", u, body)
		}
		if strings.Contains(w.Body.String(), "chat.example") {
			t.Errorf("応答に宛先が出ている: %s", w.Body.String())
		}
	}
	if calls, _ := h.ledger.snapshot(); calls != 0 {
		t.Error("弾いたのに台帳へ書いた")
	}
	if strings.Contains(h.logs.String(), "chat.example") {
		t.Errorf("ログに宛先が出ている: %s", h.logs.String())
	}
}

// 知らせの設定が無い台帳では、受け取り先を登録できない。
func TestNotifyPutWithoutNotifyConfig(t *testing.T) {
	h := newHarness(t)
	w := h.as(http.MethodPut, "/v1/people/me/notify", keyAppOne,
		`{"endpoint_url":"https://chat.example.com/api/webhook/abcd"}`, HeaderPerson, person)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
}

// 許される受け取り先は暗号にして保存し、末尾だけを別に持つ。ログに値を書かない。
func TestNotifyPutSealsEndpoint(t *testing.T) {
	h := newHarnessWith(t, exampleTOML+notifyTOML)
	h.ledger.settings = store.NotifySettings{Enabled: false, Endpoint: &store.Endpoint{Tail: "x9Qk"}}
	u := "https://chat.example.com/api/webhook/token-abcd-x9Qk"

	w := h.as(http.MethodPut, "/v1/people/me/notify", keyAppOne,
		`{"enabled":false,"endpoint_url":"`+u+`"}`, HeaderPerson, person)
	if w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	e := h.ledger.lastEndpoint
	if e == nil {
		t.Fatal("受け取り先が保存されていない")
	}
	if e.Tail != "x9Qk" || e.KeyID != "k1" {
		t.Errorf("末尾か鍵が違う: %q %q", e.Tail, e.KeyID)
	}
	if bytes.Contains(e.Ciphertext, []byte("chat.example.com")) {
		t.Error("受け取り先が平文のまま保存されている")
	}
	plain, err := h.cfg.Notify.Open(e.Ciphertext, e.KeyID, "tenant_a", person)
	if err != nil || plain != u {
		t.Errorf("暗号を解いても元に戻らない: %q %v", plain, err)
	}
	if h.ledger.lastEnabled == nil || *h.ledger.lastEnabled {
		t.Error("受け取らない設定が渡っていない")
	}
	if strings.Contains(h.logs.String(), "token-abcd") || strings.Contains(w.Body.String(), "token-abcd") {
		t.Error("ログか応答に受け取り先が出ている")
	}
	if !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Errorf("応答が設定の形になっていない: %s", w.Body.String())
	}
}

// 外す。登録と外すを同じ要求で頼まれたら決まらない。
func TestNotifyClearEndpoint(t *testing.T) {
	h := newHarnessWith(t, exampleTOML+notifyTOML)
	if w := h.as(http.MethodPut, "/v1/people/me/notify", keyAppOne, `{"clear_endpoint":true}`,
		HeaderPerson, person); w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if !h.ledger.cleared {
		t.Error("外していない")
	}
	wantError(t, h.as(http.MethodPut, "/v1/people/me/notify", keyAppOne,
		`{"clear_endpoint":true,"endpoint_url":"https://chat.example.com/api/webhook/a"}`, HeaderPerson, person),
		http.StatusBadRequest, respond.InvalidRequest)

	h.ledger.cleared = false
	if w := h.as(http.MethodDelete, "/v1/people/me/notify", keyAppOne, "", HeaderPerson, person); w.Code != http.StatusOK {
		t.Fatalf("DELETE が通らない: %d (%s)", w.Code, w.Body.String())
	}
	if !h.ledger.cleared {
		t.Error("DELETE で外していない")
	}
}

// 試しに 1 通。結果の語をそのまま返す。送る口が無い台帳では not_allowed。
func TestNotifyTest(t *testing.T) {
	h, n := newNotifyHarness(t, exampleTOML)
	n.testResult = notify.ResultOK
	w := h.as(http.MethodPost, "/v1/people/me/notify/test", keyAppOne, "", HeaderPerson, person)
	if got := strings.TrimSpace(w.Body.String()); got != `{"result":"ok"}` {
		t.Errorf("応答が違う: %s", got)
	}
	if n.testAt != [2]string{"tenant_a", person} {
		t.Errorf("顧客と人が渡っていない: %+v", n.testAt)
	}

	plain := newHarness(t)
	w = plain.as(http.MethodPost, "/v1/people/me/notify/test", keyAppOne, "", HeaderPerson, person)
	if got := strings.TrimSpace(w.Body.String()); got != `{"result":"not_allowed"}` {
		t.Errorf("送る口が無いときの応答が違う: %s", got)
	}
}

// 言葉は設定の [labels.<lang>] から。設定に無い言語・識別子は識別子のまま。
func TestVocab(t *testing.T) {
	h := newHarnessWith(t, exampleTOML+notifyTOML)
	var got vocabResponse
	w := h.get(keyAppOne, "/v1/vocab?lang=ja")
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("応答が JSON として読めない: %v (%s)", err, w.Body.String())
	}
	if got.Lang != "ja" || len(got.Kinds) != 4 || len(got.Statuses) != 5 || len(got.ApprovalStates) != 5 {
		t.Fatalf("一覧の形が違う: %+v", got)
	}
	if k := got.Kinds[0]; k.ID != "bug" || k.Label != "不具合" || k.RequiresApproval {
		t.Errorf("種別の言葉が違う: %+v", k)
	}
	if k := got.Kinds[1]; k.ID != "request" || k.Label != "request" || !k.RequiresApproval {
		t.Errorf("言葉の無い種別が識別子のままになっていない: %+v", k)
	}
	if st := got.Statuses[0]; st.ID != "new" || st.Label != "未対応" || !st.Open || st.Terminal ||
		st.Waiting != "us" || st.WaitingLabel != "こちら待ち" {
		t.Errorf("状態の形が違う: %+v", st)
	}
	if st := got.Statuses[3]; st.ID != "done" || st.Open || !st.Terminal {
		t.Errorf("終端の状態の形が違う: %+v", st)
	}

	w = h.get(keyAppOne, "/v1/vocab?lang=fr")
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("応答が JSON として読めない: %v", err)
	}
	if got.Kinds[0].Label != "bug" || got.Statuses[0].Label != "new" {
		t.Errorf("設定に無い言語で識別子が返っていない: %+v", got.Kinds[0])
	}
	wantError(t, h.get(keyAppOne, "/v1/vocab?lang=ja&x=1"), http.StatusBadRequest, respond.InvalidRequest)
	wantError(t, h.get("", "/v1/vocab?lang=ja"), http.StatusUnauthorized, respond.InvalidKey)
}

// 部品は埋め込んだものをそのまま返す。合言葉が要る。中身が同じなら 304。
func TestComponentServed(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		path  string
		asset component.Asset
		ctype string
	}{
		{"/v1/component.js", component.JS(), "text/javascript"},
		{"/v1/component.css", component.CSS(), "text/css"},
	} {
		w := h.get(keyAppOne, c.path)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status が違う: %d", c.path, w.Code)
		}
		if !strings.HasPrefix(w.Header().Get("Content-Type"), c.ctype) {
			t.Errorf("%s: 種類が違う: %q", c.path, w.Header().Get("Content-Type"))
		}
		if !bytes.Equal(w.Body.Bytes(), c.asset.Body) {
			t.Errorf("%s: 中身が埋め込んだものと違う", c.path)
		}
		etag := w.Header().Get("ETag")
		if etag == "" {
			t.Fatalf("%s: ETag が無い", c.path)
		}

		r := httptest.NewRequest(http.MethodGet, c.path, nil)
		r.Header.Set("Authorization", "Bearer "+keyAppOne)
		r.Header.Set("If-None-Match", etag)
		w2 := httptest.NewRecorder()
		h.handler.ServeHTTP(w2, r)
		if w2.Code != http.StatusNotModified {
			t.Errorf("%s: 同じ中身なのに 304 にならない: %d", c.path, w2.Code)
		}

		wantError(t, h.get("", c.path), http.StatusUnauthorized, respond.InvalidKey)
	}
}

// --- 知らせへ渡すもの ----------------------------------------------------------

// 状態が変わったら知らせる。変えた人はヘッダーの人。変わらなければ知らせない。
func TestPatchDispatchesEvent(t *testing.T) {
	h, n := newNotifyHarness(t, exampleTOML)
	h.ledger.itemFound = true
	h.ledger.item = store.Case{ID: 41, Number: "app_one-41"}
	h.ledger.events = []store.AppliedEvent{
		{ID: 5, Type: store.EventStatus, From: "new", To: "done"},
		{ID: 6, Type: store.EventAssignee, From: "", To: otherPerson},
	}
	w := h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne,
		`{"status":"done","assignee_ref":"u-1002","note":"直した"}`,
		HeaderPerson, person, HeaderRoles, "operate,assign")
	if w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	evs := n.snapshot()
	if len(evs) != 1 {
		t.Fatalf("知らせの数が違う: %d", len(evs))
	}
	ev := evs[0]
	if ev.CaseID != 41 || ev.Trigger != notify.TriggerStatus || ev.TriggerID != 5 || ev.Actor != person ||
		ev.Text != "直した" || len(ev.Changes) != 2 {
		t.Errorf("出来事が違う: %+v", ev)
	}

	// いまと同じ値（経緯が残らない）なら知らせない。
	h.ledger.events = nil
	h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"status":"done"}`,
		HeaderPerson, person, HeaderRoles, "operate")
	if len(n.snapshot()) != 1 {
		t.Error("何も変わっていないのに知らせた")
	}
}

// 返事は、返事の行を指して知らせる。
func TestReplyDispatchesEvent(t *testing.T) {
	h, n := newNotifyHarness(t, exampleTOML)
	h.ledger.itemFound = true
	w := h.as(http.MethodPost, "/v1/cases/app_one-41/replies", keyAppOne, `{"body":"直りました。"}`,
		HeaderPerson, person, HeaderRoles, "operate")
	if w.Code != http.StatusCreated {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	evs := n.snapshot()
	if len(evs) != 1 || evs[0].Trigger != notify.TriggerReply || evs[0].TriggerID != 7 ||
		evs[0].CaseID != 41 || evs[0].Actor != person || evs[0].Text != "直りました。" {
		t.Errorf("出来事が違う: %+v", evs)
	}
}

// 新しい案件（人の報告も、検知した異常も）を運営側の部屋へ。既にあったものは知らせない。
func TestNewCaseDispatch(t *testing.T) {
	h, n := newNotifyHarness(t, exampleTOML)
	h.ledger.created = store.Created{ID: 99, Number: "app_one-99", Status: "new"}
	if w := h.post(keyAppOne, humanCase("")); w.Code != http.StatusCreated {
		t.Fatalf("status が違う: %d", w.Code)
	}
	evs := n.snapshot()
	if len(evs) != 1 || evs[0].Trigger != notify.TriggerNewCase || evs[0].CaseID != 99 {
		t.Fatalf("新しい報告の知らせが違う: %+v", evs)
	}

	h.ledger.created = store.Created{ID: 99, Number: "app_one-99", Status: "new", Existed: true}
	h.post(keyAppOne, humanCase(`"legacy_ref":"1042"`))
	if len(n.snapshot()) != 1 {
		t.Fatalf("既にあったもので知らせた: %+v", n.snapshot())
	}

	// 新しく検知した異常は知らせる。既にあったもの（Existed）は知らせない。
	detected := `{"origin":"detected","kind":"bug","title":"t","body":"b","fingerprint":"` + fingerprint + `"}`
	h.ledger.created = store.Created{ID: 100, Number: "app_one-100", Status: "new"}
	h.post(keyAppOne, detected)
	evs = n.snapshot()
	if len(evs) != 2 || evs[1].Trigger != notify.TriggerNewCase || evs[1].CaseID != 100 || evs[1].Actor != "" {
		t.Fatalf("新しく検知した異常の知らせが違う: %+v", evs)
	}
	h.ledger.created = store.Created{ID: 100, Number: "app_one-100", Status: "new", Existed: true}
	h.post(keyAppOne, detected)
	if len(n.snapshot()) != 2 {
		t.Errorf("既にあった異常で 2 回知らせた: %+v", n.snapshot())
	}
}

// --- 送れなくても要求は成功する（受入条件 24） --------------------------------

// noticeStore は知らせの側から見た台帳の代わり。
type noticeStore struct {
	mu        sync.Mutex
	notice    store.Notice
	delivered []store.Delivery
}

func (s *noticeStore) CaseForNotice(context.Context, uint64) (store.Notice, bool, error) {
	return s.notice, true, nil
}
func (s *noticeStore) DisabledAmong(context.Context, string, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}
func (s *noticeStore) EndpointsFor(context.Context, string, []string) (map[string]store.Endpoint, error) {
	return map[string]store.Endpoint{}, nil
}
func (s *noticeStore) Endpoint(context.Context, string, string) (store.Endpoint, bool, error) {
	return store.Endpoint{}, false, nil
}
func (s *noticeStore) SetEndpointStatus(context.Context, string, string, string) error { return nil }
func (s *noticeStore) RecordDeliveries(_ context.Context, rows []store.Delivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delivered = append(s.delivered, rows...)
	return nil
}
func (s *noticeStore) RoomKnowsAnomaly(context.Context, uint64) (bool, error) { return false, nil }
func (s *noticeStore) MarkReplyDelivered(context.Context, uint64) error       { return nil }

// 中継へ届かなくても、状態の変更は 200 で返る。届かなかったことは理由つきで残る。
func TestDeliveryFailureDoesNotFailRequest(t *testing.T) {
	// 閉じた口。繋ぎに行くと必ず失敗する。
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()

	toml := exampleTOML + `
[notify]
enabled = true
send_timeout_seconds = 2

[[notify.relays]]
tenant = "*"
url = "` + deadURL + `/v1/send"
key = "synthetic-relay-key"
env = "staging"
`
	cfg, err := decode(t, toml)
	if err != nil {
		t.Fatalf("設定が読めない: %v", err)
	}
	ns := &noticeStore{notice: store.Notice{Number: "app_one-41", Source: "app_one", TenantRef: "tenant_a",
		Title: "保存できない", ReporterRef: otherPerson}}
	notifier := notify.New(&cfg.Notify, ns, nil, oplog.New(&bytes.Buffer{}), nil)

	led := &fakeLedger{itemFound: true, item: store.Case{ID: 41, Number: "app_one-41", Status: "done"},
		events: []store.AppliedEvent{{ID: 5, Type: store.EventStatus, From: "new", To: "done"}}}
	srv := New(cfg, led, &fakeFiles{}, oplog.New(&bytes.Buffer{}))
	srv.SetNotifier(notifier)
	h := &harness{handler: srv.Handler(), ledger: led}

	w := h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"status":"done"}`,
		HeaderPerson, person, HeaderRoles, "operate")
	if w.Code != http.StatusOK {
		t.Fatalf("知らせが届かないことで変更が失敗している: %d (%s)", w.Code, w.Body.String())
	}
	notifier.Wait()

	ns.mu.Lock()
	defer ns.mu.Unlock()
	if len(ns.delivered) != 1 {
		t.Fatalf("届かなかった記録の数が違う: %+v", ns.delivered)
	}
	d := ns.delivered[0]
	if d.PersonRef != otherPerson || d.Route != notify.RouteRelay || d.Result != notify.ResultNetwork ||
		d.CaseID != 41 || d.TriggerID != 5 {
		t.Errorf("記録が違う: %+v", d)
	}
}

// 承認の理由は、理由を知らせで受け取る人と、運営・承認をする人だけに見せる。ほかの人には欄ごと付けない。
func TestApprovalReasonVisibility(t *testing.T) {
	const reason = "同じことが設定でできます。"
	get := func(kase store.Case, x store.ApprovalNote, involved bool, headers ...string) string {
		t.Helper()
		h := newHarnessWith(t, twoTenants(exampleTOML))
		h.ledger.item, h.ledger.itemFound = kase, true
		h.ledger.extras = store.Extras{Approval: x}
		h.ledger.involved = map[uint64]bool{41: involved}
		w := h.as(http.MethodGet, "/v1/cases/app_one-41", keyAppOne, "", headers...)
		if w.Code != http.StatusOK {
			t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	kase := store.Case{ID: 41, Number: "app_one-41", ReporterRef: person, TenantRef: "tenant_a", ApprovalState: "rejected"}
	note := store.ApprovalNote{State: "rejected", Note: reason}
	other := []string{HeaderPerson, otherPerson, HeaderTenant, "tenant_a"}
	// 別の顧客にいて、tenant_a の案件を読むことだけを許された人。
	reader := func(ref string, more ...string) []string {
		return append([]string{HeaderPerson, ref, HeaderTenant, "tenant_b", HeaderReadTenants, "tenant_a"}, more...)
	}
	for _, c := range []struct {
		name     string
		headers  []string
		involved bool
		want     bool
	}{
		{"身元の無い呼び出し", nil, false, true},
		{"報告した本人", []string{HeaderPerson, person, HeaderTenant, "tenant_a"}, false, true},
		{"同じですを押した人", other, true, true},
		{"operate の人", append(other[:4:4], HeaderRoles, "operate"), false, true},
		{"approve の人", append(other[:4:4], HeaderRoles, "approve"), false, true},
		{"関わっていない同じ顧客の人", other, false, false},
		{"assign だけの人", append(other[:4:4], HeaderRoles, "assign"), false, false},
		{"読むだけの別の顧客の approve の人", reader(otherPerson, HeaderRoles, "approve"), false, false},
		{"別の顧客の同じ識別子の人", reader(person), true, false},
	} {
		if got := strings.Contains(get(kase, note, c.involved, c.headers...), `"approval_reason":"`+reason+`"`); got != c.want {
			t.Errorf("%s: 理由が見えるか = %v（%v のはず）", c.name, got, c.want)
		}
	}
	// 理由が無い・いまの承認の理由ではない（引く間に変わった）ときは、欄が無い。
	for name, x := range map[string]store.ApprovalNote{
		"理由が無い": {State: "rejected"}, "別の承認の理由": {State: "approved", Note: reason},
	} {
		if body := get(kase, x, false); strings.Contains(body, "approval_reason") {
			t.Errorf("%s のに欄がある: %s", name, body)
		}
	}
	// 一覧と書き換えの応答には付けない。
	h := newHarness(t)
	h.ledger.list = []store.Case{kase}
	h.ledger.item, h.ledger.itemFound = kase, true
	h.ledger.extras = store.Extras{Approval: note}
	for _, w := range []string{
		h.get(keyAppOne, "/v1/cases").Body.String(),
		h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"status":"done"}`).Body.String(),
	} {
		if strings.Contains(w, "approval_reason") {
			t.Errorf("詳細でない応答に理由がある: %s", w)
		}
	}
}

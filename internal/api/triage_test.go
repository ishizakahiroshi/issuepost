package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ishizakahiroshi/doorpost/respond"

	"github.com/ishizakahiroshi/issuepost/internal/notify"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 種別を受け取った側が付ける設定。全体の一覧に 2 つ足し、範囲で使うものを絞る。
func triageTOML(lines string) string {
	return withOptions(strings.Replace(exampleTOML,
		`values = ["bug", "request", "question", "note"]`,
		`values = ["bug", "request", "question", "note", "unsorted", "spec"]`, 1), lines)
}

const triageLines = `kinds = ["unsorted", "bug", "request", "spec"]
intake_kind = "unsorted"
categories = ["sales", "stock"]`

const approvers = "u-2001, u-2002,u-2001"

func triageHarness(t *testing.T) (*harness, *fakeNotifier) {
	t.Helper()
	h, n := newNotifyHarness(t, triageTOML(triageLines))
	h.ledger.itemFound = true
	h.ledger.item = store.Case{ID: 41, Number: "app_one-41", Status: "new", ApprovalState: "pending"}
	return h, n
}

// 設定の間違いは起動で止める。
func TestScopeKindsValidation(t *testing.T) {
	for name, lines := range map[string]string{
		"全体に無い種別":     `kinds = ["bug", "zzz"]`,
		"同じ種別が 2 回":   `kinds = ["bug", "bug"]`,
		"受ける種別が範囲に無い": "kinds = [\"bug\"]\nintake_kind = \"unsorted\"",
		"受ける種別が全体に無い": `intake_kind = "zzz"`,
		"受ける種別に承認が要る": `intake_kind = "request"`,
	} {
		if _, err := decode(t, triageTOML(lines)); err == nil {
			t.Errorf("%s: 起動してしまう", name)
		}
	}
	if _, err := decode(t, triageTOML(triageLines)); err != nil {
		t.Errorf("正しい設定が通らない: %v", err)
	}
}

// 種別は、その範囲で使うものだけが窓に渡り、受けられ、絞れる。書かない範囲は今までどおり全部。
func TestScopeKinds(t *testing.T) {
	read := func(h *harness) vocabResponse {
		t.Helper()
		var got vocabResponse
		if err := json.Unmarshal(h.get(keyAppOne, "/v1/vocab").Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	h, _ := triageHarness(t)
	got := read(h)
	if len(got.OtherKinds) != 2 || got.OtherKinds[0].ID != "question" || got.OtherKinds[1].ID != "note" {
		t.Errorf("選べない種別の言葉が渡らない: %+v", got.OtherKinds)
	}
	if len(got.Kinds) != 4 || got.IntakeKind != "unsorted" {
		t.Errorf("種別が絞れていない: %+v %q", got.Kinds, got.IntakeKind)
	}
	body := func(kind string) string {
		return `{"origin":"human","kind":"` + kind + `","title":"a","body":"b","reporter_ref":"u-1"}`
	}
	if w := h.post(keyAppOne, body("spec")); w.Code != http.StatusCreated {
		t.Errorf("範囲の種別が受けられない: %d", w.Code)
	}
	wantError(t, h.post(keyAppOne, body("note")), http.StatusBadRequest, errUnknownKind)
	if w := h.get(keyAppOne, "/v1/cases?kind=spec"); w.Code != http.StatusOK || h.ledger.lastMatch.Kind != "spec" {
		t.Errorf("種別で絞れない: %d %+v", w.Code, h.ledger.lastMatch)
	}
	wantError(t, h.get(keyAppOne, "/v1/cases?kind=note"), http.StatusBadRequest, respond.InvalidRequest)

	plain := newHarness(t)
	got = read(plain)
	if len(got.Kinds) != 4 || got.IntakeKind != "" {
		t.Errorf("書いていない範囲の種別が変わった: %+v %q", got.Kinds, got.IntakeKind)
	}
	if b := plain.get(keyAppOne, "/v1/vocab").Body.String(); strings.Contains(b, "intake_kind") || strings.Contains(b, "other_kinds") {
		t.Error("書いていない範囲の応答に新しい欄が出ている")
	}
}

// 種別と区分は operate の人だけが付け直せる。承認の決まりは、承認できるかどうかと一緒に台帳へ渡す。
func TestPatchKindAndCategory(t *testing.T) {
	h, _ := triageHarness(t)
	as := func(roles, body string) int {
		return h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, body, HeaderPerson, person, HeaderRoles, roles).Code
	}
	if got := as("approve,assign", `{"kind":"bug"}`); got != http.StatusForbidden {
		t.Errorf("operate の無い人が種別を変えられる: %d", got)
	}
	if got := as("approve", `{"category":"stock"}`); got != http.StatusForbidden {
		t.Errorf("operate の無い人が区分を変えられる: %d", got)
	}
	if got := as("operate", `{"kind":"request","category":"stock"}`); got != http.StatusOK {
		t.Fatalf("operate の人が変えられない: %d", got)
	}
	ch := h.ledger.lastChanges
	if ch.Kind == nil || *ch.Kind != "request" || ch.Category == nil || *ch.Category != "stock" {
		t.Errorf("台帳へ渡っていない: %+v", ch)
	}
	r := ch.KindRules
	if r == nil || r.MayRelease || r.Pending != "pending" || r.Free != "not_required" || !r.NeedsApproval("request") || r.NeedsApproval("bug") {
		t.Errorf("承認の決まりが違う: %+v", r)
	}
	as("operate,approve", `{"kind":"bug"}`)
	if r := h.ledger.lastChanges.KindRules; r == nil || !r.MayRelease {
		t.Errorf("承認できる人が外せない: %+v", r)
	}
	for _, bad := range []string{`{"kind":"note"}`, `{"kind":"zzz"}`, `{"kind":""}`, `{"category":"zzz"}`, `{"category":""}`, `{"kind":null}`, `{"category":null}`} {
		if got := as("operate,approve", bad); got != http.StatusBadRequest {
			t.Errorf("%s が %d", bad, got)
		}
	}
	h.ledger.err = store.ErrApproveRequired
	wantError(t, h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"kind":"bug"}`, HeaderPerson, person, HeaderRoles, "operate"),
		http.StatusForbidden, errRoleRequired)
}

// 種別を付けて承認待ちになったら、承認できる人へだけ知らせる。報告した人には知らせない。
func TestKindToApprovalAsksApprovers(t *testing.T) {
	h, n := triageHarness(t)
	h.ledger.events = []store.AppliedEvent{
		{ID: 7, Type: store.EventKind, From: "unsorted", To: "request"},
		{ID: 8, Type: store.EventApproval, From: "not_required", To: "pending", Follows: true},
	}
	patch := func(headers ...string) {
		t.Helper()
		n.events = nil
		w := h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"kind":"request"}`,
			append([]string{HeaderPerson, person, HeaderRoles, "operate"}, headers...)...)
		if w.Code != http.StatusOK {
			t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
		}
	}
	patch(HeaderApprovers, approvers)
	if len(n.events) != 1 {
		t.Fatalf("知らせは 1 つのはず: %+v", n.events)
	}
	ev := n.events[0]
	if ev.Trigger != notify.TriggerApprovalRequest || ev.TriggerID != 8 || ev.CaseID != 41 || ev.Actor != person ||
		strings.Join(ev.To, ",") != "u-2001,u-2002" {
		t.Errorf("承認のお願いが違う: %+v", ev)
	}
	patch()
	if len(n.events) != 0 {
		t.Errorf("承認できる人が渡っていないのに知らせた: %+v", n.events)
	}
	// 承認の要らない種別へ付けたときは、だれにも知らせない。
	h.ledger.events = []store.AppliedEvent{{ID: 9, Type: store.EventKind, From: "unsorted", To: "bug"}}
	patch(HeaderApprovers, approvers)
	if len(n.events) != 0 {
		t.Errorf("種別の付け直しだけで知らせた: %+v", n.events)
	}
}

// 種別の付け直しと状態の変更を一緒に送ったら、報告した人への知らせは状態の分だけになる。
func TestKindWithStatusNotifiesOnlyStatus(t *testing.T) {
	h, n := triageHarness(t)
	h.ledger.events = []store.AppliedEvent{
		{ID: 7, Type: store.EventKind, From: "unsorted", To: "bug"},
		{ID: 8, Type: store.EventStatus, From: "new", To: "done"},
	}
	h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"kind":"bug","status":"done"}`, HeaderPerson, person, HeaderRoles, "operate")
	if len(n.events) != 1 || n.events[0].Trigger != store.EventStatus || n.events[0].TriggerID != 8 || len(n.events[0].Changes) != 1 {
		t.Errorf("知らせが違う: %+v", n.events)
	}
}

// 承認の要る種別で直接入った報告も、承認できる人へ知らせる。
func TestNewRequestAsksApprovers(t *testing.T) {
	h, n := triageHarness(t)
	post := func(kind string) []notify.Event {
		n.events = nil
		h.as(http.MethodPost, "/v1/cases", keyAppOne, `{"origin":"human","kind":"`+kind+`","title":"a","body":"b"}`,
			HeaderPerson, person, HeaderApprovers, approvers)
		return n.events
	}
	if got := post("request"); len(got) != 2 || got[0].Trigger != notify.TriggerNewCase || got[1].Trigger != notify.TriggerApprovalRequest || len(got[1].To) != 2 {
		t.Errorf("要望の知らせが違う: %+v", got)
	}
	if got := post("unsorted"); len(got) != 1 {
		t.Errorf("未分類で承認のお願いを送った: %+v", got)
	}
}

// 終わった案件の種別を後から要望にしても、承認のお願いは送らない。
func TestClosedCaseDoesNotAsk(t *testing.T) {
	h, n := triageHarness(t)
	h.ledger.events = []store.AppliedEvent{
		{ID: 7, Type: store.EventKind, From: "unsorted", To: "request"},
		{ID: 8, Type: store.EventApproval, From: "not_required", To: "pending", Follows: true},
	}
	for status, want := range map[string]int{"new": 1, "done": 0} {
		n.events = nil
		h.ledger.item.Status = status
		h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"kind":"request"}`,
			HeaderPerson, person, HeaderRoles, "operate", HeaderApprovers, approvers)
		if len(n.events) != want {
			t.Errorf("%s: 知らせが %d（%d のはず）", status, len(n.events), want)
		}
	}
}

// 承認できる人のヘッダーはただの宛先なので、形が違う値や多すぎる値で要求を断らない。
// 人の付いていない要求と、同じヘッダーが 2 つある要求は、ほかの身元のヘッダーと同じに断る。
func TestApproversHeader(t *testing.T) {
	h, _ := triageHarness(t)
	get := func(headers ...string) int {
		return h.as(http.MethodGet, "/v1/cases", keyAppOne, "", headers...).Code
	}
	many := make([]string, 0, maxApprovers+1)
	for i := 0; i <= maxApprovers; i++ {
		many = append(many, "u-"+strings.Repeat("1", i+1))
	}
	for name, c := range map[string]struct {
		headers []string
		want    int
	}{
		"人が無い":    {[]string{HeaderApprovers, "u-1"}, http.StatusBadRequest},
		"2 つある":   {[]string{HeaderPerson, person, HeaderApprovers, "u-1", HeaderApprovers, "u-2"}, http.StatusBadRequest},
		"制御文字":    {[]string{HeaderPerson, person, HeaderApprovers, "u-1\u200b"}, http.StatusOK},
		"多すぎる":    {[]string{HeaderPerson, person, HeaderApprovers, strings.Join(many, ",")}, http.StatusOK},
		"空は無いと同じ": {[]string{HeaderPerson, person, HeaderApprovers, ""}, http.StatusOK},
		"上限まで":    {[]string{HeaderPerson, person, HeaderApprovers, strings.Join(many[:maxApprovers], ",")}, http.StatusOK},
	} {
		if got := get(c.headers...); got != c.want {
			t.Errorf("%s: got %d want %d", name, got, c.want)
		}
	}
}

// 宛先にするのは、形の正しい人を上限まで。落とした数は運用ログに残す（識別子は書かない）。
func TestApproversAreTrimmed(t *testing.T) {
	h, n := triageHarness(t)
	ids := []string{"u-bad\u200b"}
	for i := 0; i <= maxApprovers; i++ {
		ids = append(ids, "u-"+strings.Repeat("1", i+1))
	}
	w := h.as(http.MethodPost, "/v1/cases", keyAppOne, `{"origin":"human","kind":"request","title":"a","body":"b"}`,
		HeaderPerson, person, HeaderApprovers, strings.Join(ids, ","))
	if w.Code != http.StatusCreated || len(n.events) != 2 || len(n.events[1].To) != maxApprovers || n.events[1].ToTenant != "tenant_a" {
		t.Errorf("宛先が違う: %d %+v", w.Code, n.events)
	}
	if log := h.logs.String(); !strings.Contains(log, "approvers_dropped") || !strings.Contains(log, "count=2") || strings.Contains(log, "u-bad") {
		t.Errorf("落とした数が残っていない: %s", log)
	}
}

// 承認待ちのまま終わっていた案件を開き直したら、お願いを送る。2 つ同時に変えても 1 通。
func TestReopenedCaseAsksAgain(t *testing.T) {
	h, n := triageHarness(t)
	for name, c := range map[string]struct {
		events   []store.AppliedEvent
		approval string
		want     int
	}{
		"開き直した":      {[]store.AppliedEvent{{ID: 9, Type: store.EventStatus, From: "done", To: "new"}}, "pending", 1},
		"開き直した・承認済み": {[]store.AppliedEvent{{ID: 9, Type: store.EventStatus, From: "done", To: "new"}}, "approved", 0},
		"進めただけ":      {[]store.AppliedEvent{{ID: 9, Type: store.EventStatus, From: "investigated", To: "new"}}, "pending", 0},
		"種別と一緒に開き直した": {[]store.AppliedEvent{
			{ID: 7, Type: store.EventKind, From: "bug", To: "request"},
			{ID: 8, Type: store.EventApproval, From: "not_required", To: "pending", Follows: true},
			{ID: 9, Type: store.EventStatus, From: "done", To: "new"}}, "pending", 1},
	} {
		n.events = nil
		h.ledger.events = c.events
		h.ledger.item.ApprovalState = c.approval
		h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"status":"new"}`,
			HeaderPerson, person, HeaderRoles, "operate", HeaderApprovers, approvers)
		asks := 0
		for _, e := range n.events {
			if e.Trigger == notify.TriggerApprovalRequest {
				asks++
			}
		}
		if asks != c.want {
			t.Errorf("%s: お願いが %d 通（%d のはず）", name, asks, c.want)
		}
	}
}

// 承認のお願いは、届いたかを運営側だけに見せ、いま承認できる人へ送り直せる。
func TestApprovalRequestResultAndResend(t *testing.T) {
	h, n := triageHarness(t)
	h.ledger.approvalNotify = store.NotifyState{State: store.NotifyFailed}
	see := func(roles string) bool {
		w := h.as(http.MethodGet, "/v1/cases/app_one-41", keyAppOne, "", HeaderPerson, person, HeaderRoles, roles)
		if w.Code != http.StatusOK {
			t.Fatalf("詳細が開けない: %d", w.Code)
		}
		return strings.Contains(w.Body.String(), `"approval_notify":{"state":"failed"`)
	}
	if !see("operate") || see("approve") || see("") {
		t.Error("お願いの結果を見せる相手が違う")
	}
	send := func(body string, headers ...string) int {
		n.events = nil
		return h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, body, append([]string{HeaderPerson, person}, headers...)...).Code
	}
	const again = `{"resend_approval":true}`
	if got := send(again, HeaderRoles, "operate", HeaderApprovers, "u-2002"); got != http.StatusOK || len(n.events) != 1 ||
		n.events[0].Trigger != notify.TriggerApprovalRequest || strings.Join(n.events[0].To, ",") != "u-2002" {
		t.Errorf("送り直しが違う: %d %+v", got, n.events)
	}
	if got := send(again, HeaderRoles, "approve", HeaderApprovers, "u-2002"); got != http.StatusForbidden {
		t.Errorf("operate の無い人が送り直せる: %d", got)
	}
	if got := send(again, HeaderRoles, "operate"); got != http.StatusConflict {
		t.Errorf("相手がいないのに受けた: %d", got)
	}
	for _, bad := range []string{`{"resend_approval":true,"resend":true}`, `{"resend_approval":true,"status":"done"}`} {
		if got := send(bad, HeaderRoles, "operate", HeaderApprovers, "u-2002"); got != http.StatusBadRequest {
			t.Errorf("%s が %d", bad, got)
		}
	}
	for _, c := range []store.Case{{ID: 41, Status: "new", ApprovalState: "approved"}, {ID: 41, Status: "done", ApprovalState: "pending"}} {
		h.ledger.item = c
		if got := send(again, HeaderRoles, "operate", HeaderApprovers, "u-2002"); got != http.StatusConflict || len(n.events) != 0 {
			t.Errorf("%+v: 決めることが無いのに受けた: %d", c, got)
		}
	}
	h.ledger.item = store.Case{ID: 41, Status: "new", ApprovalState: "approved"}
	if see("operate") {
		t.Error("承認が済んだ案件にお願いの結果を出している")
	}
	h.ledger.item = store.Case{ID: 41, Status: "done", ApprovalState: "pending"}
	if see("operate") {
		t.Error("終わった案件にお願いの結果を出している")
	}
}

// 承認を変えるときは、変更後が保留かどうかを台帳へ渡す（保留から外れたら、台帳が解除期限を空にする）。
func TestPatchTellsWhetherHold(t *testing.T) {
	h := newHarness(t)
	h.ledger.itemFound = true
	for value, want := range map[string]bool{"approved": false, "on_hold": true} {
		h.patch(`{"approval_state":"` + value + `"}`)
		if got := h.ledger.lastChanges.Hold; got == nil || *got != want {
			t.Errorf("%s: 保留かどうかが渡っていない: %v", value, got)
		}
	}
	h.patch(`{"status":"done"}`)
	if h.ledger.lastChanges.Hold != nil {
		t.Error("承認に触らないのに、保留かどうかを渡している")
	}
}

// 画面に出ていた値（expected）は台帳へ渡り、食い違えば 409 で断って、知らせもお願いも送らない。
func TestPatchExpected(t *testing.T) {
	h, n := triageHarness(t)
	patch := func(roles, body string) *httptest.ResponseRecorder {
		return h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, body,
			HeaderPerson, person, HeaderRoles, roles, HeaderApprovers, approvers)
	}
	const all = "operate,approve,assign"

	// 区分なしは空文字、担当なしは null。設定から外した種別（note）や、一覧に無い状態でも断らない。
	w := patch(all, `{"kind":"bug","expected":{"kind":"note","category":"","status":"old","approval_state":"pending","assignee_ref":null}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("通らない: %d %s", w.Code, w.Body.String())
	}
	e := h.ledger.lastChanges.Expected
	if e == nil || *e.Kind != "note" || *e.Category != "" || *e.Status != "old" || *e.ApprovalState != "pending" || e.Assignee == nil || *e.Assignee != "" {
		t.Fatalf("台帳へ渡っていない: %+v", e)
	}
	patch(all, `{"status":"done","expected":{"status":"new"}}`)
	if e := h.ledger.lastChanges.Expected; e == nil || e.Kind != nil || e.Category != nil || e.ApprovalState != nil || e.Assignee != nil {
		t.Errorf("書いていない欄まで比べる: %+v", e)
	}
	patch(all, `{"status":"done"}`)
	if e := h.ledger.lastChanges.Expected; e != nil {
		t.Errorf("書いていないのに比べる: %+v", e)
	}

	for _, bad := range []string{
		`{"expected":{"status":"new"}}`, // 変えるものが無い
		`{"resend":true,"expected":{"status":"new"}}`,
		`{"resend_approval":true,"expected":{}}`,
		`{"status":"done","expected":{"actor_ref":"u-1"}}`,
		`{"status":"done","expected":{"status":null}}`,
		`{"status":"done","expected":{"status":""}}`,
		`{"status":"done","expected":{"status":1}}`,
		`{"status":"done","expected":{"category":null}}`,
		`{"status":"done","expected":{"assignee_ref":""}}`,
		`{"status":"done","expected":{"kind":"` + strings.Repeat("x", 65) + `"}}`,
		`{"status":"done","expected":{"kind":"a\u200bb"}}`,
	} {
		if got := patch(all, bad); got.Code != http.StatusBadRequest {
			t.Errorf("%s が %d", bad, got.Code)
		}
	}

	before := len(n.snapshot())
	h.ledger.err = store.ErrCaseChanged
	h.ledger.events = []store.AppliedEvent{{ID: 9, Type: store.EventApproval, From: "rejected", To: "pending"}}
	wantError(t, patch(all, `{"approval_state":"approved","expected":{"approval_state":"pending"}}`), http.StatusConflict, errCaseChanged)
	if got := len(n.snapshot()); got != before {
		t.Errorf("断ったのに知らせた: %d 件", got-before)
	}
	// 役割が無い人には、食い違いより先に権限で断る（案件の値が変わったことを伝えない）。
	wantError(t, patch("operate", `{"approval_state":"approved","expected":{"approval_state":"pending"}}`), http.StatusForbidden, errRoleRequired)
}

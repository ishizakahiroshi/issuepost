package notify

import (
	"strings"
	"testing"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 返事と状態の変更を 1 通にまとめたときは、見出しは返事で、変わったことも載る。
func TestComposeReplyWithChanges(t *testing.T) {
	label := func(id string) string { return map[string]string{"new": "未対応", "done": "完成"}[id] }
	m := compose(store.Notice{Number: "app_one-12", Title: "件名"}, Event{
		Trigger: TriggerReply,
		Changes: []Change{{What: TriggerStatus, From: "new", To: "done"}},
		Text:    "直りました。",
	}, label, "")
	if m.Subject != "[app_one-12] 返事が届きました" {
		t.Errorf("件名が違う: %q", m.Subject)
	}
	for _, want := range []string{"変わったこと: 状態 未対応 → 完成", "返事: 直りました。"} {
		if !strings.Contains(m.Body, want) {
			t.Errorf("本文に %q が無い:\n%s", want, m.Body)
		}
	}
}

// 送り直しは、見出しで再送と分かり、いまの状態を載せる。
func TestComposeResend(t *testing.T) {
	label := func(id string) string { return map[string]string{"done": "完成"}[id] }
	n := store.Notice{Number: "app_one-12", Title: "件名", Status: "done"}
	m := compose(n, Event{Trigger: TriggerReply, Text: "直りました。", Resend: true}, label, "")
	if m.Subject != "[app_one-12] 返事が届きました（再送）" {
		t.Errorf("件名が違う: %q", m.Subject)
	}
	if !strings.Contains(m.Body, "いまの状態: 完成") || !strings.Contains(m.Body, "返事: 直りました。") {
		t.Errorf("本文が違う:\n%s", m.Body)
	}
	// 送り直しでなければ、いまの状態は載せない（変わったことだけを載せる）。
	if m := compose(n, Event{Trigger: TriggerReply, Text: "x"}, label, ""); strings.Contains(m.Body, "いまの状態") {
		t.Errorf("ふだんの知らせに、いまの状態が載っている:\n%s", m.Body)
	}
}

// 承認のお願いは、渡された人にだけ送る。報告した人には送らない。本文に人の識別子は載せない。
func TestApprovalRequestGoesToApprovers(t *testing.T) {
	label := func(id string) string {
		return map[string]string{"request": "要望", "production": "本番"}[id]
	}
	n := store.Notice{Number: "app_one-12", Title: "件名", ReporterRef: reporter, Kind: "request", Environment: "production"}
	m := compose(n, Event{Trigger: TriggerApprovalRequest, To: []string{"u-2001"}}, label, "")
	if m.Subject != "[app_one-12] 承認をお願いします" {
		t.Errorf("件名が違う: %q", m.Subject)
	}
	if !strings.Contains(m.Body, "種別: 要望") || !strings.Contains(m.Body, "場所: 環境 本番") || strings.Contains(m.Body, "u-2001") || strings.Contains(m.Body, reporter) {
		t.Errorf("本文が違う:\n%s", m.Body)
	}

	st := newFakeStore()
	st.notice = store.Notice{Number: "app_one-12", Source: "app_one", TenantRef: "tenant_a", Title: "件名", ReporterRef: reporter, People: []string{sameHere}}
	nt, _ := newTestNotifier(testConfig(t, nil), st, nil)
	nt.Dispatch(Event{CaseID: 12, Trigger: TriggerApprovalRequest, TriggerID: 8, Actor: operator, To: []string{"u-2001", operator}})
	nt.Wait()
	if len(st.rows) != 1 || st.rows[0].PersonRef != "u-2001" || st.rows[0].Trigger != TriggerApprovalRequest {
		t.Errorf("宛先が違う: %+v", st.rows)
	}

	// 受け取らない設定の人には送らない。
	st.rows, st.disabled = nil, map[string]bool{"u-2001": true}
	nt.Dispatch(Event{CaseID: 12, Trigger: TriggerApprovalRequest, TriggerID: 8, Actor: operator, To: []string{"u-2001"}, ToTenant: "tenant_a"})
	nt.Wait()
	if len(st.rows) != 1 || st.rows[0].Result != ResultSkippedDisabled {
		t.Errorf("受け取らない設定が効いていない: %+v", st.rows)
	}
}

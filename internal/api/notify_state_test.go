package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ishizakahiroshi/issuepost/internal/notify"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 知らせの結果は、運営側（operate の役割か、身元の無い呼び出し）にだけ付ける。
func TestNotifyStateOnlyForOperators(t *testing.T) {
	at := time.Date(2026, 12, 4, 5, 40, 33, 0, time.UTC)
	for _, c := range []struct {
		name    string
		headers []string
		want    bool
	}{
		{"身元の無い呼び出し", nil, true},
		{"operate の人", []string{HeaderPerson, person, HeaderRoles, "operate"}, true},
		{"役割の無い人", []string{HeaderPerson, person}, false},
		{"承認だけの人", []string{HeaderPerson, person, HeaderRoles, "approve"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			kase := store.Case{ID: 41, Number: "app_one-41", TenantRef: "tenant_a", ReporterRef: person}
			h.ledger.item, h.ledger.itemFound = kase, true
			h.ledger.list = []store.Case{kase}
			h.ledger.notifyStates = map[uint64]store.NotifyState{41: {State: store.NotifySent, At: at}}

			var list struct {
				Cases []map[string]any `json:"cases"`
			}
			w := h.as(http.MethodGet, "/v1/cases", keyAppOne, "", c.headers...)
			if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Cases) != 1 {
				t.Fatalf("一覧を読めない: %d %s", w.Code, w.Body.String())
			}
			var one map[string]any
			w = h.as(http.MethodGet, "/v1/cases/app_one-41", keyAppOne, "", c.headers...)
			if err := json.Unmarshal(w.Body.Bytes(), &one); err != nil || w.Code != http.StatusOK {
				t.Fatalf("詳細を読めない: %d %s", w.Code, w.Body.String())
			}
			for where, got := range map[string]map[string]any{"一覧": list.Cases[0], "詳細": one} {
				n, has := got["notify"].(map[string]any)
				if has != c.want {
					t.Errorf("%s: notify の有無が違う: %v", where, got["notify"])
				}
				if has && (n["state"] != "sent" || n["at"] != "2026-12-04T05:40:33Z") {
					t.Errorf("%s: 中身が違う: %v", where, n)
				}
			}
			if !c.want && len(h.ledger.notifyAsked) != 0 {
				t.Error("見せない人なのに、知らせの結果を引いている")
			}
		})
	}
}

// 状態と返事を一緒に送ると、知らせは返事の 1 通だけで、変わったことも載る。
func TestPatchWithReplyDispatchesOnce(t *testing.T) {
	h, n := newNotifyHarness(t, exampleTOML+notifyTOML)
	h.ledger.item, h.ledger.itemFound = store.Case{ID: 41, Number: "app_one-41"}, true
	h.ledger.events = []store.AppliedEvent{
		{ID: 7, Type: store.EventStatus, From: "new", To: "done"},
		{ID: 9, Type: store.EventReply},
	}
	w := h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"status":"done","reply":"直りました。"}`,
		HeaderPerson, person, HeaderRoles, "operate")
	if w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if r := h.ledger.lastChanges.Reply; r == nil || *r != "直りました。" || h.ledger.lastChanges.ActorRef != person {
		t.Errorf("台帳へ渡した返事が違う: %+v", h.ledger.lastChanges)
	}
	evs := n.snapshot()
	if len(evs) != 1 {
		t.Fatalf("知らせの数が違う: %+v", evs)
	}
	ev := evs[0]
	if ev.Trigger != notify.TriggerReply || ev.TriggerID != 9 || ev.Text != "直りました。" ||
		len(ev.Changes) != 1 || ev.Changes[0].To != "done" {
		t.Errorf("知らせの中身が違う: %+v", ev)
	}
}

// 返事には operate の役割と、書いた人が要る。空の返事は受けない。
func TestPatchReplyValidation(t *testing.T) {
	for _, c := range []struct {
		name, body string
		headers    []string
		want       int
	}{
		{"役割が無い", `{"reply":"x"}`, []string{HeaderPerson, person, HeaderRoles, "approve"}, http.StatusForbidden},
		{"書いた人が無い", `{"reply":"x"}`, nil, http.StatusBadRequest},
		{"書いた人がある", `{"reply":"x","actor_ref":"u-9001"}`, nil, http.StatusOK},
		{"空の返事", `{"reply":"","actor_ref":"u-9001"}`, nil, http.StatusBadRequest},
		{"null の返事", `{"reply":null,"status":"done","actor_ref":"u-9001"}`, nil, http.StatusBadRequest},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.ledger.itemFound = true
			w := h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, c.body, c.headers...)
			if w.Code != c.want {
				t.Errorf("status が違う: got %d want %d (%s)", w.Code, c.want, w.Body.String())
			}
		})
	}
}

// 送り直しは、最後に知らせた出来事をもう一度送る。案件は書き換えない。
func TestResend(t *testing.T) {
	operate := []string{HeaderPerson, person, HeaderRoles, "operate"}
	last := &store.LastNotice{Trigger: notify.TriggerReply, TriggerID: 9, Text: "直りました。"}
	for _, c := range []struct {
		name    string
		body    string
		headers []string
		found   bool
		last    *store.LastNotice
		want    int
	}{
		{"送り直す", `{"resend":true}`, operate, true, last, http.StatusOK},
		{"役割が無い", `{"resend":true}`, []string{HeaderPerson, person}, true, last, http.StatusForbidden},
		{"案件が無い", `{"resend":true}`, operate, false, last, http.StatusNotFound},
		{"一度も知らせていない", `{"resend":true}`, operate, true, nil, http.StatusConflict},
		{"ほかの項目と一緒", `{"resend":true,"status":"done"}`, operate, true, last, http.StatusBadRequest},
		{"false だけ", `{"resend":false}`, operate, true, last, http.StatusBadRequest},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, n := newNotifyHarness(t, exampleTOML+notifyTOML)
			h.ledger.item, h.ledger.itemFound = store.Case{ID: 41, Number: "app_one-41"}, c.found
			h.ledger.lastNotice = c.last
			w := h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, c.body, c.headers...)
			if w.Code != c.want {
				t.Fatalf("status が違う: got %d want %d (%s)", w.Code, c.want, w.Body.String())
			}
			if !h.ledger.lastChanges.Empty() {
				t.Errorf("送り直しで案件を書き換えた: %+v", h.ledger.lastChanges)
			}
			evs := n.snapshot()
			if c.want != http.StatusOK {
				if len(evs) != 0 {
					t.Errorf("断ったのに送った: %+v", evs)
				}
				return
			}
			if len(evs) != 1 || !evs[0].Resend || evs[0].CaseID != 41 || evs[0].Trigger != notify.TriggerReply ||
				evs[0].TriggerID != 9 || evs[0].Text != "直りました。" || evs[0].Actor != person {
				t.Errorf("送り直しの中身が違う: %+v", evs)
			}
		})
	}
}

// 運営の部屋への知らせの失敗は、運営側の数にだけ入る。報告した人には関係が無く、直す手立ても無い。
func TestRoomFailureOnlyForOperators(t *testing.T) {
	for _, c := range []struct {
		name    string
		headers []string
		want    float64
	}{
		{"身元の無い呼び出し", nil, 3},
		{"operate の人", []string{HeaderPerson, "u-9001", HeaderRoles, "operate"}, 3},
		{"報告した人", []string{HeaderPerson, person}, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.ledger.item = store.Case{ID: 41, Number: "app_one-41", TenantRef: "tenant_a", ReporterRef: person}
			h.ledger.itemFound = true
			h.ledger.extras = store.Extras{NotifyFailed: 2, RoomFailed: 1}
			var got map[string]any
			w := h.as(http.MethodGet, "/v1/cases/app_one-41", keyAppOne, "", c.headers...)
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got["notify_failed"] != c.want {
				t.Errorf("送れなかった数が違う: %v（%v のはず）", got["notify_failed"], c.want)
			}
		})
	}
}

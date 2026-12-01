package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// involvedTOML は、app_one の範囲を 2 つの顧客にし、関わった案件だけを見せる設定にする。
func involvedTOML() string {
	return strings.Replace(twoTenants(exampleTOML), `tenant = ["tenant_a", "tenant_b"]`,
		"tenant = [\"tenant_a\", \"tenant_b\"]\ninvolved_only = true", 1)
}

// 関わった案件だけの設定では、詳細は報告した本人・「同じです」を押した人・operate だけ。
// 「同じです」を押した人にも、報告した人の識別子は見せない。
func TestInvolvedOnlyDetail(t *testing.T) {
	setup := func() *harness {
		h := newHarnessWith(t, involvedTOML())
		h.ledger.item = store.Case{ID: 41, Number: "app_one-41", ReporterRef: person, TenantRef: "tenant_a", Origin: "human"}
		h.ledger.itemFound = true
		return h
	}
	const path = "/v1/cases/app_one-41"
	third := "u-1003"

	// 関わっていない人には「無い」。
	h := setup()
	wantError(t, h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, otherPerson, HeaderTenant, "tenant_a"),
		http.StatusNotFound, errNotFound)

	// 報告した本人には返す。自分の識別子は残る。
	h = setup()
	w := h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a")
	var got caseDetail
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ReporterRef != person {
		t.Fatalf("本人に返していない: %d %s", w.Code, w.Body.String())
	}

	// 「同じです」を押した人には返すが、報告した人の識別子は消す。
	h = setup()
	h.ledger.involved = map[uint64]bool{41: true}
	w = h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, third, HeaderTenant, "tenant_a")
	got = caseDetail{}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("同じですを押した人に返していない: %d %s", w.Code, w.Body.String())
	}
	if got.ReporterRef != "" {
		t.Errorf("報告した人の識別子を見せている: %q", got.ReporterRef)
	}

	// operate には返す。識別子も見せる。
	h = setup()
	w = h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, otherPerson, HeaderTenant, "tenant_a", HeaderRoles, "operate")
	got = caseDetail{}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ReporterRef != person {
		t.Errorf("operate に返していない: %d %s", w.Code, w.Body.String())
	}

	// 関わっていない案件には既読も付けられない。
	h = setup()
	wantError(t, h.as(http.MethodPost, path+"/reads", keyAppOne, "", HeaderPerson, otherPerson, HeaderTenant, "tenant_a"),
		http.StatusNotFound, errNotFound)

	// 設定が無ければ、同じ顧客の人はどの案件も読める（今までどおり）。
	h = newHarnessWith(t, twoTenants(exampleTOML))
	h.ledger.item = store.Case{ID: 41, Number: "app_one-41", ReporterRef: person, TenantRef: "tenant_a", Origin: "human"}
	h.ledger.itemFound = true
	if w := h.as(http.MethodGet, path, keyAppOne, "", HeaderPerson, otherPerson, HeaderTenant, "tenant_a"); w.Code != http.StatusOK {
		t.Errorf("設定が無いのに同じ顧客の人へ返していない: %d", w.Code)
	}
}

// 関わった案件だけの設定の一覧。関わっていない案件は開けない印を付け、人と URL を消す。
// 検知した異常は一覧に出さない（範囲で人の報告だけに絞る）。
func TestInvolvedOnlyList(t *testing.T) {
	h := newHarnessWith(t, involvedTOML())
	h.ledger.list = []store.Case{
		{ID: 43, Number: "app_one-43", ReporterRef: otherPerson, TenantRef: "tenant_a", URL: "https://app.example/x", AssigneeRef: "u-9", Origin: "human"},
		{ID: 42, Number: "app_one-42", ReporterRef: "u-1003", TenantRef: "tenant_a", URL: "https://app.example/y", Origin: "human"},
		{ID: 41, Number: "app_one-41", ReporterRef: person, TenantRef: "tenant_a", URL: "https://app.example/z", Origin: "human"},
	}
	h.ledger.involved = map[uint64]bool{42: true}

	w := h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a")
	var out caseList
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Cases) != 3 {
		t.Fatalf("一覧が返らない: %d %s", w.Code, w.Body.String())
	}
	if f := h.ledger.filterSnapshot(); len(f.Origins) != 1 || f.Origins[0] != "human" {
		t.Errorf("検知した異常を一覧から外していない: %+v", f)
	}
	other, joined, mine := out.Cases[0], out.Cases[1], out.Cases[2]
	if !other.Locked || other.ReporterRef != "" || other.Place.URL != "" || other.AssigneeRef != nil {
		t.Errorf("関わっていない案件を絞っていない: %+v", other)
	}
	if joined.Locked || joined.ReporterRef != "" || joined.Place.URL == "" {
		t.Errorf("同じですを押した案件の見せ方が違う: %+v", joined)
	}
	if mine.Locked || mine.ReporterRef != person || mine.Place.URL == "" {
		t.Errorf("自分の案件の見せ方が違う: %+v", mine)
	}

	// operate は絞らない。
	w = h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a", HeaderRoles, "operate")
	out = caseList{}
	if json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Cases) != 3 || out.Cases[0].Locked || out.Cases[0].ReporterRef != otherPerson {
		t.Errorf("operate の一覧を絞っている: %s", w.Body.String())
	}
	if f := h.ledger.filterSnapshot(); len(f.Origins) != 0 {
		t.Errorf("operate の一覧から検知した異常を外している: %+v", f)
	}
}

// 読んでよい顧客のヘッダー。読むときだけ広げ、書くときは自分の顧客のまま。
func TestReadTenantsHeader(t *testing.T) {
	h := newHarnessWith(t, twoTenants(exampleTOML))
	h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a",
		HeaderReadTenants, "tenant_b, tenant_a,")
	if f := h.ledger.filterSnapshot(); strings.Join(f.Tenants, ",") != "tenant_a,tenant_b" {
		t.Errorf("読む範囲が違う: %+v", f)
	}

	// 書くときは自分の顧客だけ。
	h.ledger.itemFound = true
	h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, `{"status":"done"}`,
		HeaderPerson, person, HeaderTenant, "tenant_a", HeaderRoles, "operate", HeaderReadTenants, "tenant_b")
	if f := h.ledger.filterSnapshot(); strings.Join(f.Tenants, ",") != "tenant_a" {
		t.Errorf("書く範囲を広げている: %+v", f)
	}

	// 範囲の外の顧客は 403。人が無いのに付いていれば 400。2 つあれば 400。
	wantError(t, h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a",
		HeaderReadTenants, "tenant_z"), http.StatusForbidden, errOutOfScope)
	wantError(t, h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderReadTenants, "tenant_b"),
		http.StatusBadRequest, errPersonRequired)
	r := h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a",
		HeaderReadTenants, "tenant_b", HeaderReadTenants, "tenant_b")
	if r.Code != http.StatusBadRequest {
		t.Errorf("同じヘッダーが 2 つあるのに通した: %d", r.Code)
	}
}

// 関わっていない案件は、役割（approve・assign）があっても書き換えられない。
// 書き換えの応答は案件の全体を返すので、通すと詳細が読めてしまう。
func TestInvolvedOnlyPatch(t *testing.T) {
	h := newHarnessWith(t, involvedTOML())
	h.ledger.item = store.Case{ID: 41, Number: "app_one-41", ReporterRef: person, TenantRef: "tenant_a", Origin: "human",
		Body: "本文", ApprovalState: "pending"}
	h.ledger.itemFound = true
	for _, c := range []struct{ roles, body string }{
		{"approve", `{"approval_state":"pending"}`},
		{"assign", `{"assignee_ref":"u-9"}`},
	} {
		wantError(t, h.as(http.MethodPatch, "/v1/cases/app_one-41", keyAppOne, c.body,
			HeaderPerson, otherPerson, HeaderTenant, "tenant_a", HeaderRoles, c.roles), http.StatusNotFound, errNotFound)
	}
}

// 開けない行には、元の ID と期日も出さない。
func TestInvolvedOnlyLockedRowDropsLegacy(t *testing.T) {
	h := newHarnessWith(t, involvedTOML())
	h.ledger.list = []store.Case{{ID: 43, Number: "app_one-43", ReporterRef: otherPerson, TenantRef: "tenant_a",
		Origin: "human", LegacyRef: "old-7"}}
	w := h.as(http.MethodGet, "/v1/cases", keyAppOne, "", HeaderPerson, person, HeaderTenant, "tenant_a")
	var out caseList
	if json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Cases) != 1 || !out.Cases[0].Locked || out.Cases[0].LegacyRef != "" {
		t.Errorf("開けない行に元の ID が残っている: %s", w.Body.String())
	}
}

// 別の顧客に同じ識別子の人がいても、その人の案件を自分のものとして扱わない。
func TestReporterMatchesTenantToo(t *testing.T) {
	h := newHarnessWith(t, involvedTOML())
	h.ledger.item = store.Case{ID: 51, Number: "app_one-51", ReporterRef: person, TenantRef: "tenant_b", Origin: "human"}
	h.ledger.itemFound = true
	h.ledger.involved = map[uint64]bool{51: true} // 別の顧客の同じ識別子の人が「同じです」を押している
	wantError(t, h.as(http.MethodGet, "/v1/cases/app_one-51", keyAppOne, "",
		HeaderPerson, person, HeaderTenant, "tenant_a", HeaderReadTenants, "tenant_b"), http.StatusNotFound, errNotFound)
}

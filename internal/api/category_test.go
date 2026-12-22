package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ishizakahiroshi/doorpost/respond"
)

// 区分・環境・添付の期限を書いた範囲。
func withOptions(toml, lines string) string {
	return strings.Replace(toml, "tenant = [\"tenant_a\"]\n", "tenant = [\"tenant_a\"]\n"+lines+"\n", 1)
}

const optionLines = `show_environment = true
categories = ["sales", "stock"]
attachment_days_after_close = 31`

const labelLines = `
[labels.ja]
staging = "検証"
sales = "販売"
`

func caseBody(extra string) string {
	return `{"origin":"human","kind":"bug","title":"a","body":"b","reporter_ref":"u-1"` + extra + `}`
}

// 語彙に環境と区分が出るのは、設定に書いたアプリだけ。
func TestVocabEnvironmentsAndCategories(t *testing.T) {
	read := func(h *harness) vocabResponse {
		t.Helper()
		var got vocabResponse
		if err := json.Unmarshal(h.get(keyAppOne, "/v1/vocab?lang=ja").Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := read(newHarnessWith(t, withOptions(exampleTOML, optionLines)+labelLines))
	if len(got.Environments) != 2 || got.Environments[0].Label != "production" || got.Environments[1] != (vocabItem{"staging", "検証"}) {
		t.Errorf("環境が違う: %+v", got.Environments)
	}
	if len(got.Categories) != 2 || got.Categories[0] != (vocabItem{"sales", "販売"}) || got.Categories[1].Label != "stock" {
		t.Errorf("区分が違う: %+v", got.Categories)
	}
	got = read(newHarness(t))
	if got.Environments == nil || len(got.Environments) != 0 || got.Categories == nil || len(got.Categories) != 0 {
		t.Errorf("設定に無いのに出ている（または null）: %+v %+v", got.Environments, got.Categories)
	}
}

// 区分は設定にあるものだけを受け、保存へ渡す。書かないことは許す。
func TestCaseCategory(t *testing.T) {
	h := newHarnessWith(t, withOptions(exampleTOML, optionLines))
	if w := h.post(keyAppOne, caseBody(`,"category":"stock"`)); w.Code != http.StatusCreated {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if got := h.ledger.last.Category; got != "stock" {
		t.Errorf("区分が渡っていない: %q", got)
	}
	if w := h.post(keyAppOne, caseBody("")); w.Code != http.StatusCreated {
		t.Errorf("区分なしが通らない: %d", w.Code)
	}
	wantError(t, h.post(keyAppOne, caseBody(`,"category":"other"`)), http.StatusBadRequest, errUnknownCategory)
	wantError(t, newHarness(t).post(keyAppOne, caseBody(`,"category":"sales"`)), http.StatusBadRequest, errUnknownCategory)
}

// 一覧の環境と区分は、設定にあるものだけで絞れる。
func TestListEnvironmentAndCategory(t *testing.T) {
	h := newHarnessWith(t, withOptions(exampleTOML, optionLines))
	if w := h.get(keyAppOne, "/v1/cases?environment=staging&category=sales"); w.Code != http.StatusOK {
		t.Fatalf("status が違う: %d (%s)", w.Code, w.Body.String())
	}
	if m := h.ledger.lastMatch; m.Environment != "staging" || m.Category != "sales" {
		t.Errorf("絞り込みが渡っていない: %+v", m)
	}
	for _, q := range []string{"environment=", "environment=develop", "category=", "category=other"} {
		wantError(t, h.get(keyAppOne, "/v1/cases?"+q), http.StatusBadRequest, respond.InvalidRequest)
	}
}

func TestScopeOptionsValidation(t *testing.T) {
	for name, lines := range map[string]string{
		"負の日数":   "attachment_days_after_close = -1",
		"桁違いの日数": "attachment_days_after_close = 99999",
		"区分の重複":  `categories = ["a", "a"]`,
		"空の区分":   `categories = [""]`,
		"長い区分":   `categories = ["` + strings.Repeat("a", 65) + `"]`,
	} {
		if _, err := decode(t, withOptions(exampleTOML, lines)); err == nil {
			t.Errorf("%s が通った", name)
		}
	}
	// アプリをまたぐ範囲には書けない。
	wide := strings.Replace(exampleTOML, "source = [\"*\"]\ntenant = [\"*\"]\n", "source = [\"*\"]\ntenant = [\"*\"]\nattachment_days_after_close = 31\n", 1)
	if wide == exampleTOML {
		t.Fatal("置き換えられていない")
	}
	if _, err := decode(t, wide); err == nil {
		t.Error("source が * の範囲に期限を書けた")
	}

	c, err := decode(t, withOptions(exampleTOML, optionLines))
	if err != nil {
		t.Fatal(err)
	}
	if r := c.AttachmentRules(); len(r) != 1 || r[0].Source != "app_one" || r[0].Days != 31 {
		t.Errorf("期限が違う: %+v", r)
	}
	c, err = decode(t, exampleTOML)
	if err != nil {
		t.Fatal(err)
	}
	if r := c.AttachmentRules(); len(r) != 0 {
		t.Errorf("書いていないのに期限がある: %+v", r)
	}
}

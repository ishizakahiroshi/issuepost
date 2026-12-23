package store

import (
	"errors"
	"testing"
)

// 種別に連れて動く承認。外せるのは承認できる人だけで、外したら承認は最初からになる。
func TestKindRulesApproval(t *testing.T) {
	rules := func(may bool) *KindRules {
		return &KindRules{NeedsApproval: func(k string) bool { return k == "request" }, Pending: "pending", Free: "not_required", MayRelease: may}
	}
	for _, c := range []struct {
		from, to, approval string
		may                bool
		want               string
		err                error
	}{
		{"unsorted", "request", "not_required", false, "pending", nil},
		{"unsorted", "bug", "not_required", false, "not_required", nil},
		{"request", "bug", "pending", true, "not_required", nil},
		{"request", "bug", "approved", true, "not_required", nil},
		{"request", "bug", "on_hold", true, "not_required", nil},
		{"request", "bug", "pending", false, "", ErrApproveRequired},
		{"request", "bug", "rejected", false, "", ErrApproveRequired},
		{"request", "request", "approved", false, "approved", nil},
	} {
		got, err := rules(c.may).approvalFor(c.from, c.to, c.approval)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s→%s（%s・外せる=%v）: got %q %v", c.from, c.to, c.approval, c.may, got, err)
		}
	}
	if (Changes{Kind: new(string)}).Empty() || (Changes{Category: new(string)}).Empty() {
		t.Error("種別か区分だけの変更が「変更なし」になる")
	}
}

package store

import (
	"errors"
	"strings"
	"testing"
)

// 種別に連れて動く承認。外せるのは承認できる人だけで、外したら承認は最初からになる。
func TestKindRulesApproval(t *testing.T) {
	rules := func(may bool) *KindRules {
		return &KindRules{NeedsApproval: func(k string) bool { return k == "request" || k == "budget" }, Pending: "pending", Free: "not_required", MayRelease: may}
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
		// 後から「承認が要る」に変えた種別どうし。承認不要のまま残っていれば、ここで承認待ちにする
		{"request", "budget", "not_required", false, "pending", nil},
		{"request", "budget", "approved", false, "approved", nil},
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

// 受け取った側の整理（種別・区分・連れて動いた承認）では、報告した人に未読を付けない。
// 承認のお願いは、報告した側への知らせの結果・送り直し・送れなかった数に混ぜない。
func TestTriageStaysOutOfReporterViews(t *testing.T) {
	if !strings.Contains(unreadSQL, "e.event_type NOT IN ('kind','category','"+eventApprovalFollow+"')") {
		t.Error("種別の付け直しで未読が付く")
	}
	if !strings.Contains(approvalNotifySQL, "d.trigger_type = 'approval_request'") {
		t.Error("お願いの結果に、ほかの知らせが混ざる")
	}
	for name, c := range map[string]struct {
		sql  string
		want int
	}{
		"結果": {notifyStatesSQL, 3}, "送れなかった数": {notifyFailedSQL, 1}, "最後の知らせ": {lastNoticeSQL, 1},
	} {
		if got := strings.Count(c.sql, "trigger_type <> 'approval_request'"); got != c.want {
			t.Errorf("%s: 承認のお願いを外す条件が %d か所（%d のはず）", name, got, c.want)
		}
	}
}

// 混雑で捨てた知らせ（宛先の無い not_attempted の行）が最後の出来事なら、それを送り直す。
// 宛先のある行だけを見ると、1 つ前の知らせが届いて「送信済み」に変わり、捨てた返事に気づけない。
func TestLastNoticeCountsDropped(t *testing.T) {
	want := `(d.person_ref IS NOT NULL OR (d.result = 'not_attempted' AND d.trigger_type <> 'new_case'))`
	if !strings.Contains(lastNoticeSQL, want) {
		t.Errorf("捨てた知らせを数えていない:\n%s", lastNoticeSQL)
	}
}

// 送れなかった数は、報告した側への知らせと、運営の部屋への知らせを分けて数える。
// 捨てた分は、同じ出来事を後で誰かへ送っていれば数えない（結果はその人の行が持つ）。
func TestNotifyFailedSplitsRoom(t *testing.T) {
	for _, want := range []string{
		"COUNT(CASE WHEN d.trigger_type <> 'new_case' THEN 1 END)",
		"COUNT(CASE WHEN d.trigger_type = 'new_case' THEN 1 END)",
		"(d.person_ref IS NULL AND d.result = 'not_attempted' AND o.person_ref IS NOT NULL)",
	} {
		if !strings.Contains(notifyFailedSQL, want) {
			t.Errorf("%q が無い:\n%s", want, notifyFailedSQL)
		}
	}
}

// 「同じです」を押した人の未読は、押した後の動きだけで付く。案件を入れたときの状態と承認の行は
// 報告した人の名前で残るので、押す前まで数えると、押しただけで自分に未読が付く。
func TestUnreadStartsWhenJoined(t *testing.T) {
	q := strings.Join(strings.Fields(unreadSQL), " ")
	for _, want := range []string{
		"CAST('1000-01-01 00:00:00' AS DATETIME) AS since FROM cases c WHERE c.reporter_ref = ?",
		"p.reported_at AS since FROM case_people p",
		"e.actor_ref <> ? AND e.occurred_at > x.since",
		"y.author_ref <> ? AND y.replied_at > x.since",
		// 報告した本人が押していても、同じ案件を 2 行にしない。検知した異常は reporter_ref が NULL
		"(c.reporter_ref IS NULL OR c.reporter_ref <> p.reporter_ref)",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("%q が無い:\n%s", want, unreadSQL)
		}
	}
}

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

// scriptDriver は、流れた文を覚えるだけの代わりのドライバ。案件は「承認の要る種別・保留中」の 1 件。
type scriptDriver struct {
	execs    []string
	approval []driver.Value // approvalNoteSQL の答え（無ければ 0 行）
	locked   []driver.Value // 書き換える前の案件（無ければ下の「保留中」の 1 件）
}

type scriptStmt struct {
	d *scriptDriver
	q string
}

type scriptRows struct {
	cols int
	row  []driver.Value
}

func (d *scriptDriver) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *scriptDriver) Driver() driver.Driver                        { return nil }
func (d *scriptDriver) Prepare(q string) (driver.Stmt, error)        { return &scriptStmt{d, q}, nil }
func (d *scriptDriver) Begin() (driver.Tx, error)                    { return d, nil }
func (d *scriptDriver) Close() error                                 { return nil }
func (d *scriptDriver) Commit() error                                { return nil }
func (d *scriptDriver) Rollback() error                              { return nil }

func (s *scriptStmt) Close() error  { return nil }
func (s *scriptStmt) NumInput() int { return -1 }
func (s *scriptStmt) Exec([]driver.Value) (driver.Result, error) {
	s.d.execs = append(s.d.execs, s.q)
	return driver.RowsAffected(1), nil
}
func (s *scriptStmt) Query([]driver.Value) (driver.Rows, error) {
	if strings.Contains(s.q, "FOR UPDATE") {
		if s.d.locked != nil {
			return &scriptRows{6, append([]driver.Value(nil), s.d.locked...)}, nil
		}
		return &scriptRows{6, []driver.Value{int64(1), "request", "", "new", "on_hold", nil}}, nil
	}
	if s.q == approvalNoteSQL {
		return &scriptRows{3, s.d.approval}, nil
	}
	return nil, errors.New("この試験では読まない")
}

func (r *scriptRows) Columns() []string { return make([]string, r.cols) }
func (r *scriptRows) Close() error      { return nil }
func (r *scriptRows) Next(dst []driver.Value) error {
	if r.row == nil {
		return io.EOF
	}
	copy(dst, r.row)
	r.row = nil
	return nil
}

// 保留の解除期限は、保留のときだけ持てる。承認が保留から外れたら、期限も一緒に空にする。
func TestLeavingHoldClearsHoldUntil(t *testing.T) {
	str := func(v string) *string { return &v }
	flag := func(v bool) *bool { return &v }
	for _, c := range []struct {
		name string
		ch   Changes
		want bool
	}{
		{"承認する", Changes{ApprovalState: str("approved"), Hold: flag(false)}, true},
		{"保留のまま（同じ値を送る）", Changes{ApprovalState: str("on_hold"), Hold: flag(true), Status: str("done")}, false},
		{"状態だけ変える", Changes{Status: str("done")}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := &scriptDriver{}
			s := &Store{db: sql.OpenDB(d)}
			// 更新の文だけを見る（変更後の案件を読むところで止まる）。
			_, _, _, _ = s.UpdateCase(context.Background(), Filter{}, "app_one-1", c.ch)
			if len(d.execs) == 0 || !strings.HasPrefix(d.execs[0], "UPDATE cases SET ") {
				t.Fatalf("更新の文が流れていない: %q", d.execs)
			}
			if got := strings.Contains(d.execs[0], "hold_until = NULL"); got != c.want {
				t.Errorf("期限を空にしたか: %v（%v のはず）: %s", got, c.want, d.execs[0])
			}
		})
	}
}

// 承認の理由は、最後に承認が動いた行のもの。種別に連れて動いたのが最後なら、前の判断の理由は返さない。
func TestApprovalNoteIsLatest(t *testing.T) {
	if !strings.Contains(approvalNoteSQL, "event_type IN ('approval','approval_follow')") ||
		!strings.Contains(approvalNoteSQL, "ORDER BY id DESC LIMIT 1") {
		t.Errorf("連れて動いた行を見ていないか、最後の 1 行でない:\n%s", approvalNoteSQL)
	}
	for _, c := range []struct {
		name string
		row  []driver.Value
		want ApprovalNote
	}{
		{"人が選んだ", []driver.Value{"approval", "rejected", "理由"}, ApprovalNote{State: "rejected", Note: "理由"}},
		{"種別に連れて動いた", []driver.Value{"approval_follow", "pending", "種別を直した"}, ApprovalNote{}},
		{"一度も動いていない", nil, ApprovalNote{}},
	} {
		s := &Store{db: sql.OpenDB(&scriptDriver{approval: c.row})}
		if got, err := s.approvalNote(context.Background(), 1); err != nil || got != c.want {
			t.Errorf("%s: %+v %v", c.name, got, err)
		}
	}
}

// 画面に出ていた値がいまの値と違えば、返事も含めて 1 行も書かずに断る。
// 二度押しと、応答が切れたあとの押し直しは断らない。
func TestUpdateCaseExpected(t *testing.T) {
	str := func(v string) *string { return &v }
	no := false
	rules := &KindRules{NeedsApproval: func(k string) bool { return k == "request" }, Pending: "pending", Free: "not_required"}
	// 並びは id・種別・区分・状態・承認・担当
	row := func(kind, category, status, approval string, assignee driver.Value) []driver.Value {
		return []driver.Value{int64(1), kind, category, status, approval, assignee}
	}
	pending := row("request", "", "new", "pending", nil)
	for _, c := range []struct {
		name    string
		now     []driver.Value
		ch      Changes
		changed bool // 断るか
		writes  int  // 流れる文の数
	}{
		{"却下されたあとに承認を押した", row("request", "", "new", "rejected", nil),
			Changes{ApprovalState: str("approved"), Hold: &no, Expected: &Expected{ApprovalState: str("pending")}}, true, 0},
		{"状態と返事。状態がもう変わっている", row("bug", "", "done", "not_required", nil),
			Changes{Status: str("in_progress"), Terminal: &no, Reply: str("返事"), Expected: &Expected{Status: str("new")}}, true, 0},
		{"種別を付けるあいだに、別の種別が付いた", row("bug", "", "new", "not_required", nil),
			Changes{Kind: str("request"), KindRules: rules, Expected: &Expected{Kind: str("unsorted"), ApprovalState: str("not_required")}}, true, 0},
		{"種別を付けるあいだに、承認が動いた", row("budget", "", "new", "approved", nil),
			Changes{Kind: str("request"), KindRules: rules, Expected: &Expected{Kind: str("budget"), ApprovalState: str("pending")}}, true, 0},
		{"区分が付いていた", row("bug", "stock", "new", "not_required", nil),
			Changes{Category: str("sales"), Expected: &Expected{Category: str("")}}, true, 0},
		{"担当がもういる", row("bug", "", "new", "not_required", "u-1002"),
			Changes{Assignee: str("u-1001"), Expected: &Expected{Assignee: str("")}}, true, 0},

		{"変わっていない", pending, Changes{ApprovalState: str("approved"), Hold: &no, Expected: &Expected{ApprovalState: str("pending")}}, false, 2},
		{"担当なしのまま", pending, Changes{Assignee: str("u-1001"), Expected: &Expected{Assignee: str("")}}, false, 2},
		{"区分なしのまま", pending, Changes{Category: str("sales"), Expected: &Expected{Category: str("")}}, false, 2},
		// 1 回目で種別が変わり、承認も連れて動いている
		{"種別の二度押し", pending, Changes{Kind: str("request"), KindRules: rules,
			Expected: &Expected{Kind: str("unsorted"), ApprovalState: str("not_required")}}, false, 0},
		{"承認の二度押し", row("request", "", "new", "approved", nil),
			Changes{ApprovalState: str("approved"), Hold: &no, Expected: &Expected{ApprovalState: str("pending")}}, false, 0},
		{"担当の二度押し", row("bug", "", "new", "not_required", "u-1001"),
			Changes{Assignee: str("u-1001"), Expected: &Expected{Assignee: str("")}}, false, 0},
		{"確かめない（expected なし）", row("request", "", "new", "rejected", nil),
			Changes{ApprovalState: str("approved"), Hold: &no}, false, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := &scriptDriver{locked: c.now}
			s := &Store{db: sql.OpenDB(d)}
			// 通ったときは、変更後の案件を読むところで別のエラーになって止まる。
			_, _, _, err := s.UpdateCase(context.Background(), Filter{}, "app_one-1", c.ch)
			if errors.Is(err, ErrCaseChanged) != c.changed {
				t.Errorf("断ったか: %v（%v のはず）", err, c.changed)
			}
			if len(d.execs) != c.writes {
				t.Errorf("流れた文が違う: %q", d.execs)
			}
		})
	}
	if !(Changes{Expected: &Expected{Status: str("new")}}).Empty() {
		t.Error("expected だけの変更が「変更あり」になる")
	}
}

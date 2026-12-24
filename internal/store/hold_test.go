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

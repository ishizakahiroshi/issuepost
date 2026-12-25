package cleanup

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ishizakahiroshi/issuepost/internal/blobs"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

type row struct {
	store.ExpiredAttachment
	source string
	closed time.Time
}

type fakeLedger struct {
	rows     []row
	marked   map[uint64]string
	markFail map[uint64]bool
	started  []bool
	finished []store.CleanupCounts
	listFail bool
	removed  []store.RemovedAttachment // 人が消した添付（新しい順）
}

func (l *fakeLedger) RemovedAttachments(_ context.Context, limit int) ([]store.RemovedAttachment, error) {
	if len(l.removed) > limit {
		return l.removed[:limit], nil
	}
	return l.removed, nil
}

func (l *fakeLedger) ExpiredAttachments(_ context.Context, source string, before time.Time, after uint64, limit int) ([]store.ExpiredAttachment, error) {
	if l.listFail {
		return nil, errors.New("synthetic")
	}
	var out []store.ExpiredAttachment
	for _, r := range l.rows {
		if r.source == source && r.closed.Before(before) && l.marked[r.ID] == "" && r.ID > after && len(out) < limit {
			out = append(out, r.ExpiredAttachment)
		}
	}
	return out, nil
}

func (l *fakeLedger) MarkAttachmentDeleted(_ context.Context, id uint64, reason string) error {
	if l.markFail[id] {
		return errors.New("synthetic")
	}
	l.marked[id] = reason
	return nil
}

func (l *fakeLedger) StartCleanup(_ context.Context, dryRun bool) (uint64, error) {
	l.started = append(l.started, dryRun)
	return uint64(len(l.started)), nil
}

func (l *fakeLedger) FinishCleanup(ctx context.Context, _ uint64, n store.CleanupCounts) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.finished = append(l.finished, n)
	return nil
}

type fakeFiles struct {
	fail    map[string]error
	removed []string
	tried   int
	onTry   func()
}

func (f *fakeFiles) Remove(_ context.Context, ref string) error {
	f.tried++
	if f.onTry != nil {
		f.onTry()
	}
	if err := f.fail[ref]; err != nil {
		return err
	}
	f.removed = append(f.removed, ref)
	return nil
}

var now = time.Date(2030, 3, 1, 0, 0, 0, 0, time.UTC)

func at(id uint64, source, ref string, daysAgo int) row {
	return row{store.ExpiredAttachment{ID: id, Ref: ref, SizeBytes: 10}, source, now.AddDate(0, 0, -daysAgo)}
}

func newLedger(rows ...row) *fakeLedger {
	return &fakeLedger{rows: rows, marked: map[uint64]string{}, markFail: map[uint64]bool{}}
}

// 期限を過ぎたものだけを消し、期限を決めていないアプリの添付には触らない。
func TestRunRemovesOnlyExpired(t *testing.T) {
	l := newLedger(at(1, "app_one", "old", 32), at(2, "app_one", "young", 30), at(3, "app_two", "other", 400))
	f := &fakeFiles{}
	r, err := Run(context.Background(), l, f, []Rule{{"app_one", 31}, {"app_two", 0}, {"app_two", -5}}, now, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.removed) != 1 || f.removed[0] != "old" || l.marked[1] != store.DeletedExpired || len(l.marked) != 1 {
		t.Fatalf("消したものが違う: %v %v", f.removed, l.marked)
	}
	if r.Targeted != 1 || r.Deleted != 1 || r.Failed != 0 || r.BytesFreed != 10 || r.More {
		t.Errorf("数が違う: %+v", r)
	}
	if len(l.finished) != 1 || l.finished[0] != r.CleanupCounts {
		t.Errorf("記録が違う: %+v", l.finished)
	}
}

// 空実行は数えるだけ。
func TestDryRunTouchesNothing(t *testing.T) {
	l := newLedger(at(1, "app_one", "a", 40), at(2, "app_one", "b", 40))
	f := &fakeFiles{}
	r, err := Run(context.Background(), l, f, []Rule{{"app_one", 31}}, now, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.removed) != 0 || len(l.marked) != 0 {
		t.Fatalf("空実行で消した: %v %v", f.removed, l.marked)
	}
	if r.Targeted != 2 || r.TargetedBytes != 20 || r.Deleted != 0 || r.BytesFreed != 0 || !l.started[0] {
		t.Errorf("数が違う: %+v", r)
	}
}

// 置き場に無いものは理由を分けて印を付け、消せなかったものは印を付けずに次へ進む。
func TestMissingAndFailed(t *testing.T) {
	l := newLedger(at(1, "app_one", "gone", 40), at(2, "app_one", "stuck", 40), at(3, "app_one", "ok", 40), at(4, "app_one", "nomark", 40))
	l.markFail[4] = true
	f := &fakeFiles{fail: map[string]error{"gone": blobs.ErrNotFound, "stuck": errors.New("synthetic")}}
	r, err := Run(context.Background(), l, f, []Rule{{"app_one", 31}}, now, false)
	if err != nil {
		t.Fatal(err)
	}
	if l.marked[1] != store.DeletedMissing || l.marked[2] != "" || l.marked[3] != store.DeletedExpired {
		t.Fatalf("印が違う: %v", l.marked)
	}
	if r.Targeted != 4 || r.Deleted != 2 || r.Failed != 2 || r.BytesFreed != 10 {
		t.Errorf("数が違う: %+v", r)
	}
}

// 1 回の上限で止まり、続きは次の実行で拾う。
func TestCapPerRun(t *testing.T) {
	var rows []row
	for i := 1; i <= MaxPerRun+5; i++ {
		rows = append(rows, at(uint64(i), "app_one", "x", 40))
	}
	l := newLedger(rows...)
	r, err := Run(context.Background(), l, &fakeFiles{}, []Rule{{"app_one", 31}}, now, false)
	if err != nil || r.Deleted != MaxPerRun || !r.More {
		t.Fatalf("上限で止まっていない: %+v %v", r.CleanupCounts, err)
	}
	r, err = Run(context.Background(), l, &fakeFiles{}, []Rule{{"app_one", 31}}, now, false)
	if err != nil || r.Deleted != 5 || r.More {
		t.Fatalf("続きを拾っていない: %+v %v", r.CleanupCounts, err)
	}
}

// 途中で台帳が引けなくなったら、終わった記録を付けない。
func TestListFailureLeavesRunOpen(t *testing.T) {
	l := newLedger()
	l.listFail = true
	if _, err := Run(context.Background(), l, &fakeFiles{}, []Rule{{"app_one", 31}}, now, false); err == nil {
		t.Fatal("失敗が返っていない")
	}
	if len(l.started) != 1 || len(l.finished) != 0 {
		t.Errorf("記録が違う: %v %v", l.started, l.finished)
	}
}

func removedRefs(refs ...string) []store.RemovedAttachment {
	var out []store.RemovedAttachment
	for i, ref := range refs {
		out = append(out, store.RemovedAttachment{ID: uint64(100 + i), Ref: ref})
	}
	return out
}

// 人が消した扱いなのに置き場に残っている実体を消し直す。もう無いものは失敗に数えず、期限の数字にも印にも触らない。
// 期限を決めたアプリが無くても動く。
func TestLeftoversAreRemoved(t *testing.T) {
	l := newLedger()
	l.removed = removedRefs("left", "gone", "stuck")
	f := &fakeFiles{fail: map[string]error{"gone": blobs.ErrNotFound, "stuck": errors.New("synthetic")}}
	r, err := Run(context.Background(), l, f, nil, now, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.removed) != 1 || f.removed[0] != "left" {
		t.Fatalf("消したものが違う: %v", f.removed)
	}
	if r.LeftoverChecked != 3 || r.LeftoverRemoved != 1 || r.LeftoverFailed != 1 {
		t.Errorf("数が違う: %+v", r)
	}
	if r.CleanupCounts != (store.CleanupCounts{}) || len(l.finished) != 1 || l.finished[0] != r.CleanupCounts {
		t.Errorf("期限の数字に混ざった: %+v %+v", r, l.finished)
	}
	if len(l.marked) != 0 {
		t.Errorf("印を書き換えた: %v", l.marked)
	}
}

func TestLeftoversDryRun(t *testing.T) {
	l := newLedger()
	l.removed = removedRefs("a", "b")
	f := &fakeFiles{}
	r, err := Run(context.Background(), l, f, nil, now, true)
	if err != nil || f.tried != 0 || r.LeftoverChecked != 2 || r.LeftoverRemoved != 0 {
		t.Errorf("空実行で置き場に触ったか、数が違う: %+v tried=%d %v", r, f.tried, err)
	}
}

// 置き場が止まっていたら、続けて待たずにその回はやめる。間に届いたものがあれば数え直す。
func TestLeftoversStopWhenUnreachable(t *testing.T) {
	bad := errors.New("synthetic")
	l := newLedger()
	l.removed = removedRefs("x1", "x2", "gone", "x3", "x4", "x5", "never")
	f := &fakeFiles{fail: map[string]error{"x1": bad, "x2": bad, "gone": blobs.ErrNotFound, "x3": bad, "x4": bad, "x5": bad}}
	r, err := Run(context.Background(), l, f, nil, now, false)
	if err != nil || f.tried != 6 || r.LeftoverFailed != 5 || r.LeftoverRemoved != 0 {
		t.Errorf("続けて届かないのにやめていない: %+v tried=%d %v", r, f.tried, err)
	}
}

// 置き場がその 1 件だけを断ったなら、続いても先へ進む。いつも断られる数件が、古い取り残しをふさがない。
func TestLeftoversContinuePastRefused(t *testing.T) {
	no := fmt.Errorf("%w（423）", blobs.ErrRefused)
	l := newLedger()
	l.removed = removedRefs("x1", "x2", "x3", "x4", "old")
	f := &fakeFiles{fail: map[string]error{"x1": no, "x2": no, "x3": no, "x4": no}}
	r, err := Run(context.Background(), l, f, nil, now, false)
	if err != nil || f.tried != 5 || r.LeftoverFailed != 4 || r.LeftoverRemoved != 1 {
		t.Errorf("断られたところで止まっている: %+v tried=%d %v", r, f.tried, err)
	}
}

// 消し直しの途中で時間が切れても、済んだ期限の片づけの記録は残る。
func TestLeftoversTimeoutKeepsRecord(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := newLedger(at(1, "app_one", "old", 40))
	l.removed = removedRefs("a", "b")
	f := &fakeFiles{}
	f.onTry = func() {
		if f.tried == 2 { // 期限の 1 件のあと、消し直しの 1 件目
			cancel()
		}
	}
	r, err := Run(ctx, l, f, []Rule{{"app_one", 31}}, now, false)
	if err == nil {
		t.Error("時間切れが返っていない")
	}
	if len(l.finished) != 1 || l.finished[0].Deleted != 1 || r.Deleted != 1 || f.tried != 2 {
		t.Errorf("記録が違う: %+v %+v tried=%d", l.finished, r, f.tried)
	}
}

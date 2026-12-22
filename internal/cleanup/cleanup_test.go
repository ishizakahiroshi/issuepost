package cleanup

import (
	"context"
	"errors"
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

func (l *fakeLedger) FinishCleanup(_ context.Context, _ uint64, n store.CleanupCounts) error {
	l.finished = append(l.finished, n)
	return nil
}

type fakeFiles struct {
	fail    map[string]error
	removed []string
}

func (f *fakeFiles) Remove(_ context.Context, ref string) error {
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

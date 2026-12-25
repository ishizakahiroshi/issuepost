// Package cleanup は、終端になってから日数の過ぎた案件の添付の実体を消す（設計文書 §6）。
// 人が消した扱いになっているのに、置き場に残った実体も消し直す。
//
// **行は消さない。**消えた日時と理由を残し、一覧では「期限切れで削除済み」と見せる。
// 日数はアプリごとの設定（[[scopes]] attachment_days_after_close）で、引数では変えられない。
// 引数で変えられると、何日残す決まりなのかが実行の履歴にしか残らない。
package cleanup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ishizakahiroshi/issuepost/internal/blobs"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// MaxPerRun は 1 回の実行で見る件数の上限。続きは次の実行で拾う。
const MaxPerRun = 2000

const pageSize = 100

// maxLeftoverFailures は、消し直しをその回はやめるまでの、続けて届かなかった数。置き場が止まっていると
// 1 件ごとに待ち時間いっぱいまで待つので、残りは次の実行へ回す。
const maxLeftoverFailures = 3

// Rule は 1 つのアプリの期限。
type Rule struct {
	Source string
	Days   int
}

// Ledger は台帳の側の口。
type Ledger interface {
	ExpiredAttachments(ctx context.Context, source string, before time.Time, after uint64, limit int) ([]store.ExpiredAttachment, error)
	MarkAttachmentDeleted(ctx context.Context, id uint64, reason string) error
	StartCleanup(ctx context.Context, dryRun bool) (uint64, error)
	FinishCleanup(ctx context.Context, id uint64, n store.CleanupCounts) error
	RemovedAttachments(ctx context.Context, limit int) ([]store.RemovedAttachment, error)
}

// Files は置き場の側の口。
type Files interface {
	Remove(ctx context.Context, ref string) error
}

// Result は実行の結果。
type Result struct {
	store.CleanupCounts
	// TargetedBytes は対象の大きさの合計。空実行で見積もるのに使う。
	TargetedBytes uint64
	// More は、上限に当たって次の実行へ回したものがあること。
	More bool

	// 下の 3 つは、人が消した添付の消し直し。**期限の数字（CleanupCounts）には混ぜない。**
	LeftoverChecked int // 消し直しの対象にした件数。空実行でも同じ意味
	LeftoverRemoved int // 実体が残っていて、消えた件数。空実行では 0
	LeftoverFailed  int // 消せなかった件数。もう無かったものは数えない
}

// Run は期限の来た添付を消す。dryRun なら数えるだけで、置き場にも印にも触らない。
//
// 1 件の失敗では止まらない。消せなかった件は印を付けず、次の実行でまた対象になる。
func Run(ctx context.Context, l Ledger, f Files, rules []Rule, now time.Time, dryRun bool) (Result, error) {
	var r Result
	runID, err := l.StartCleanup(ctx, dryRun)
	if err != nil {
		return r, err
	}
	for _, rule := range rules {
		if rule.Days <= 0 {
			continue // 0 は「期限で消さない」。負の値で全部が対象になる道も塞ぐ
		}
		if err := runRule(ctx, l, f, rule, now, dryRun, &r); err != nil {
			// finished_at を空のまま残す。最後まで終わらなかったことが記録で分かる。
			return r, err
		}
	}
	if err := l.FinishCleanup(ctx, runID, r.CleanupCounts); err != nil {
		return r, err
	}
	// 期限の記録を書き終えてから行う。消し直しの失敗や時間切れで、済んだ片づけが「途中で落ちた」形にならない。
	err = removeLeftovers(ctx, l, f, dryRun, &r)
	return r, err
}

// removeLeftovers は、人が消した添付の実体が置き場に残っていれば消す。
//
// いまの受け口は、消せなかった添付に印を付けない。残っていることがあるのは、置き場へ届かなくても印を付けていた
// 前の版で消した分と、置き場が「受け付けた」とだけ答えて、あとで消さなかった分。どれが残っているかは台帳では
// 分からないので、毎回新しい順に MaxPerRun 件まで消しに行く（ほとんどは「もう無い」で終わる）。印・理由・日時は変えない。
func removeLeftovers(ctx context.Context, l Ledger, f Files, dryRun bool, r *Result) error {
	list, err := l.RemovedAttachments(ctx, MaxPerRun)
	if err != nil {
		return err
	}
	r.LeftoverChecked = len(list)
	if dryRun {
		return nil
	}
	streak := 0
	for _, a := range list {
		if ctx.Err() != nil {
			return fmt.Errorf("cleanup: 時間切れで、人が消した添付の消し直しを止めた")
		}
		switch err := f.Remove(ctx, a.Ref); {
		case err == nil:
			r.LeftoverRemoved++
			streak = 0
		case errors.Is(err, blobs.ErrNotFound):
			streak = 0
		case errors.Is(err, blobs.ErrRefused):
			// 置き場は動いている。ここでやめると、いつも断られる数件より古いものに毎回届かない。
			r.LeftoverFailed++
			streak = 0
		default:
			r.LeftoverFailed++
			if streak++; streak >= maxLeftoverFailures {
				return nil
			}
		}
	}
	return nil
}

func runRule(ctx context.Context, l Ledger, f Files, rule Rule, now time.Time, dryRun bool, r *Result) error {
	before := now.UTC().AddDate(0, 0, -rule.Days)
	var after uint64
	for {
		limit := MaxPerRun - r.Targeted
		if limit <= 0 {
			r.More = true
			return nil
		}
		if limit > pageSize {
			limit = pageSize
		}
		page, err := l.ExpiredAttachments(ctx, rule.Source, before, after, limit)
		if err != nil {
			return err
		}
		for _, a := range page {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("cleanup: 時間切れで止めた")
			}
			after = a.ID
			r.Targeted++
			r.TargetedBytes += a.SizeBytes
			if dryRun {
				continue
			}
			reason := store.DeletedExpired
			if err := f.Remove(ctx, a.Ref); err != nil {
				if !errors.Is(err, blobs.ErrNotFound) {
					r.Failed++
					continue
				}
				// 置き場に元から無い。印を付けないと、次の実行でまた同じ行を見に行く。
				reason = store.DeletedMissing
			}
			if err := l.MarkAttachmentDeleted(ctx, a.ID, reason); err != nil {
				r.Failed++
				continue
			}
			r.Deleted++
			if reason == store.DeletedExpired {
				r.BytesFreed += a.SizeBytes
			}
		}
		if len(page) < limit {
			return nil
		}
	}
}

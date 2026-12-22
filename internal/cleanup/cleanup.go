// Package cleanup は、終端になってから日数の過ぎた案件の添付の実体を消す（設計文書 §6）。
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
	return r, nil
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

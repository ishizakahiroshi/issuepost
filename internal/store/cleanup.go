// 定期の片づけが見る添付の抽出と、定期実行の記録（設計文書 §6）。
package store

import (
	"context"
	"fmt"
	"time"
)

// ExpiredAttachment は期限の来た添付 1 件。
type ExpiredAttachment struct {
	ID        uint64
	Ref       string
	SizeBytes uint64
}

// 起点は closed_at（案件が終端になった日時）。やり直しで空に戻った案件は対象に入らない。
const expiredAttachmentsSQL = `
SELECT a.id, a.ref, a.size_bytes
  FROM case_attachments a
  JOIN cases c ON c.id = a.case_id
 WHERE c.source = ? AND c.closed_at IS NOT NULL AND c.closed_at < ?
   AND a.deleted_at IS NULL AND a.id > ?
 ORDER BY a.id LIMIT ?`

// ExpiredAttachments は、source の案件のうち before より前に終端になったものの、
// 実体がまだ在る添付を id の順に返す。続きは最後の ID を after に渡す。
func (s *Store) ExpiredAttachments(ctx context.Context, source string, before time.Time, after uint64, limit int) ([]ExpiredAttachment, error) {
	rows, err := s.db.QueryContext(ctx, expiredAttachmentsSQL, source, before.UTC(), after, limit)
	if err != nil {
		return nil, fmt.Errorf("store: 期限の来た添付を引けない")
	}
	defer func() { _ = rows.Close() }()

	var out []ExpiredAttachment
	for rows.Next() {
		var a ExpiredAttachment
		if err := rows.Scan(&a.ID, &a.Ref, &a.SizeBytes); err != nil {
			return nil, fmt.Errorf("store: 期限の来た添付を読めない")
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 期限の来た添付を読み切れない")
	}
	return out, nil
}

// RemovedAttachment は人が消した添付 1 件。
type RemovedAttachment struct {
	ID  uint64
	Ref string
}

// 消した日時の新しい順。1 回で見る件数に上限があるので、古い案件の添付を今日消した分も入るようにする。
//
// **同じ実体を指す、まだ在る添付が 1 つでもあれば外す。**置き場の名前に乱数が入る前の行は、同じ案件に同じ
// ファイルを 2 回付けると同じ ref になる。外さないと、残してある添付の実体を消してしまう。
const removedAttachmentsSQL = `
SELECT a.id, a.ref
  FROM case_attachments a
 WHERE a.deleted_reason = '` + DeletedByUser + `'
   AND NOT EXISTS (SELECT 1 FROM case_attachments o WHERE o.ref = a.ref AND o.deleted_at IS NULL)
 ORDER BY a.deleted_at DESC, a.id DESC LIMIT ?`

// RemovedAttachments は、人が消した添付を新しい順に limit 件まで返す。
//
// 実体が残っているかは台帳では分からない（消したときに置き場へ届かなくても、記録は進めてある）。
// 呼ぶ側がもう一度消しに行って確かめる。
func (s *Store) RemovedAttachments(ctx context.Context, limit int) ([]RemovedAttachment, error) {
	rows, err := s.db.QueryContext(ctx, removedAttachmentsSQL, limit)
	if err != nil {
		return nil, fmt.Errorf("store: 人が消した添付を引けない")
	}
	defer func() { _ = rows.Close() }()

	var out []RemovedAttachment
	for rows.Next() {
		var a RemovedAttachment
		if err := rows.Scan(&a.ID, &a.Ref); err != nil {
			return nil, fmt.Errorf("store: 人が消した添付を読めない")
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 人が消した添付を読み切れない")
	}
	return out, nil
}

// CleanupCounts は 1 回の実行の数。空実行と本実行で、同じ名前の数字は同じ意味。
type CleanupCounts struct {
	Targeted   int    // 対象と判定した件数
	Deleted    int    // 実際に消えた件数。空実行では 0
	Failed     int    // 消せなかった件数
	BytesFreed uint64 // 空いた大きさ。空実行では 0
}

// StartCleanup は実行の記録を始める。落ちたときは finished_at が空のまま残る。
func (s *Store) StartCleanup(ctx context.Context, dryRun bool) (uint64, error) {
	res, err := s.db.ExecContext(ctx,
		"INSERT INTO cleanup_runs (started_at, dry_run) VALUES (UTC_TIMESTAMP(), ?)", dryRun)
	if err != nil {
		return 0, fmt.Errorf("store: 定期実行の記録を始められない")
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("store: 定期実行の記録の id を読めない")
	}
	return uint64(id), nil
}

// FinishCleanup は実行の結果を残す。
func (s *Store) FinishCleanup(ctx context.Context, id uint64, n CleanupCounts) error {
	if _, err := s.db.ExecContext(ctx, `
UPDATE cleanup_runs SET finished_at = UTC_TIMESTAMP(), targeted = ?, deleted = ?, failed = ?, bytes_freed = ?
 WHERE id = ?`, n.Targeted, n.Deleted, n.Failed, n.BytesFreed, id); err != nil {
		return fmt.Errorf("store: 定期実行の結果を残せない")
	}
	return nil
}

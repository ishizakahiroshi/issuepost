// 1 件の詳細にだけ付けるもの。返事・添付・承認の理由・知らせを送れなかった数。
//
// 一覧には付けない。一覧が欲しいのは「どれを開くか」を決める材料で、
// 返事や添付まで並べると、1 回の応答が案件の数だけ膨らむ。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Reply は案件に付いた返事 1 件。
type Reply struct {
	Body      string
	AuthorRef string
	RepliedAt time.Time
}

// Extras は 1 件の詳細に付けるもの。
type Extras struct {
	Replies     []Reply
	Attachments []Attachment
	// NotifyFailed は、知らせを送れなかったまま、まだ届いていない数（受入条件 24）。
	NotifyFailed int
	// RoomFailed は、運営側の部屋への知らせ（new_case）を送れなかった数。**運営側にだけ見せる。**
	RoomFailed int
	// Approval は、人が最後に承認を選んだときの理由。無ければ中身が空。
	Approval ApprovalNote
}

// ApprovalNote は承認を選んだときの理由と、そのとき選んだ承認。
//
// 案件の行とは別に引くので、State が案件のいまの承認と同じときだけ、いまの承認の理由として使える。
type ApprovalNote struct {
	State string
	Note  string
}

// 承認がいちばん最後に動いた 1 行。種別に連れて動いた行（approval_follow）も入れて引く。
// 外すと、種別を付け直して承認待ちに戻った案件に、前の判断の理由が残って見える。
const approvalNoteSQL = `
SELECT event_type, to_value, note FROM case_events
 WHERE case_id = ? AND event_type IN ('` + EventApproval + `','` + eventApprovalFollow + `')
 ORDER BY id DESC LIMIT 1`

// approvalNote は、いまの承認になったときの理由を引く。種別に連れて動いたのが最後なら、理由は無い。
func (s *Store) approvalNote(ctx context.Context, caseID uint64) (ApprovalNote, error) {
	var (
		event string
		out   ApprovalNote
	)
	err := s.db.QueryRowContext(ctx, approvalNoteSQL, caseID).Scan(&event, &out.State, &out.Note)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ApprovalNote{}, nil
	case err != nil:
		return ApprovalNote{}, fmt.Errorf("store: 承認の理由を引けない")
	case event != EventApproval:
		return ApprovalNote{}, nil
	}
	return out, nil
}

const caseRepliesSQL = `
SELECT body, author_ref, replied_at FROM case_replies WHERE case_id = ? ORDER BY replied_at, id`

// 消えた添付も返す。**行は残し、消えた理由と日時を見せる**（設計文書 §6「印を読む側」）。
const caseAttachmentsSQL = `
SELECT id, ref, filename, mime, size_bytes, sha256, deleted_at, deleted_reason
  FROM case_attachments WHERE case_id = ? ORDER BY id`

// notifyFailedSQL は「送れなかったまま、まだ届いていない」知らせの数を数える。
//
// 数えるのは、結果が ok と skipped_disabled と skipped_repeat 以外の行のうち、**同じ出来事
// （trigger_type と trigger_id）を同じ宛先（person_ref）へ ok で届けた行が、それより後に無い**もの。
//   - 中継で no_route になり、本人の登録へ回って ok で届いた人は数えない（後に ok がある）
//   - 同じ出来事で、ほかの人に届いたかどうかは関係しない（宛先ごとに見る）
//   - 後から送り直して届けば、その出来事のその宛先は数えなくなる
//   - 送る前に捨てた行（宛先の無い not_attempted）は、同じ出来事を後で誰かへ送っていれば数えない。
//     届いたかどうかは、その人の行が持つ
//
// 1 つ目が報告した側への知らせ、2 つ目が運営側の部屋への知らせ（new_case）。部屋の失敗は報告した人に
// 関係が無いので、混ぜない。承認できる人へのお願い（approval_request）は、どちらにも数えない。
//
// 「後」は行の id で比べる。attempted_at は秒までなので、同じ回に入れた行の前後が付かない。
// trigger_id と person_ref は NULL があるので、<=>（NULL どうしも等しい）で比べる。
const notifyFailedSQL = `
SELECT COUNT(CASE WHEN d.trigger_type <> 'new_case' THEN 1 END),
       COUNT(CASE WHEN d.trigger_type = 'new_case' THEN 1 END)
  FROM notify_deliveries d
 WHERE d.case_id = ?
   AND d.result NOT IN ('ok', 'skipped_disabled', 'skipped_repeat')
   AND d.trigger_type <> 'approval_request'
   AND NOT EXISTS (
     SELECT 1 FROM notify_deliveries o
      WHERE o.case_id = d.case_id
        AND o.trigger_type = d.trigger_type
        AND o.trigger_id <=> d.trigger_id
        AND o.id > d.id
        AND ((o.result = 'ok' AND o.person_ref <=> d.person_ref)
          OR (d.person_ref IS NULL AND d.result = 'not_attempted' AND o.person_ref IS NOT NULL)))`

// CaseExtras は 1 件の詳細に付けるものを引く。caseID は範囲を確かめて引いた案件のもの。
func (s *Store) CaseExtras(ctx context.Context, caseID uint64) (Extras, error) {
	out := Extras{Replies: []Reply{}, Attachments: []Attachment{}}

	rows, err := s.db.QueryContext(ctx, caseRepliesSQL, caseID)
	if err != nil {
		return Extras{}, fmt.Errorf("store: 返事を引けない")
	}
	for rows.Next() {
		var r Reply
		if err := rows.Scan(&r.Body, &r.AuthorRef, &r.RepliedAt); err != nil {
			_ = rows.Close()
			return Extras{}, fmt.Errorf("store: 返事を読めない")
		}
		out.Replies = append(out.Replies, r)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return Extras{}, fmt.Errorf("store: 返事を読み切れない")
	}

	rows, err = s.db.QueryContext(ctx, caseAttachmentsSQL, caseID)
	if err != nil {
		return Extras{}, fmt.Errorf("store: 添付を引けない")
	}
	for rows.Next() {
		var (
			a       Attachment
			deleted sql.NullTime
			reason  sql.NullString
		)
		if err := rows.Scan(&a.ID, &a.Ref, &a.Filename, &a.Mime, &a.SizeBytes, &a.SHA256, &deleted, &reason); err != nil {
			_ = rows.Close()
			return Extras{}, fmt.Errorf("store: 添付を読めない")
		}
		a.Deleted = deleted.Valid
		a.DeletedAt = timePtr(deleted)
		a.Reason = reason.String
		out.Attachments = append(out.Attachments, a)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return Extras{}, fmt.Errorf("store: 添付を読み切れない")
	}

	if err := s.db.QueryRowContext(ctx, notifyFailedSQL, caseID).Scan(&out.NotifyFailed, &out.RoomFailed); err != nil {
		return Extras{}, fmt.Errorf("store: 知らせの結果を数えられない")
	}
	if out.Approval, err = s.approvalNote(ctx, caseID); err != nil {
		return Extras{}, err
	}
	return out, nil
}

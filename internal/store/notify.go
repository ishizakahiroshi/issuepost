// 知らせのための読み書き。誰に送るかを決める材料と、送った結果（設計文書 §8）。
//
// **台帳に保存できたことと、相手に届いたことを分ける。**送った結果は宛先 1 人につき
// 1 行、追記だけで notify_deliveries に残す。返事が報告した人へ届いたら、
// case_replies.delivered_at を入れる。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Notice は知らせを組み立てるのに要る、案件の最小限の中身。
//
// **本文は持たない。**知らせに本文を載せないと決めてある（チャットのほうが、
// 台帳より見える人が広いことがある）ので、そもそも引かない。
type Notice struct {
	Number      string
	Source      string
	TenantRef   string
	Title       string
	ReporterRef string   // 検知した異常では空
	People      []string // 「同じです」を押した人
	Origin      string   // human / detected
	Kind        string
	Environment string // 発生した環境（空のこともある）
	ScreenID    string // 発生した画面（空のこともある）
	Status      string // いまの状態（送り直すときに載せる）
	Fingerprint string // 検知した異常の指紋（人の報告では空）
}

const noticeSQL = `
SELECT number, source, tenant_ref, title, COALESCE(reporter_ref, ''), origin, kind, environment, screen_id, status,
       COALESCE(fingerprint, '')
FROM cases WHERE id = ?`

const noticePeopleSQL = `
SELECT reporter_ref FROM case_people WHERE case_id = ? ORDER BY id`

// CaseForNotice は知らせを組み立てる材料を引く。
func (s *Store) CaseForNotice(ctx context.Context, caseID uint64) (Notice, bool, error) {
	var n Notice
	err := s.db.QueryRowContext(ctx, noticeSQL, caseID).
		Scan(&n.Number, &n.Source, &n.TenantRef, &n.Title, &n.ReporterRef, &n.Origin, &n.Kind, &n.Environment, &n.ScreenID, &n.Status, &n.Fingerprint)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return Notice{}, false, nil
	case err != nil:
		return Notice{}, false, fmt.Errorf("store: 知らせの材料を引けない")
	}

	rows, err := s.db.QueryContext(ctx, noticePeopleSQL, caseID)
	if err != nil {
		return Notice{}, false, fmt.Errorf("store: 同じことに当たった人を引けない")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return Notice{}, false, fmt.Errorf("store: 同じことに当たった人を読めない")
		}
		n.People = append(n.People, p)
	}
	if err := rows.Err(); err != nil {
		return Notice{}, false, fmt.Errorf("store: 同じことに当たった人を読み切れない")
	}
	return n, true, nil
}

// Delivery は知らせを送った結果 1 行。宛先 1 人につき 1 行。
type Delivery struct {
	CaseID    uint64
	Trigger   string // status / approval / assignee / reply / new_case / approval_request
	TriggerID uint64 // case_events か case_replies の行。new_case は 0（NULL で入る）
	PersonRef string // 運営側の部屋あては空（NULL で入る）
	Route     string // relay / endpoint / operator_room
	Result    string // ok / skipped_disabled / no_route / http_error / bad_response / timeout / network / not_allowed / not_attempted / skipped_repeat
}

// ResultSkippedRepeat は、同じ異常を既に知らせてあるので部屋へ送らなかった印（Delivery.Result）。
const ResultSkippedRepeat = "skipped_repeat"

// roomKnowsAnomalySQL は、同じ異常の終わっていない案件が、部屋へ知らせてあるかを見る。
//
// 省いた行（skipped_repeat）も「知らせてある」に数える。最初の 1 件だけを終わらせても、
// 残りの案件が続いているあいだは、また知らせ始めないようにするため。
const roomKnowsAnomalySQL = `
SELECT EXISTS (
  SELECT 1 FROM cases c
    JOIN cases o ON o.source = c.source AND o.fingerprint = c.fingerprint
                AND o.tenant_ref = c.tenant_ref AND o.environment = c.environment
                AND o.id <> c.id AND o.closed_at IS NULL
    JOIN notify_deliveries d ON d.case_id = o.id AND d.trigger_type = 'new_case'
                            AND d.result IN ('ok', 'skipped_repeat')
   WHERE c.id = ?)`

// RoomKnowsAnomaly は、この案件と同じ異常（アプリ・顧客・環境・指紋が同じ）を、
// 終わっていない別の案件で、もう運営側の部屋へ知らせてあるかを返す。人の報告では必ず false。
func (s *Store) RoomKnowsAnomaly(ctx context.Context, caseID uint64) (bool, error) {
	var known bool
	if err := s.db.QueryRowContext(ctx, roomKnowsAnomalySQL, caseID).Scan(&known); err != nil {
		return false, fmt.Errorf("store: 同じ異常の知らせを引けない")
	}
	return known, nil
}

// RecordDeliveries は送った結果をまとめて残す。追記だけ。
func (s *Store) RecordDeliveries(ctx context.Context, rows []Delivery) error {
	if len(rows) == 0 {
		return nil
	}
	q, args := deliveriesInsert(rows)
	if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("store: 知らせの結果を残せない")
	}
	return nil
}

// deliveriesInsert は複数行の INSERT を組み立てる。
func deliveriesInsert(rows []Delivery) (string, []any) {
	var b strings.Builder
	b.WriteString("INSERT INTO notify_deliveries" +
		" (case_id, trigger_type, trigger_id, person_ref, route, result, attempted_at) VALUES ")
	args := make([]any, 0, len(rows)*6)
	for i, r := range rows {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString("(?,?,?,?,?,?,UTC_TIMESTAMP())")
		args = append(args, r.CaseID, r.Trigger, nullIfZero(r.TriggerID), nullIfEmpty(r.PersonRef), r.Route, r.Result)
	}
	return b.String(), args
}

const markReplyDeliveredSQL = `
UPDATE case_replies SET delivered_at = UTC_TIMESTAMP() WHERE id = ? AND delivered_at IS NULL`

// MarkReplyDelivered は、返事が報告した人へ届いたことを残す。
// 既に入っていれば触らない（最初に届いた日時のまま）。
func (s *Store) MarkReplyDelivered(ctx context.Context, replyID uint64) error {
	if _, err := s.db.ExecContext(ctx, markReplyDeliveredSQL, replyID); err != nil {
		return fmt.Errorf("store: 返事が届いたことを残せない")
	}
	return nil
}

func nullIfZero(v uint64) any {
	if v == 0 {
		return nil
	}
	return v
}

// 案件ごとの、人あての知らせの結果。運営側の画面に出す。
const (
	NotifySent         = "sent"          // 全員に届いた（受け取らない設定の人は除く）
	NotifyFailed       = "failed"        // 送信を試行して届いていない人がいる
	NotifyNotAttempted = "not_attempted" // 送信前の処理待ち溢れ等で未試行がある
	NotifyOff          = "off"           // 全員が受け取らない設定
)

// NotifyState は案件 1 件の、人あての知らせの結果と、最後に送った日時。
type NotifyState struct {
	State string
	At    time.Time
}

// notifyStatesSQL は、人ごとの最新の 1 行と、後の送信で上書きされていない未試行行を引く。
//
// 同じ人に後の知らせが届いていれば、前の失敗は数えない（知らせには案件を開く先が載るので、
// 1 通届けばいまの状態まで読める）。運営側の部屋あて（new_case）と、承認できる人への
// お願い（approval_request）は含めない。ここで見せるのは、報告した側に届いたかどうかなので、
// 混ぜると、報告した人へ一度も知らせていない案件が「送信済み」に見える。
const notifyStatesSQL = `
SELECT d.case_id, d.result, d.attempted_at FROM notify_deliveries d
 WHERE d.case_id IN (%s) AND d.trigger_type <> 'approval_request'
   AND (
     (d.person_ref IS NOT NULL
      AND NOT EXISTS (
        SELECT 1 FROM notify_deliveries o
         WHERE o.case_id = d.case_id AND o.person_ref = d.person_ref AND o.id > d.id
           AND o.trigger_type <> 'approval_request'))
     OR
     (d.person_ref IS NULL AND d.result = 'not_attempted' AND d.trigger_type <> 'new_case'
      AND NOT EXISTS (
        SELECT 1 FROM notify_deliveries o
         WHERE o.case_id = d.case_id AND o.person_ref IS NOT NULL AND o.id > d.id
           AND o.trigger_type <> 'approval_request'))
   )`

// NotifyStates は案件ごとの知らせの結果を返す。一度も知らせていない案件は入らない。
func (s *Store) NotifyStates(ctx context.Context, ids []uint64) (map[uint64]NotifyState, error) {
	out := map[uint64]NotifyState{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(notifyStatesSQL, placeholders(len(ids))), args...)
	if err != nil {
		return nil, fmt.Errorf("store: 知らせの結果を引けない")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id     uint64
			result string
			at     time.Time
		)
		if err := rows.Scan(&id, &result, &at); err != nil {
			return nil, fmt.Errorf("store: 知らせの結果を読めない")
		}
		out[id] = out[id].with(result, at)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 知らせの結果を読み切れない")
	}
	return out, nil
}

// approvalNotifySQL は、承認できる人へのお願いの結果を、人ごとの最新の 1 行で引く。
// 宛先の無い行（送る前に捨てた分）は、後にお願いを送っていれば数えない。
const approvalNotifySQL = `
SELECT d.result, d.attempted_at FROM notify_deliveries d
 WHERE d.case_id = ? AND d.trigger_type = 'approval_request'
   AND NOT EXISTS (
     SELECT 1 FROM notify_deliveries o
      WHERE o.case_id = d.case_id AND o.trigger_type = d.trigger_type AND o.id > d.id
        AND (d.person_ref IS NULL OR o.person_ref = d.person_ref))`

// ApprovalNotifyState は承認のお願いの結果を返す。一度もお願いしていなければ State が空。
func (s *Store) ApprovalNotifyState(ctx context.Context, caseID uint64) (NotifyState, error) {
	var out NotifyState
	rows, err := s.db.QueryContext(ctx, approvalNotifySQL, caseID)
	if err != nil {
		return NotifyState{}, fmt.Errorf("store: お願いの結果を引けない")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			result string
			at     time.Time
		)
		if err := rows.Scan(&result, &at); err != nil {
			return NotifyState{}, fmt.Errorf("store: お願いの結果を読めない")
		}
		out = out.with(result, at)
	}
	if err := rows.Err(); err != nil {
		return NotifyState{}, fmt.Errorf("store: お願いの結果を読み切れない")
	}
	return out, nil
}

// with は 1 件ぶんの結果を足す。試行済み失敗と未試行を区別する。
func (n NotifyState) with(result string, at time.Time) NotifyState {
	state := NotifyFailed
	switch result {
	case "ok":
		state = NotifySent
	case "skipped_disabled":
		state = NotifyOff
	case "not_attempted":
		state = NotifyNotAttempted
	}
	rank := map[string]int{"": 0, NotifyOff: 1, NotifySent: 2, NotifyNotAttempted: 3, NotifyFailed: 4}
	if rank[state] > rank[n.State] {
		n.State = state
	}
	if at.After(n.At) {
		n.At = at
	}
	return n
}

// LastNotice は、その案件で最後に、報告した側の人へ知らせた出来事。送り直すのに使う。
// 送る前に捨てたもの（宛先の無い not_attempted の行）も入る。
// 承認のお願いは数えない（挟まると、届かなかった返事を送り直せなくなる）。
type LastNotice struct {
	Trigger   string
	TriggerID uint64
	// Text は返事の本文か、変更の理由。
	Text string
}

const lastNoticeSQL = `
SELECT d.trigger_type, COALESCE(d.trigger_id, 0),
       COALESCE(
         CASE WHEN d.trigger_type = 'reply'
              THEN (SELECT r.body FROM case_replies r WHERE r.id = d.trigger_id AND r.case_id = d.case_id)
              ELSE (SELECT e.note FROM case_events e WHERE e.id = d.trigger_id AND e.case_id = d.case_id)
         END, '')
  FROM notify_deliveries d
 WHERE d.case_id = ? AND d.trigger_type <> 'approval_request'
   AND (d.person_ref IS NOT NULL OR (d.result = 'not_attempted' AND d.trigger_type <> 'new_case'))
 ORDER BY d.id DESC LIMIT 1`

// LastNotice は最後に人へ知らせた出来事を引く。無ければ found=false。
func (s *Store) LastNotice(ctx context.Context, caseID uint64) (LastNotice, bool, error) {
	var n LastNotice
	err := s.db.QueryRowContext(ctx, lastNoticeSQL, caseID).Scan(&n.Trigger, &n.TriggerID, &n.Text)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return LastNotice{}, false, nil
	case err != nil:
		return LastNotice{}, false, fmt.Errorf("store: 最後の知らせを引けない")
	}
	return n, true, nil
}

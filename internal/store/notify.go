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
}

const noticeSQL = `
SELECT number, source, tenant_ref, title, COALESCE(reporter_ref, ''), origin, kind, environment, screen_id
FROM cases WHERE id = ?`

const noticePeopleSQL = `
SELECT reporter_ref FROM case_people WHERE case_id = ? ORDER BY id`

// CaseForNotice は知らせを組み立てる材料を引く。
func (s *Store) CaseForNotice(ctx context.Context, caseID uint64) (Notice, bool, error) {
	var n Notice
	err := s.db.QueryRowContext(ctx, noticeSQL, caseID).
		Scan(&n.Number, &n.Source, &n.TenantRef, &n.Title, &n.ReporterRef, &n.Origin, &n.Kind, &n.Environment, &n.ScreenID)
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
	Trigger   string // status / approval / assignee / reply / new_case
	TriggerID uint64 // case_events か case_replies の行。new_case は 0（NULL で入る）
	PersonRef string // 運営側の部屋あては空（NULL で入る）
	Route     string // relay / endpoint / operator_room
	Result    string // ok / skipped_disabled / no_route / http_error / bad_response / timeout / network / not_allowed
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

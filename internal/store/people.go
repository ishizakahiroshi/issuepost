// 人ごとの行。既読（case_reads）と、受け取りの設定（notify_prefs・notify_endpoints）。
//
// **利用者の表ではない**（設計文書 §1）。鍵はアプリが持つただの文字列で、持つのは
// 台帳自身が要るもの（どこまで見たか・受け取るか・どこへ届けるか）だけ。
// 氏名・所属・権限は写さない。
//
// 受け取りの設定の鍵は (tenant_ref, person_ref)。同じ識別子が顧客をまたいで
// 別の人を指すことがあるため。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const markReadSQL = `
INSERT INTO case_reads (case_id, viewer_ref, seen_at) VALUES (?, ?, UTC_TIMESTAMP())
  ON DUPLICATE KEY UPDATE seen_at = UTC_TIMESTAMP()`

// MarkRead は、その人がその案件を見た日時を残す。範囲の外・番号が無いときは found=false。
func (s *Store) MarkRead(ctx context.Context, f Filter, number, viewer string) (bool, error) {
	caseID, found, err := caseIDFor(ctx, s.db, f, number)
	if err != nil || !found {
		return found, err
	}
	if _, err := s.db.ExecContext(ctx, markReadSQL, caseID, viewer); err != nil {
		return true, fmt.Errorf("store: 見た記録を残せない")
	}
	return true, nil
}

// InvolvedCases は、ids のうち、その人が「同じです」を押した（case_people にいる）案件を返す。
//
// 報告した本人かどうかは案件の行で分かるので、ここでは見ない。
// 「関わった人だけ」の範囲（involved_only）で、詳細を見せてよいかを決めるのに使う。
func (s *Store) InvolvedCases(ctx context.Context, person string, ids []uint64) (map[uint64]bool, error) {
	out := make(map[uint64]bool, len(ids))
	if person == "" || len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, person)
	for _, id := range ids {
		args = append(args, id)
	}
	q := "SELECT case_id FROM case_people WHERE reporter_ref = ? AND case_id IN (" + placeholders(len(ids)) + ")"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: 関わった案件を引けない")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id uint64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: 関わった案件を読めない")
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 関わった案件を読み切れない")
	}
	return out, nil
}

// unreadSQL は、その人の未読の案件を引く。%[1]s に範囲の条件が入る（2 回）。
//
// 対象は、その人が報告した案件と「同じです」を押した案件。
// **自分の操作では未読にしない**ので、比べる相手は cases.updated_at ではなく、
// case_events と case_replies のうち**自分以外が起こした最新の行**の日時（設計文書 §1）。
// 読んだ記録が無ければ、自分以外の行が 1 つでもあれば未読。
//
// **種別・区分の付け直しと、それに連れて動いた承認は数えない。**受け取った側の整理で、
// 対応は進んでいない。数えると、種別を付けただけで報告した人の全員に未読が付く。
//
// **「同じです」を押した人は、押した後の動きだけを数える**（x.since）。案件を入れたときの状態と承認の行は
// 報告した人の名前で残るので、数えると、押しただけで自分に未読が付く。報告した本人が押していても、
// 報告した人としてだけ数える（両方から出すと、同じ案件が 2 行になる）。
//
// GREATEST は引数に NULL があると NULL を返すので、両方を COALESCE で埋めてから比べる。
const unreadSQL = `
SELECT x.number FROM (
  SELECT c.id, c.number, CAST('1000-01-01 00:00:00' AS DATETIME) AS since
    FROM cases c WHERE c.reporter_ref = ?%[1]s
  UNION
  SELECT c.id, c.number, p.reported_at AS since
    FROM case_people p JOIN cases c ON c.id = p.case_id
   WHERE p.reporter_ref = ?
     AND (c.reporter_ref IS NULL OR c.reporter_ref <> p.reporter_ref)%[1]s
) x
LEFT JOIN case_reads r ON r.case_id = x.id AND r.viewer_ref = ?
WHERE GREATEST(
    COALESCE((SELECT MAX(e.occurred_at) FROM case_events e
               WHERE e.case_id = x.id AND e.actor_ref <> ? AND e.occurred_at > x.since
                 AND e.event_type NOT IN ('kind','category','approval_follow')), '1000-01-01 00:00:00'),
    COALESCE((SELECT MAX(y.replied_at) FROM case_replies y
               WHERE y.case_id = x.id AND y.author_ref <> ? AND y.replied_at > x.since), '1000-01-01 00:00:00')
  ) > COALESCE(r.seen_at, '1000-01-01 00:00:00')
ORDER BY x.id DESC`

// Unread は、その人の未読の案件の番号を新しい順に返す。
func (s *Store) Unread(ctx context.Context, f Filter, person string) ([]string, error) {
	scope, scopeArgs := f.where()
	q := fmt.Sprintf(unreadSQL, scope)

	args := make([]any, 0, 5+2*len(scopeArgs))
	args = append(args, person)
	args = append(args, scopeArgs...)
	args = append(args, person)
	args = append(args, scopeArgs...)
	args = append(args, person, person, person)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: 未読を引けない")
	}
	defer func() { _ = rows.Close() }()

	numbers := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("store: 未読を読めない")
		}
		numbers = append(numbers, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 未読を読み切れない")
	}
	return numbers, nil
}

// Endpoint は本人が登録した受け取り先。**中身は暗号のまま持つ。**
type Endpoint struct {
	Ciphertext  []byte
	KeyID       string
	Tail        string
	LastStatus  string // まだ送っていなければ空
	LastTriedAt *time.Time
}

// RelayResult は、その人あてに中継で送った最新の結果。
type RelayResult struct {
	Result string
	At     time.Time
}

// NotifySettings は人ごとの受け取りの設定。
type NotifySettings struct {
	Enabled  bool
	Endpoint *Endpoint    // 登録が無ければ nil
	Relay    *RelayResult // 中継で送ったことが無ければ nil
}

const prefEnabledSQL = `
SELECT enabled FROM notify_prefs WHERE tenant_ref = ? AND person_ref = ?`

const endpointSQL = `
SELECT url_ciphertext, key_id, url_tail, last_status, last_tried_at
  FROM notify_endpoints WHERE tenant_ref = ? AND person_ref = ?`

// lastRelaySQL は notify_deliveries に顧客の列が無いので、案件から顧客を引いて絞る。
const lastRelaySQL = `
SELECT d.result, d.attempted_at
  FROM notify_deliveries d JOIN cases c ON c.id = d.case_id
 WHERE d.person_ref = ? AND d.route = 'relay' AND c.tenant_ref = ?
 ORDER BY d.attempted_at DESC, d.id DESC
 LIMIT 1`

// NotifySettings は人ごとの受け取りの設定を返す。**行が無い人は「受け取る」。**
func (s *Store) NotifySettings(ctx context.Context, tenant, person string) (NotifySettings, error) {
	out := NotifySettings{Enabled: true}

	var enabled bool
	err := s.db.QueryRowContext(ctx, prefEnabledSQL, tenant, person).Scan(&enabled)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return NotifySettings{}, fmt.Errorf("store: 受け取りの設定を引けない")
	default:
		out.Enabled = enabled
	}

	ep, found, err := s.Endpoint(ctx, tenant, person)
	if err != nil {
		return NotifySettings{}, err
	}
	if found {
		out.Endpoint = &ep
	}

	var r RelayResult
	err = s.db.QueryRowContext(ctx, lastRelaySQL, person, tenant).Scan(&r.Result, &r.At)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return NotifySettings{}, fmt.Errorf("store: 中継の結果を引けない")
	default:
		out.Relay = &r
	}
	return out, nil
}

// Endpoint は本人が登録した受け取り先を返す。
func (s *Store) Endpoint(ctx context.Context, tenant, person string) (Endpoint, bool, error) {
	var (
		e      Endpoint
		status sql.NullString
		tried  sql.NullTime
	)
	err := s.db.QueryRowContext(ctx, endpointSQL, tenant, person).
		Scan(&e.Ciphertext, &e.KeyID, &e.Tail, &status, &tried)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return Endpoint{}, false, nil
	case err != nil:
		return Endpoint{}, false, fmt.Errorf("store: 受け取り先を引けない")
	}
	e.LastStatus = status.String
	e.LastTriedAt = timePtr(tried)
	return e, true, nil
}

const setPrefSQL = `
INSERT INTO notify_prefs (tenant_ref, person_ref, enabled) VALUES (?,?,?)
  ON DUPLICATE KEY UPDATE enabled = VALUES(enabled)`

// SetNotifyEnabled は受け取るかどうかを変える。
func (s *Store) SetNotifyEnabled(ctx context.Context, tenant, person string, enabled bool) error {
	if _, err := s.db.ExecContext(ctx, setPrefSQL, tenant, person, enabled); err != nil {
		return fmt.Errorf("store: 受け取りの設定を変えられない")
	}
	return nil
}

// NewEndpoint は登録する受け取り先。暗号にしたものだけが来る。
type NewEndpoint struct {
	Ciphertext []byte
	KeyID      string
	Tail       string
}

// 登録し直したら、前の宛先の結果は消す。新しい宛先へはまだ送っていない。
const saveEndpointSQL = `
INSERT INTO notify_endpoints (tenant_ref, person_ref, url_ciphertext, key_id, url_tail)
VALUES (?,?,?,?,?)
  ON DUPLICATE KEY UPDATE
    url_ciphertext = VALUES(url_ciphertext),
    key_id         = VALUES(key_id),
    url_tail       = VALUES(url_tail),
    last_status    = NULL,
    last_tried_at  = NULL`

// SaveEndpoint は受け取り先を登録する。既にあれば置き換える。
func (s *Store) SaveEndpoint(ctx context.Context, tenant, person string, e NewEndpoint) error {
	if _, err := s.db.ExecContext(ctx, saveEndpointSQL, tenant, person, e.Ciphertext, e.KeyID, e.Tail); err != nil {
		return fmt.Errorf("store: 受け取り先を登録できない")
	}
	return nil
}

const clearEndpointSQL = `
DELETE FROM notify_endpoints WHERE tenant_ref = ? AND person_ref = ?`

// ClearEndpoint は受け取り先を外す。**暗号にしたものも残さない。**
// 本人が外したものを持ち続ける理由が台帳に無い。
func (s *Store) ClearEndpoint(ctx context.Context, tenant, person string) error {
	if _, err := s.db.ExecContext(ctx, clearEndpointSQL, tenant, person); err != nil {
		return fmt.Errorf("store: 受け取り先を外せない")
	}
	return nil
}

const setEndpointStatusSQL = `
UPDATE notify_endpoints SET last_status = ?, last_tried_at = UTC_TIMESTAMP()
 WHERE tenant_ref = ? AND person_ref = ?`

// SetEndpointStatus は受け取り先へ送った直近の結果を残す。
func (s *Store) SetEndpointStatus(ctx context.Context, tenant, person, status string) error {
	if _, err := s.db.ExecContext(ctx, setEndpointStatusSQL, status, tenant, person); err != nil {
		return fmt.Errorf("store: 受け取り先の結果を残せない")
	}
	return nil
}

// DisabledAmong は refs のうち「受け取らない」にしている人を返す。
func (s *Store) DisabledAmong(ctx context.Context, tenant string, refs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(refs) == 0 {
		return out, nil
	}
	q := "SELECT person_ref FROM notify_prefs WHERE tenant_ref = ? AND enabled = 0 AND person_ref IN (" +
		placeholders(len(refs)) + ")"
	rows, err := s.db.QueryContext(ctx, q, refsArgs(tenant, refs)...)
	if err != nil {
		return nil, fmt.Errorf("store: 受け取りの設定を引けない")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("store: 受け取りの設定を読めない")
		}
		out[p] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 受け取りの設定を読み切れない")
	}
	return out, nil
}

// EndpointsFor は refs のうち受け取り先を登録している人の分を返す。
func (s *Store) EndpointsFor(ctx context.Context, tenant string, refs []string) (map[string]Endpoint, error) {
	out := map[string]Endpoint{}
	if len(refs) == 0 {
		return out, nil
	}
	q := "SELECT person_ref, url_ciphertext, key_id, url_tail, last_status, last_tried_at" +
		" FROM notify_endpoints WHERE tenant_ref = ? AND person_ref IN (" + placeholders(len(refs)) + ")"
	rows, err := s.db.QueryContext(ctx, q, refsArgs(tenant, refs)...)
	if err != nil {
		return nil, fmt.Errorf("store: 受け取り先を引けない")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			p      string
			e      Endpoint
			status sql.NullString
			tried  sql.NullTime
		)
		if err := rows.Scan(&p, &e.Ciphertext, &e.KeyID, &e.Tail, &status, &tried); err != nil {
			return nil, fmt.Errorf("store: 受け取り先を読めない")
		}
		e.LastStatus = status.String
		e.LastTriedAt = timePtr(tried)
		out[p] = e
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 受け取り先を読み切れない")
	}
	return out, nil
}

func refsArgs(tenant string, refs []string) []any {
	args := make([]any, 0, len(refs)+1)
	args = append(args, tenant)
	for _, r := range refs {
		args = append(args, r)
	}
	return args
}

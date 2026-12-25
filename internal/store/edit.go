// 受け取ったあとの書き込み。状態の変更と、案件にぶら下がるもの。
//
// **どれも番号から入る**（[caseIDFor]）。案件を引くところで範囲が切られるので、
// 範囲の外の番号へは 1 行も書けない。書く側が毎回条件を足す形にすると、
// 8 本のうち 1 本で足し忘れたときに、別の顧客の案件へ書けてしまう。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Changes は案件に加える変更。**nil の項目は触らない。**
//
// 日付の 2 本は「空文字で空にする」形にしてある。「触らない」と「空にする」を
// 区別できないと、保留を解除する操作が書けない。
type Changes struct {
	// Kind と Category は、受け取った側が付け直す種別と区分。
	Kind     *string
	Category *string
	// KindRules は、種別に連れて承認をどう動かすか。Kind を入れるときは必ず渡す。
	KindRules *KindRules

	Status        *string
	ApprovalState *string
	PromisedDue   *string // "" なら空にする
	HoldUntil     *string // "" なら空にする
	// Assignee は担当。"" なら担当を外す。
	Assignee *string
	// Reply は、この変更と一緒に足す返事の本文。書いた人は ActorRef。
	Reply *string

	// Terminal は、変更後の状態が終端かどうか。Status が nil なら nil。
	//
	// **終端かどうかを決めるのは設定**（statuses.terminal）なので、この層は判定しない。
	// 受け口が引いた答えを受け取り、closed_at の出し入れだけを行う。
	Terminal *bool

	// Hold は、変更後の承認が保留かどうか。ApprovalState が nil なら nil。
	// どの語が保留かも設定が決めるので、Terminal と同じく受け口が引いた答えを受け取る。
	Hold *bool

	// Expected は、変える人の画面に出ていた値。いまの値と食い違えば何も書かずに [ErrCaseChanged]。
	// nil なら確かめない。変えるものではないので、[Changes.Empty] には数えない。
	Expected *Expected

	// ActorRef は変えた人。自動で変わるもの（期限切れの繰り上げなど）では空。
	ActorRef string
	// Note はこの変更の理由。却下の理由などが入る。
	// この変更で残る経緯の行すべてに同じものを付ける。
	Note string
}

// Expected は、変える人の画面に出ていた値。**nil の項目は確かめない。**
type Expected struct {
	Kind          *string
	Category      *string
	Status        *string
	ApprovalState *string
	Assignee      *string // "" なら担当なし
}

// ErrCaseChanged は、変える人が画面を開いたあとに、ほかの人が先に変えていた。
var ErrCaseChanged = errors.New("store: 画面に出ていた値が、いまの値と違う")

// stale は、画面に出ていた値が、いまの値と食い違うかを返す。
//
// **入れようとしている値がいまの値と同じ項目は、食い違いにしない。**二度押しや、応答が切れたあとの
// 押し直しは、自分の 1 回目で値が変わっている。断ると、済んでいる操作が「ほかの人が変えた」になる。
//
// 承認は種別に連れて動くので、同じ要求で承認を選んでいないときは、種別が実際に変わる場合だけ見る。
// 種別の押し直しでは、1 回目に連れて動いた承認が食い違って見える。
func (e *Expected) stale(ch Changes, kind, category, status, approval, assignee string) bool {
	if e == nil {
		return false
	}
	differs := func(seen, to *string, now string) bool {
		return seen != nil && *seen != now && (to == nil || *to != now)
	}
	approvalMatters := ch.ApprovalState != nil || (ch.Kind != nil && *ch.Kind != kind)
	return differs(e.Kind, ch.Kind, kind) ||
		differs(e.Category, ch.Category, category) ||
		differs(e.Status, ch.Status, status) ||
		(approvalMatters && differs(e.ApprovalState, ch.ApprovalState, approval)) ||
		differs(e.Assignee, ch.Assignee, assignee)
}

// KindRules は、種別を付け直したときの承認の動かし方。どの種別に承認が要るかは設定が決める。
type KindRules struct {
	NeedsApproval func(kind string) bool
	Pending       string // 承認の要る種別になったときの承認（承認待ち）
	Free          string // 承認の要らない種別になったときの承認（承認不要）
	// MayRelease は、承認の要る種別から要らない種別へ外してよいか。
	MayRelease bool
}

// ErrApproveRequired は、承認の要る種別から外そうとしたが、承認できる人ではない。
//
// 外すと承認を通さずに進められるので、種別の付け直しとしては許さない。
var ErrApproveRequired = errors.New("store: 承認の要る種別から外すには承認の役割が要る")

// approvalFor は、種別が from から to へ動いたときの承認を返す。
func (r *KindRules) approvalFor(from, to, approval string) (string, error) {
	was, will := r.NeedsApproval(from), r.NeedsApproval(to)
	switch {
	case was && !will:
		if !r.MayRelease {
			return "", ErrApproveRequired
		}
		return r.Free, nil
	case will && (!was || approval == r.Free):
		// 後から「承認が要る」に変えた種別の案件は、承認不要のまま残っている。ここで承認待ちにする。
		return r.Pending, nil
	}
	return approval, nil
}

// Empty は変えるものが 1 つも無いかを返す。
func (c Changes) Empty() bool {
	return c.Kind == nil && c.Category == nil && c.Status == nil && c.ApprovalState == nil && c.PromisedDue == nil && c.HoldUntil == nil &&
		c.Assignee == nil && c.Reply == nil
}

// 経緯の行の種類。設計が決めた値で、組織ごとに変わらない（スキーマ側も ENUM）。
const (
	EventStatus   = "status"
	EventApproval = "approval"
	EventAssignee = "assignee"
	EventKind     = "kind"
	EventCategory = "category"
	// eventApprovalFollow は、種別に連れて動いた承認を case_events に残すときの名前。
	// 人が選んだ承認と分けて残す（未読を数えるときに外すため）。外へは EventApproval で返す。
	eventApprovalFollow = "approval_follow"
	// EventReply は case_events の行ではなく、一緒に足した返事（case_replies の行）。
	EventReply = "reply"
)

// AppliedEvent は、変更で残した経緯の 1 行。知らせを送るのに使う。
type AppliedEvent struct {
	ID   uint64
	Type string // EventKind / EventCategory / EventStatus / EventApproval / EventAssignee / EventReply
	From string // 前の値。担当がいなかったときは空
	To   string // 後の値。担当を外したときは空
	// Follows は、人が選んだのではなく、種別に連れて動いた承認。
	Follows bool
}

const lockCaseSQL = `
SELECT c.id, c.kind, c.category, c.status, c.approval_state, c.assignee_ref FROM cases c WHERE c.number = ?`

const insertChangeEventSQL = `
INSERT INTO case_events (case_id, event_type, from_value, to_value, note, actor_ref)
VALUES (?,?,?,?,?,?)`

// UpdateCase は種別・区分・状態・承認・期限 2 本を変え、変えたぶんの経緯を残す。
//
// **いまの値と同じものを送られたときは、経緯を残さない。**残すと、画面の保存ボタンを
// 2 回押しただけで「変えた」行が増え、経緯が経緯でなくなる。
//
// Expected がいまの値と食い違えば、返事も含めて 1 行も書かずに [ErrCaseChanged] を返す。
//
// 戻り値は変更後の案件と、残した経緯の行。範囲の外・番号が無いときは found=false。
func (s *Store) UpdateCase(ctx context.Context, f Filter, number string, ch Changes) (Case, []AppliedEvent, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Case{}, nil, false, fmt.Errorf("store: トランザクションを開始できない")
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	scope, args := f.where()
	args = append([]any{number}, args...)

	var (
		id       uint64
		kind     string
		category string
		status   string
		approval string
		assignee sql.NullString
	)
	// FOR UPDATE で行を押さえる。押さえないと、読んだ値を from_value に書いている
	// 間に別の変更が入り、経緯が実際とつながらない鎖になる。
	err = tx.QueryRowContext(ctx, lockCaseSQL+scope+" FOR UPDATE", args...).
		Scan(&id, &kind, &category, &status, &approval, &assignee)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return Case{}, nil, false, nil
	case err != nil:
		return Case{}, nil, false, fmt.Errorf("store: 案件を引けない")
	}
	// 行を押さえたまま比べる。先に比べてから押さえると、その間の変更を見落とす。
	if ch.Expected.stale(ch, kind, category, status, approval, assignee.String) {
		return Case{}, nil, false, ErrCaseChanged
	}

	var (
		sets     []string
		setArgs  []any
		events   []AppliedEvent
		statusTo = status
	)

	if ch.Kind != nil && *ch.Kind != kind {
		if ch.KindRules == nil {
			return Case{}, nil, false, fmt.Errorf("store: 種別に連れた承認の決まりが渡っていない")
		}
		next, err := ch.KindRules.approvalFor(kind, *ch.Kind, approval)
		if err != nil {
			return Case{}, nil, false, err
		}
		sets = append(sets, "kind = ?")
		setArgs = append(setArgs, *ch.Kind)
		events = append(events, AppliedEvent{Type: EventKind, From: kind, To: *ch.Kind})
		// 同じ要求で承認も選んでいれば、人が選んだほうを使う。
		if next != approval && ch.ApprovalState == nil {
			sets = append(sets, "approval_state = ?")
			setArgs = append(setArgs, next)
			events = append(events, AppliedEvent{Type: EventApproval, From: approval, To: next, Follows: true})
			// 保留の解除期限は、保留のときだけ持てる。
			if ch.HoldUntil == nil {
				sets = append(sets, "hold_until = NULL")
			}
		}
	}
	if ch.Category != nil && *ch.Category != category {
		sets = append(sets, "category = ?")
		setArgs = append(setArgs, *ch.Category)
		events = append(events, AppliedEvent{Type: EventCategory, From: category, To: *ch.Category})
	}
	if ch.Status != nil && *ch.Status != status {
		sets = append(sets, "status = ?")
		setArgs = append(setArgs, *ch.Status)
		events = append(events, AppliedEvent{Type: EventStatus, From: status, To: *ch.Status})
		statusTo = *ch.Status
	}
	if ch.ApprovalState != nil && *ch.ApprovalState != approval {
		sets = append(sets, "approval_state = ?")
		setArgs = append(setArgs, *ch.ApprovalState)
		events = append(events, AppliedEvent{Type: EventApproval, From: approval, To: *ch.ApprovalState})
		// 保留の解除期限は、保留のときだけ持てる。
		if ch.Hold != nil && !*ch.Hold && ch.HoldUntil == nil {
			sets = append(sets, "hold_until = NULL")
		}
	}
	// 担当も、状態・承認と同じ追記の表に残す。外したときの to_value は空文字
	// （列が NOT NULL のため。いなかったときの from_value は NULL）。
	if ch.Assignee != nil && *ch.Assignee != assignee.String {
		sets = append(sets, "assignee_ref = ?")
		setArgs = append(setArgs, nullIfEmpty(*ch.Assignee))
		events = append(events, AppliedEvent{Type: EventAssignee, From: assignee.String, To: *ch.Assignee})
	}
	if ch.PromisedDue != nil {
		sets = append(sets, "promised_due = ?")
		setArgs = append(setArgs, nullIfEmpty(*ch.PromisedDue))
	}
	if ch.HoldUntil != nil {
		sets = append(sets, "hold_until = ?")
		setArgs = append(setArgs, nullIfEmpty(*ch.HoldUntil))
	}
	// 終端に入った瞬間に closed_at を記録し、外れたら空へ戻す（設計文書 §2）。
	// 終端から別の終端へ動いたときは、最初に終わった日時のままにする。
	// COALESCE にしてあるのはそのため。添付の寿命の起点が後ろへずれない。
	if ch.Terminal != nil && statusTo != status {
		if *ch.Terminal {
			sets = append(sets, "closed_at = COALESCE(closed_at, UTC_TIMESTAMP())")
		} else {
			sets = append(sets, "closed_at = NULL")
		}
	}

	if len(sets) > 0 {
		q := "UPDATE cases SET " + strings.Join(sets, ", ") + " WHERE id = ?"
		if _, err := tx.ExecContext(ctx, q, append(setArgs, id)...); err != nil {
			return Case{}, nil, false, fmt.Errorf("store: 案件を更新できない")
		}
	}
	for i := range events {
		e := &events[i]
		stored := e.Type
		if e.Follows {
			stored = eventApprovalFollow
		}
		res, err := tx.ExecContext(ctx, insertChangeEventSQL,
			id, stored, nullIfEmpty(e.From), e.To, ch.Note, ch.ActorRef)
		if err != nil {
			return Case{}, nil, false, fmt.Errorf("store: 経緯を残せない")
		}
		n, err := res.LastInsertId()
		if err != nil {
			return Case{}, nil, false, fmt.Errorf("store: 残した経緯の id を読めない")
		}
		e.ID = uint64(n)
	}
	// 返事は状態の変更と同じトランザクションで足す。片方だけ残って、もう一度押した人が
	// 同じ返事を 2 回書くことが無いように。
	if ch.Reply != nil {
		res, err := tx.ExecContext(ctx, insertReplySQL, id, *ch.Reply, ch.ActorRef)
		if err != nil {
			return Case{}, nil, false, fmt.Errorf("store: 返事を足せない")
		}
		n, err := res.LastInsertId()
		if err != nil {
			return Case{}, nil, false, fmt.Errorf("store: 足した返事の id を読めない")
		}
		events = append(events, AppliedEvent{ID: uint64(n), Type: EventReply})
	}

	got, found, err := getCase(ctx, tx, f, number)
	if err != nil {
		return Case{}, nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return Case{}, nil, false, fmt.Errorf("store: 変更を確定できない")
	}
	committed = true
	return got, events, found, nil
}

const insertPersonSQL = `
INSERT INTO case_people (case_id, reporter_ref) VALUES (?,?)`

// AddPerson は「同じことに当たった人」を 1 人足す。
//
// **同じ人を 2 回送っても 2 人に数えない。**人数が優先順位の根拠になる以上、
// ここは一意制約で受ける。既にいた場合は added=false を返す（エラーにしない）。
// 送った側から見れば「その人は数えられている」ことに変わりはない。
func (s *Store) AddPerson(ctx context.Context, f Filter, number, reporterRef string) (added, found bool, err error) {
	id, found, err := caseIDFor(ctx, s.db, f, number)
	if err != nil || !found {
		return false, found, err
	}
	if _, err := s.db.ExecContext(ctx, insertPersonSQL, id, reporterRef); err != nil {
		if isDuplicate(err) {
			return false, true, nil
		}
		return false, true, fmt.Errorf("store: 人を足せない")
	}
	return true, true, nil
}

const insertReplySQL = `
INSERT INTO case_replies (case_id, body, author_ref) VALUES (?,?,?)`

// AddReply は返事を 1 件足す。
//
// **delivered_at は入れない。**台帳に保存できたことと、相手に届いたことは別で、
// 届けたと言えるのは通知の経路が受け取ったときだけ（設計文書 §3 と同じ扱い）。
// 届いたら [Store.MarkReplyDelivered] が入れる。
//
// 返すのは返事の id と、案件の台帳の中の id（知らせを結ぶのに使う）。
func (s *Store) AddReply(ctx context.Context, f Filter, number, body, authorRef string) (id, caseID uint64, found bool, err error) {
	caseID, found, err = caseIDFor(ctx, s.db, f, number)
	if err != nil || !found {
		return 0, 0, found, err
	}
	res, err := s.db.ExecContext(ctx, insertReplySQL, caseID, body, authorRef)
	if err != nil {
		return 0, caseID, true, fmt.Errorf("store: 返事を足せない")
	}
	n, err := res.LastInsertId()
	if err != nil {
		return 0, caseID, true, fmt.Errorf("store: 足した返事の id を読めない")
	}
	return uint64(n), caseID, true, nil
}

const insertLinkSQL = `
INSERT INTO case_links (case_id, link_type, ref) VALUES (?,?,?)`

const findLinkSQL = `
SELECT id FROM case_links WHERE case_id = ? AND link_type = ? AND ref = ?`

// AddLink はコミット・文書・URL を 1 つ足す。
//
// **同じものを 2 回送っても 1 行**（設計文書 §3）。一意制約で受け、2 回目は
// 既にある行の id を返す。ビルドの仕組みが再実行されるたびに同じコミットが
// 積み上がると、直した証拠が読めなくなる。
func (s *Store) AddLink(ctx context.Context, f Filter, number, linkType, ref string) (id uint64, added, found bool, err error) {
	caseID, found, err := caseIDFor(ctx, s.db, f, number)
	if err != nil || !found {
		return 0, false, found, err
	}
	res, err := s.db.ExecContext(ctx, insertLinkSQL, caseID, linkType, ref)
	if err != nil {
		if !isDuplicate(err) {
			return 0, false, true, fmt.Errorf("store: つながりを足せない")
		}
		var existing uint64
		if err := s.db.QueryRowContext(ctx, findLinkSQL, caseID, linkType, ref).Scan(&existing); err != nil {
			return 0, false, true, fmt.Errorf("store: 既にあるつながりを引けない")
		}
		return existing, false, true, nil
	}
	n, err := res.LastInsertId()
	if err != nil {
		return 0, false, true, fmt.Errorf("store: 足したつながりの id を読めない")
	}
	return uint64(n), true, true, nil
}

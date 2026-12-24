// 読み出しの口。
//
//	GET /v1/cases            一覧（合言葉の範囲の中だけ）
//	GET /v1/cases/{number}   1 件
//
// **範囲は受け口の側で切る**（設計文書 §4）。合言葉ごとに読める範囲が決まっていて、
// その外は返さない。呼ぶ側の画面が絞ってくれることを当てにしない。
package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ishizakahiroshi/doorpost/config"
	"github.com/ishizakahiroshi/doorpost/gate"
	"github.com/ishizakahiroshi/doorpost/oplog"
	"github.com/ishizakahiroshi/doorpost/respond"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// errNotFound は番号に当たる案件が無い。
//
// **範囲の外にある番号も、これで返す。**「あるが見せない」と「そもそも無い」を
// 区別できると、番号を順に当てるだけで他の顧客の案件の有無が分かってしまう。
const errNotFound respond.Code = "not_found"

// caseItem は 1 件ぶんの応答。
//
// 日付（約束した期日・保留の解除期限）は YYYY-MM-DD で返す。時刻を持たない列なので、
// 時刻まで付けて返すと、受け取る側がタイムゾーンを当てはめて 1 日ずらす余地ができる。
// 日時（作成・更新・終端）は UTC のまま返す。
type caseItem struct {
	Number        string     `json:"number"`
	Source        string     `json:"source"`
	TenantRef     string     `json:"tenant_ref,omitempty"`
	Origin        string     `json:"origin"`
	Kind          string     `json:"kind"`
	Category      string     `json:"category,omitempty"`
	Status        string     `json:"status"`
	ApprovalState string     `json:"approval_state"`
	Title         string     `json:"title"`
	Body          string     `json:"body,omitempty"`
	ReporterRef   string     `json:"reporter_ref,omitempty"`
	Place         casePlace  `json:"place"`
	Fingerprint   string     `json:"fingerprint,omitempty"`
	PromisedDue   string     `json:"promised_due,omitempty"`
	HoldUntil     string     `json:"hold_until,omitempty"`
	ClosedAt      *time.Time `json:"closed_at,omitempty"`
	DuplicateOf   string     `json:"duplicate_of,omitempty"`
	// AssigneeRef は担当。いなければ null（省かない。部品が「担当なし」を見分けられるように）。
	AssigneeRef *string   `json:"assignee_ref"`
	LegacyRef   string    `json:"legacy_ref,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	People      int       `json:"people,omitempty"`
	// Locked は、見ている人がこの案件の詳細を開けない（「関わった案件だけ」の範囲で、
	// 関わっていない）ことを表す。部品は押せない行にして、開けない理由を添える。
	Locked bool `json:"locked,omitempty"`
	// Notify は、報告した人などへの知らせの結果。**運営側（operate の役割か、身元の無い呼び出し）
	// にだけ付ける。**一度も知らせていなければ付けない。
	Notify *deliveryView `json:"notify,omitempty"`
}

// deliveryView は知らせの結果と、最後に送った日時。
type deliveryView struct {
	State string    `json:"state"` // sent / failed / off
	At    time.Time `json:"at"`
}

// seesNotify は、この呼び出しに知らせの結果を見せてよいかを返す。
func (c *caller) seesNotify() bool { return !c.id.present || c.id.has(RoleOperate) }

// notifyViews は案件ごとの知らせの結果を引く。見せない呼び出しでは引かない。
func (s *Server) notifyViews(ctx context.Context, c *caller, ids []uint64) (map[uint64]*deliveryView, error) {
	if !c.seesNotify() || len(ids) == 0 {
		return nil, nil
	}
	states, err := s.ledger.NotifyStates(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uint64]*deliveryView, len(states))
	for id, st := range states {
		out[id] = &deliveryView{State: st.State, At: st.At.UTC()}
	}
	return out, nil
}

// caseList は一覧の応答。
//
// NextCursor が空でないときだけ続きがある。件数の総数は返さない。
// 総数を出すには範囲全体を数えることになり、一覧を開くたびに重い問い合わせが増える。
// 一覧が答えるのは「次に何を開くか」で、「全部で何件か」はパネルの仕事（§5）。
type caseList struct {
	Cases      []caseItem `json:"cases"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

// filterFor は合言葉の範囲を、SQL に渡す絞り込みへ変える。
//
// "*" は「全部」なので条件を足さない。**それ以外は必ず足す。**
func filterFor(scope *Scope) store.Filter {
	var f store.Filter
	if !containsWildcard(scope.Source) {
		f.Sources = append(f.Sources, scope.Source...)
	}
	if !containsWildcard(scope.Tenant) {
		f.Tenants = append(f.Tenants, scope.Tenant...)
	}
	return f
}

func containsWildcard(values []string) bool {
	for _, v := range values {
		if v == Wildcard {
			return true
		}
	}
	return false
}

// authorize は鍵を見て、読める範囲を返す。返り値が nil なら応答は書き終えている。
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) (*config.App, *Scope) {
	app := gate.Authorize(r, s.cfg)
	if app == nil {
		s.logger.Print(oplog.Str("error", respond.InvalidKey))
		respond.Error(w, http.StatusUnauthorized, respond.InvalidKey)
		return nil, nil
	}
	scope := s.cfg.ScopeFor(app.Name)
	if scope == nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errOutOfScope))
		respond.Error(w, http.StatusForbidden, errOutOfScope)
		return nil, nil
	}
	return app, scope
}

// handleListCases は GET /v1/cases。
//
// ?screen_id= で同じ画面の案件に、?open=1 で設定の statuses.open の状態に絞れる
// （部品が窓の上に「同じことが起きていませんか」と出すのに使う）。
func (s *Server) handleListCases(w http.ResponseWriter, r *http.Request) {
	started := s.now()

	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	app := c.app

	page, match, ok := s.decodeListQuery(r, c)
	if !ok {
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}

	cases, err := s.ledger.ListCases(r.Context(), c.readFilter(), match, page)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	involved, err := s.involvedIn(r.Context(), c, cases)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}

	ids := make([]uint64, 0, len(cases))
	for _, kase := range cases {
		ids = append(ids, kase.ID)
	}
	notified, err := s.notifyViews(r.Context(), c, ids)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}

	out := caseList{Cases: make([]caseItem, 0, len(cases))}
	for _, kase := range cases {
		item := c.listItem(kase, involved == nil || involved[kase.ID])
		item.Notify = notified[kase.ID]
		out.Cases = append(out.Cases, item)
	}
	// 返した件数が上限と同じときだけ、続きの目印を付ける。
	// 少なければそこで終わりなので、空振りの 1 回を呼ぶ側にさせない。
	if len(cases) > 0 && len(cases) == page.Effective() {
		out.NextCursor = strconv.FormatUint(cases[len(cases)-1].ID, 10)
	}

	s.logger.Print(
		oplog.Str("app", app.Name),
		oplog.Str("op", "list"),
		oplog.Int("count", len(cases)),
		oplog.Dur("took", s.now().Sub(started)),
	)
	respond.JSON(w, http.StatusOK, out)
}

// handleGetCase は GET /v1/cases/{number}。
func (s *Server) handleGetCase(w http.ResponseWriter, r *http.Request, number string) {
	caller := s.authorizeCaller(w, r)
	if caller == nil {
		return
	}

	c, found, err := s.ledger.GetCase(r.Context(), caller.readFilter(), number)
	if err != nil {
		s.logger.Print(oplog.Str("app", caller.app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if found {
		// 「関わった案件だけ」の人には、関わっていない案件を「無い」と答える。
		found, err = s.canSeeCase(r.Context(), caller, c)
		if err != nil {
			s.logger.Print(oplog.Str("app", caller.app.Name), oplog.Str("error", errLedgerUnavailable))
			respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
			return
		}
	}
	if !found {
		// 範囲の外も、ここへ来る。理由を分けない。
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}
	// 返事・添付・送れなかった知らせは、範囲を確かめて引いた案件にだけ付ける。
	extras, err := s.ledger.CaseExtras(r.Context(), c.ID)
	if err != nil {
		s.logger.Print(oplog.Str("app", caller.app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	notified, err := s.notifyViews(r.Context(), caller, []uint64{c.ID})
	if err != nil {
		s.logger.Print(oplog.Str("app", caller.app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	d := toDetail(c, extras)
	d.Notify = notified[c.ID]
	if caller.seesNotify() {
		// 運営側の部屋へ送れなかったことは、運営側にだけ見せる。
		d.NotifyFailed += extras.RoomFailed
	}
	// 承認待ちのあいだだけ、承認できる人へのお願いが届いたかを運営側に見せる（終わった案件では見せない）。
	if caller.seesNotify() && c.ApprovalState == s.cfg.Approvals.Initial && !s.cfg.Statuses.IsTerminal(c.Status) {
		st, err := s.ledger.ApprovalNotifyState(r.Context(), c.ID)
		if err != nil {
			s.logger.Print(oplog.Str("app", caller.app.Name), oplog.Str("error", errLedgerUnavailable))
			respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
			return
		}
		if st.State != "" {
			d.ApprovalNotify = &deliveryView{State: st.State, At: st.At.UTC()}
		}
	}
	if caller.involvedOnly() && !caller.isReporter(c) {
		// 「同じです」を押した人にも、報告した人の識別子は見せない。
		d.ReporterRef = ""
	}
	// 案件と理由は別々に引くので、間に承認が変わっていたら付けない（いまの承認に、別の判断の理由が付く）。
	if extras.Approval.Note != "" && extras.Approval.State == c.ApprovalState {
		ok, err := s.canSeeApprovalReason(r.Context(), caller, c)
		if err != nil {
			s.logger.Print(oplog.Str("app", caller.app.Name), oplog.Str("error", errLedgerUnavailable))
			respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
			return
		}
		if ok {
			d.ApprovalReason = extras.Approval.Note
		}
	}
	if !caller.canSeeAttachments(c) {
		// 添付は、報告した本人と operate の役割の人だけに見せる。ほかの人には欄ごと出さない
		// （名前も数も出さない。画面の写しには、書いた人以外の情報が写っていることがある）。
		d.Attachments = nil
	}
	respond.JSON(w, http.StatusOK, d)
}

// canSeeAttachments は、この呼び出しが案件の添付を見てよいかを返す。
//
// 身元の無い呼び出し（アプリのサーバー・運営の合言葉）は今までどおり見られる。
// 身元があるときは、報告した本人か operate の役割を持つ人だけ。
func (c *caller) canSeeAttachments(kase store.Case) bool {
	if !c.id.present {
		return true
	}
	return c.id.has(RoleOperate) || c.isReporter(kase)
}

// canSeeApprovalReason は、この呼び出しに承認の理由を見せてよいかを返す。
//
// 見せるのは、理由を知らせで受け取る人（報告した本人と「同じです」を押した人）と、運営・承認をする人だけ。
// approve は自分の顧客についての役割なので、読めるだけの別の顧客の案件では見せない。
func (s *Server) canSeeApprovalReason(ctx context.Context, c *caller, kase store.Case) (bool, error) {
	if !c.id.present || c.id.has(RoleOperate) {
		return true, nil
	}
	if kase.TenantRef != c.id.tenant {
		return false, nil
	}
	if c.id.has(RoleApprove) || c.isReporter(kase) {
		return true, nil
	}
	m, err := s.ledger.InvolvedCases(ctx, c.id.person, []uint64{kase.ID})
	if err != nil {
		return false, err
	}
	return m[kase.ID], nil
}

// isReporter は、見ている人がその案件を報告した本人かを返す。
//
// **人の識別子に加えて顧客も照合する。**読んでよい顧客（X-Issuepost-Read-Tenants）を渡す
// アプリで、別の顧客に同じ識別子の別の人がいても、その人の案件を自分のものとして扱わない。
func (c *caller) isReporter(kase store.Case) bool {
	return c.id.present && kase.ReporterRef != "" && kase.ReporterRef == c.id.person && kase.TenantRef == c.id.tenant
}

// canSeeCase は、この呼び出しが案件の詳細を見てよいかを返す。
//
// 「関わった案件だけ」の範囲（involved_only）でなければ、範囲の中の案件はすべて見てよい。
// その範囲では、報告した本人か「同じです」を押した人だけ。
func (s *Server) canSeeCase(ctx context.Context, c *caller, kase store.Case) (bool, error) {
	if !c.involvedOnly() || c.isReporter(kase) {
		return true, nil
	}
	// 「同じです」は自分の顧客の案件にしか押せない（書く範囲）ので、他の顧客の案件は関わっていない。
	if kase.TenantRef != c.id.tenant {
		return false, nil
	}
	m, err := s.ledger.InvolvedCases(ctx, c.id.person, []uint64{kase.ID})
	if err != nil {
		return false, err
	}
	return m[kase.ID], nil
}

// involvedIn は、一覧の案件のうち、見ている人が関わっている案件を返す。
// 「関わった案件だけ」の範囲でなければ nil（すべて関わっているのと同じ扱い）。
func (s *Server) involvedIn(ctx context.Context, c *caller, cases []store.Case) (map[uint64]bool, error) {
	if !c.involvedOnly() {
		return nil, nil
	}
	out := make(map[uint64]bool, len(cases))
	var ask []uint64
	for _, kase := range cases {
		if c.isReporter(kase) {
			out[kase.ID] = true
			continue
		}
		if kase.TenantRef != c.id.tenant {
			continue
		}
		ask = append(ask, kase.ID)
	}
	m, err := s.ledger.InvolvedCases(ctx, c.id.person, ask)
	if err != nil {
		return nil, err
	}
	for id := range m {
		out[id] = true
	}
	return out, nil
}

// listItem は一覧の 1 行。「関わった案件だけ」の範囲では、人の識別子と発生した URL を絞る。
//
// 報告した人の識別子は、本人の案件にだけ残す（部品が「自分の報告」を見分けるのに使う）。
// 関わっていない案件は、担当と URL も消して、開けない印を付ける。
func (c *caller) listItem(kase store.Case, involved bool) caseItem {
	item := toItem(kase, false)
	if !c.involvedOnly() {
		return item
	}
	if !c.isReporter(kase) {
		item.ReporterRef = ""
	}
	if !involved {
		item.Locked = true
		item.AssigneeRef = nil
		item.Place.URL = ""
		item.LegacyRef = ""
		item.PromisedDue = ""
		item.HoldUntil = ""
	}
	return item
}

// caseDetail は GET /v1/cases/{number} の応答。1 件ぶんの形に、返事・添付・
// 送れなかった知らせの数を足したもの。
type caseDetail struct {
	caseItem
	Replies []replyView `json:"replies"`
	// Attachments は、見てよい人（報告した本人・operate・身元の無い呼び出し）にだけ付ける。
	// ほかの人には欄ごと付けない（null ではなく、欄が無い）。
	// 見てよい人に添付が無ければ [] を返す（「添付はありません」と出せるように）。
	Attachments *[]attachmentView `json:"attachments,omitempty"`
	// NotifyFailed は、知らせを送れなかったまま、まだ届いていない数（受入条件 24）。
	// 数え方は store の notifyFailedSQL のとおり。運営側には、部屋へ送れなかった数も足す。
	NotifyFailed int `json:"notify_failed"`
	// ApprovalNotify は、承認できる人へのお願いの結果。承認待ちのあいだ、運営側にだけ付ける。
	// 一度もお願いしていなければ付けない。
	ApprovalNotify *deliveryView `json:"approval_notify,omitempty"`
	// ApprovalReason は、いまの承認を選んだ人が書いた理由。見せてよい人にだけ付ける
	// （[Server.canSeeApprovalReason]）。誰が書いたかは返さない。
	ApprovalReason string `json:"approval_reason,omitempty"`
}

type replyView struct {
	Body      string    `json:"body"`
	AuthorRef string    `json:"author_ref"`
	RepliedAt time.Time `json:"replied_at"`
}

// attachmentView は添付 1 件。**消えた添付も行を残し、理由と日時を見せる**（設計文書 §6）。
// 置き場での参照は出さない。id は文字列（添付を足したときの応答と同じ）。
type attachmentView struct {
	ID            string     `json:"id"`
	Filename      string     `json:"filename"`
	Mime          string     `json:"mime"`
	SizeBytes     uint64     `json:"size_bytes"`
	DeletedAt     *time.Time `json:"deleted_at"`
	DeletedReason *string    `json:"deleted_reason"`
}

func toDetail(c store.Case, x store.Extras) caseDetail {
	attachments := make([]attachmentView, 0, len(x.Attachments))
	d := caseDetail{
		caseItem:     toItem(c, true),
		Replies:      make([]replyView, 0, len(x.Replies)),
		Attachments:  &attachments,
		NotifyFailed: x.NotifyFailed,
	}
	for _, r := range x.Replies {
		d.Replies = append(d.Replies, replyView{Body: r.Body, AuthorRef: r.AuthorRef, RepliedAt: r.RepliedAt.UTC()})
	}
	for _, a := range x.Attachments {
		v := attachmentView{
			ID:        strconv.FormatUint(a.ID, 10),
			Filename:  a.Filename,
			Mime:      a.Mime,
			SizeBytes: a.SizeBytes,
		}
		if a.DeletedAt != nil {
			at := a.DeletedAt.UTC()
			v.DeletedAt = &at
		}
		if a.Reason != "" {
			reason := a.Reason
			v.DeletedReason = &reason
		}
		attachments = append(attachments, v)
	}
	return d
}

// openFlag は ?open= の値。"1" で開いている状態だけ、"0" で絞らない。
const (
	openOnly = "1"
	openAll  = "0"
)

// decodeListQuery は ?limit= ?cursor= ?screen_id= ?environment= ?category= ?kind= ?open= を読む。
//
// 知らない問い合わせ文字列は無視せず弾く。書いても効かないより、そこで気づけるほうがよい
// （本文の知らないフィールドを拒否しているのと同じ考え方）。
func (s *Server) decodeListQuery(r *http.Request, c *caller) (store.Page, store.Match, bool) {
	var (
		p store.Page
		m store.Match
	)
	q := r.URL.Query()
	for key := range q {
		switch key {
		case "limit", "cursor", "screen_id", "environment", "category", "kind", "open":
		default:
			return p, m, false
		}
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return p, m, false
		}
		p.Limit = n
	}
	if v := q.Get("cursor"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil || n == 0 {
			return p, m, false
		}
		p.Cursor = n
	}
	if q.Has("screen_id") {
		v := q.Get("screen_id")
		if v == "" || utf8.RuneCountInString(v) > maxRefRunes {
			return p, m, false
		}
		m.ScreenID = v
	}
	// 環境と区分は設定にあるものだけ。綴りの違う値で「0 件」を返すと、無いのか間違いかが分からない。
	// 範囲が "*" の運営側の合言葉はアプリをまたぐので、自分の一覧とは照合せず長さと字だけを見る。
	if q.Has("environment") {
		v := q.Get("environment")
		if v == "" || utf8.RuneCountInString(v) > maxShortRunes || !isPrintable(v) ||
			(!c.scope.Operator() && !c.app.AllowsEnv(v)) {
			return p, m, false
		}
		m.Environment = v
	}
	if q.Has("category") {
		v := q.Get("category")
		if v == "" || utf8.RuneCountInString(v) > maxCategoryRunes || !isPrintable(v) ||
			(!c.scope.Operator() && !c.scope.HasCategory(v)) {
			return p, m, false
		}
		m.Category = v
	}
	if q.Has("kind") {
		v := q.Get("kind")
		if !c.scope.HasKind(s.cfg.Kinds, v) {
			return p, m, false
		}
		m.Kind = v
	}
	switch q.Get("open") {
	case "", openAll:
	case openOnly:
		// どの状態が「まだ終わっていない」かは設定が決める。台帳は語を名指ししない。
		m.Statuses = append([]string(nil), s.cfg.Statuses.Open...)
	default:
		return p, m, false
	}
	// 上限そのものは store 側が持つ。ここで同じ数字を書くと、2 か所に同じ決まりが散る。
	return p, m, true
}

// toItem は返す形へ移す。full が false なら本文を落とす。
//
// **読み出す SQL が本文を選ばないことに頼らない。**頼ると、列を 1 つ足した日に
// 一覧の応答が本文の数だけ膨らむ。落とすことをこの層でも書いておく。
func toItem(c store.Case, full bool) caseItem {
	if !full {
		c.Body = ""
	}
	var assignee *string
	if c.AssigneeRef != "" {
		v := c.AssigneeRef
		assignee = &v
	}
	return caseItem{
		AssigneeRef:   assignee,
		Number:        c.Number,
		Source:        c.Source,
		TenantRef:     c.TenantRef,
		Origin:        c.Origin,
		Kind:          c.Kind,
		Category:      c.Category,
		Status:        c.Status,
		ApprovalState: c.ApprovalState,
		Title:         c.Title,
		Body:          c.Body,
		ReporterRef:   c.ReporterRef,
		Place: casePlace{
			ScreenID:    c.ScreenID,
			FeatureID:   c.FeatureID,
			Environment: c.Environment,
			Version:     c.Version,
			URL:         c.URL,
		},
		Fingerprint: c.Fingerprint,
		PromisedDue: formatDate(c.PromisedDue),
		HoldUntil:   formatDate(c.HoldUntil),
		ClosedAt:    c.ClosedAt,
		DuplicateOf: c.DuplicateOf,
		LegacyRef:   c.LegacyRef,
		CreatedAt:   c.CreatedAt,
		UpdatedAt:   c.UpdatedAt,
		People:      c.People,
	}
}

func formatDate(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(dateLayout)
}

// splitCasePath は /v1/cases/ の後ろを分ける。
//
// 返すのは番号と、その下の名前（people / replies / links / attachments / reads）と、
// さらにその下の識別子。無いところは空。
func splitCasePath(path string) (number, sub, id string, ok bool) {
	rest := strings.TrimPrefix(path, "/v1/cases/")
	if rest == "" || rest == path {
		return "", "", "", false
	}
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" {
			return "", "", "", false
		}
	}
	switch len(parts) {
	case 1:
		return parts[0], "", "", true
	case 2:
		return parts[0], parts[1], "", true
	case 3:
		return parts[0], parts[1], parts[2], true
	default:
		return "", "", "", false
	}
}

// handleCaseItem は /v1/cases/... を振り分ける。
//
// 知らない名前の下の口は、method を見ずに「無い」で返す。405 を返すと、
// その名前の口が在ることだけが分かる。
func (s *Server) handleCaseItem(w http.ResponseWriter, r *http.Request) {
	number, sub, id, ok := splitCasePath(r.URL.Path)
	if !ok {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	switch sub {
	case "":
		switch r.Method {
		case http.MethodGet:
			s.handleGetCase(w, r, number)
		case http.MethodPatch:
			s.handlePatchCase(w, r, number)
		default:
			respond.Error(w, http.StatusMethodNotAllowed, respond.InvalidRequest)
		}
	case subPeople, subReplies, subLinks, subReads:
		// この 4 つは下に識別子を持たない。/people/9 のような道は「無い」で返す。
		if id != "" {
			respond.Error(w, http.StatusNotFound, errNotFound)
			return
		}
		s.postOnly(w, r, func() {
			switch sub {
			case subPeople:
				s.handleAddPerson(w, r, number)
			case subReplies:
				s.handleAddReply(w, r, number)
			case subReads:
				s.handleMarkRead(w, r, number)
			default:
				s.handleAddLink(w, r, number)
			}
		})
	case subAttachments:
		s.handleAttachments(w, r, number, id)
	default:
		respond.Error(w, http.StatusNotFound, errNotFound)
	}
}

func (s *Server) postOnly(w http.ResponseWriter, r *http.Request, fn func()) {
	if r.Method != http.MethodPost {
		respond.Error(w, http.StatusMethodNotAllowed, respond.InvalidRequest)
		return
	}
	fn()
}

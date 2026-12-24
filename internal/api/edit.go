// 受け取ったあとの口。
//
//	PATCH /v1/cases/{number}           状態・承認・期限 2 本・担当を変える（返事も一緒に足せる）・知らせを送り直す
//	POST  /v1/cases/{number}/people    同じことに当たった人を 1 人足す
//	POST  /v1/cases/{number}/replies   返事を足す
//	POST  /v1/cases/{number}/links     コミット・文書・URL を足す
//	POST  /v1/cases/{number}/reads     見た人と日時を残す（people.go）
//
// **案件は入れて終わりではない**（設計文書 §3）。状態が変わり、承認が下り、返事を返し、
// 証拠がぶら下がる。口が無ければ、4 本のアプリがそれぞれ違う形で用意することになる。
//
// **どの口も、範囲の外の番号は「無い」と同じに返す。**書けるかどうかで存在が漏れない。
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/ishizakahiroshi/doorpost/oplog"
	"github.com/ishizakahiroshi/doorpost/respond"

	"github.com/ishizakahiroshi/issuepost/internal/notify"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 関連の種類。設計が決めた値で、組織ごとに変わらない（スキーマ側も ENUM）。
const (
	linkCommit = "commit"
	linkDoc    = "doc"
	linkURL    = "url"
)

// 下にぶら下がる口の名前。
const (
	subPeople      = "people"
	subReplies     = "replies"
	subLinks       = "links"
	subAttachments = "attachments"
	subReads       = "reads"
)

// nullable は「書かれなかった」「値が来た」「空にする（null）」の 3 つを区別する。
//
// **区別できないと、保留を解除する操作が書けない。**期限を空へ戻すことと、
// 期限に触らないことが同じ形になり、どちらの意味でも読めてしまう。
type nullable struct {
	set   bool
	null  bool
	value string
}

// UnmarshalJSON は null でも呼ばれる（encoding/json は Unmarshaler を持つ型に対し、
// 入力が null のときも呼ぶと決めてある）。だから 3 つを区別できる。
func (n *nullable) UnmarshalJSON(b []byte) error {
	n.set = true
	if string(b) == "null" {
		n.null = true
		n.value = ""
		return nil
	}
	return json.Unmarshal(b, &n.value)
}

// text は値を指す。書かれていなければ nil。null なら空文字を指す。
func (n nullable) text() *string {
	if !n.set {
		return nil
	}
	v := n.value
	return &v
}

// patchRequest は PATCH /v1/cases/{number} の本文。
//
// 番号・出どころ・題名・本文は変えられない。**台帳は受け取ったものを書き換えない**
// （原則 4）。変えられるのは、受け取ったあとに動くものだけ。種別と区分は、受け取った側が
// 付け直せる（報告した人は、どれに当たるかを知らないことが多い）。前の値は経緯に残る。
type patchRequest struct {
	Kind          nullable `json:"kind"`
	Category      nullable `json:"category"`
	Status        nullable `json:"status"`
	ApprovalState nullable `json:"approval_state"`
	PromisedDue   nullable `json:"promised_due"`
	HoldUntil     nullable `json:"hold_until"`
	// AssigneeRef は担当。null で外す。
	AssigneeRef nullable `json:"assignee_ref"`
	// Reply は一緒に足す返事。書いた人は変えた人。**状態の変更と合わせて、知らせは 1 通になる。**
	Reply nullable `json:"reply"`
	// Resend は最後の知らせを送り直す。**ほかの項目と一緒には書けない。**
	// 新しい道にしないのは、中継の口が道を一覧で通すため（道を増やすと、載せているアプリ全部を直すことになる）。
	Resend bool `json:"resend"`
	// ResendApproval は、承認待ちの案件の「承認をお願いします」を、いま承認できる人へ送り直す。
	// これも、ほかの項目と一緒には書けない。
	ResendApproval bool `json:"resend_approval"`
	// Expected は、変える人の画面に出ていた値（任意）。いまの値と違えば、何も書かずに 409 で断る。
	Expected *expectedRequest `json:"expected"`

	// ActorRef は変えた人。自動で変わるもの（期限切れの繰り上げなど）では空でよい。
	// **身元のヘッダーがあるときは捨てて、ヘッダーの人にする。**
	ActorRef string `json:"actor_ref"`
	// Note は理由。却下の理由などが入り、この変更で残る経緯の行すべてに付く。
	Note string `json:"note"`
}

// expectedRequest は、変える人の画面に出ていた値。書いた項目だけを確かめる。
type expectedRequest struct {
	Kind          nullable `json:"kind"`
	Category      nullable `json:"category"` // 区分の無い案件は空文字
	Status        nullable `json:"status"`
	ApprovalState nullable `json:"approval_state"`
	AssigneeRef   nullable `json:"assignee_ref"` // 担当がいなければ null
}

// decode は形だけを確かめて、台帳へ渡す形にする。
//
// **設定の一覧とは照合しない。**設定から外した種別や状態の案件も残っていて、照合すると、
// その案件だけ付け直せなくなる。
func (e *expectedRequest) decode() (*store.Expected, bool) {
	if e == nil {
		return nil, true
	}
	for _, v := range []nullable{e.Kind, e.Status, e.ApprovalState} {
		if v.null || (v.set && v.value == "") || utf8.RuneCountInString(v.value) > maxShortRunes || !isPrintable(v.value) {
			return nil, false
		}
	}
	if e.Category.null || utf8.RuneCountInString(e.Category.value) > maxCategoryRunes || !isPrintable(e.Category.value) {
		return nil, false
	}
	if e.AssigneeRef.set && !e.AssigneeRef.null && !isRef(e.AssigneeRef.value) {
		return nil, false
	}
	return &store.Expected{
		Kind:          e.Kind.text(),
		Category:      e.Category.text(),
		Status:        e.Status.text(),
		ApprovalState: e.ApprovalState.text(),
		Assignee:      e.AssigneeRef.text(),
	}, true
}

// resendWhat は、送り直しだけの要求で何を送り直すか。
type resendWhat int

const (
	resendNone     resendWhat = iota
	resendNotice              // 報告した側への最後の知らせ
	resendApproval            // 承認できる人へのお願い
)

// handlePatchCase は PATCH /v1/cases/{number}。
func (s *Server) handlePatchCase(w http.ResponseWriter, r *http.Request, number string) {
	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	app := c.app

	ch, resend, status, code := s.decodeChanges(r)
	if code != "" {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", code))
		respond.Error(w, status, code)
		return
	}
	switch resend {
	case resendNotice:
		s.handleResend(w, r, c, number, ch.ActorRef)
		return
	case resendApproval:
		s.handleResendApproval(w, r, c, number, ch.ActorRef)
		return
	}
	// 身元があるときの書き換えは役割で止める（取り決め 1）。
	// 状態・約束した期日・種別・区分は operate、承認と保留の期限は approve、担当は assign。
	var roles []string
	if ch.Status != nil || ch.PromisedDue != nil || ch.Reply != nil || ch.Kind != nil || ch.Category != nil {
		roles = append(roles, RoleOperate)
	}
	if ch.ApprovalState != nil || ch.HoldUntil != nil {
		roles = append(roles, RoleApprove)
	}
	if ch.Assignee != nil {
		roles = append(roles, RoleAssign)
	}
	if !s.require(w, c, roles...) {
		return
	}
	// 種別と区分は、その範囲にあるものだけ（報告を受けるときと同じ）。
	if ch.Kind != nil && !c.scope.HasKind(s.cfg.Kinds, *ch.Kind) {
		respond.Error(w, http.StatusBadRequest, errUnknownKind)
		return
	}
	if ch.Category != nil && !c.scope.HasCategory(*ch.Category) {
		respond.Error(w, http.StatusBadRequest, errUnknownCategory)
		return
	}
	if ch.Kind != nil {
		ch.KindRules = &store.KindRules{
			NeedsApproval: s.cfg.Kinds.NeedsApproval,
			Pending:       s.cfg.Approvals.Initial,
			Free:          s.cfg.Approvals.InitialFree,
			// 承認の要る種別から外すと承認が要らなくなるので、承認できる人にだけ許す。
			MayRelease: !c.id.present || c.id.has(RoleApprove),
		}
	}
	if c.id.present {
		ch.ActorRef = c.id.person
	}
	if ch.Reply != nil && !isRef(ch.ActorRef) {
		// 返事には書いた人が要る（POST replies と同じ）。
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}
	// 「関わった案件だけ」の人は、開けない案件を書き換えられない（「無い」と答える）。
	// 書き換えの応答は案件の全体を返すので、ここで止めないと詳細を読めてしまう。
	if c.involvedOnly() {
		kase, ok, err := s.ledger.GetCase(r.Context(), c.filter(), number)
		if err == nil && ok {
			ok, err = s.canSeeCase(r.Context(), c, kase)
		}
		if err != nil {
			s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
			respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
			return
		}
		if !ok {
			respond.Error(w, http.StatusNotFound, errNotFound)
			return
		}
	}

	got, events, found, err := s.ledger.UpdateCase(r.Context(), c.filter(), number, ch)
	if errors.Is(err, store.ErrApproveRequired) {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errRoleRequired), oplog.Str("role", RoleApprove))
		respond.Error(w, http.StatusForbidden, errRoleRequired)
		return
	}
	if errors.Is(err, store.ErrCaseChanged) {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errCaseChanged))
		respond.Error(w, http.StatusConflict, errCaseChanged)
		return
	}
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if !found {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	s.logger.Print(
		oplog.Str("app", app.Name),
		oplog.Str("op", "patch"),
		oplog.Str("number", got.Number),
		oplog.Str("status", got.Status),
		oplog.Str("approval", got.ApprovalState),
	)
	item := toItem(got, true)
	if c.involvedOnly() && !c.isReporter(got) {
		item.ReporterRef = ""
	}
	respond.JSON(w, http.StatusOK, item)

	if id, ask := s.needsApprovalNow(got, events); ask {
		s.askApproval(c, got.ID, id, ch.ActorRef)
	}

	// 状態・承認・担当が実際に変わったときと、返事を足したときだけ知らせる。期日だけの変更と、
	// いまと同じ値を送られたとき（経緯が残らない）は知らせない。**種別・区分の付け直しと、
	// それに連れて動いた承認も、報告した人には知らせない**（受け取った側の整理で、対応は進んでいない）。
	events = noticeable(events)
	if len(events) > 0 {
		ev := notify.Event{
			CaseID:    got.ID,
			Trigger:   events[0].Type,
			TriggerID: events[0].ID,
			Actor:     ch.ActorRef,
			Text:      ch.Note,
		}
		for _, e := range events {
			if e.Type == store.EventReply {
				// 返事を一緒に足したら、返事の知らせにまとめて 1 通で送る。
				ev.Trigger, ev.TriggerID, ev.Text = notify.TriggerReply, e.ID, *ch.Reply
				continue
			}
			ev.Changes = append(ev.Changes, notify.Change{What: e.Type, From: e.From, To: e.To})
		}
		s.dispatch(ev)
	}
}

// needsApprovalNow は、この変更で承認できる人へお願いするかと、もとになった経緯の行を返す。
//
// お願いするのは、承認待ちになったとき（種別を付けた・承認待ちへ戻した）と、承認待ちのまま
// 終わっていた案件を開き直したとき。終わった案件の種別を後から整えただけなら、決めることが無い。
func (s *Server) needsApprovalNow(got store.Case, events []store.AppliedEvent) (uint64, bool) {
	if got.ApprovalState != s.cfg.Approvals.Initial || s.cfg.Statuses.IsTerminal(got.Status) {
		return 0, false
	}
	for _, e := range events {
		switch e.Type {
		case store.EventApproval:
			return e.ID, true
		case store.EventStatus:
			if s.cfg.Statuses.IsTerminal(e.From) {
				return e.ID, true
			}
		}
	}
	return 0, false
}

// noticeable は、報告した人へ知らせる経緯だけを残す。
func noticeable(events []store.AppliedEvent) []store.AppliedEvent {
	out := make([]store.AppliedEvent, 0, len(events))
	for _, e := range events {
		if e.Type == store.EventKind || e.Type == store.EventCategory || e.Follows {
			continue
		}
		out = append(out, e)
	}
	return out
}

// askApproval は、承認できる人へ「承認をお願いします」を送る。
//
// 誰が承認できるかは、アプリが要求ごとに渡す（[HeaderApprovers]）。渡さないアプリでは送らない。
func (s *Server) askApproval(c *caller, caseID, eventID uint64, actor string) {
	if c.id.approversDropped > 0 {
		s.logger.Print(oplog.Str("app", c.app.Name), oplog.Str("error", "approvers_dropped"), oplog.Int("count", c.id.approversDropped))
	}
	if len(c.id.approvers) == 0 {
		return
	}
	s.dispatch(notify.Event{
		CaseID: caseID, Trigger: notify.TriggerApprovalRequest, TriggerID: eventID,
		Actor: actor, To: c.id.approvers, ToTenant: c.id.tenant,
	})
}

// handleResend は、最後の知らせを送り直す。operate の役割が要る。
//
// 送るのは、報告した側へ最後に知らせた出来事で、結果も同じ出来事の行として残る
// （届けば、前の「送れなかった」は数えなくなる）。承認のお願いは [Server.handleResendApproval]。
func (s *Server) handleResend(w http.ResponseWriter, r *http.Request, c *caller, number, actor string) {
	if !s.require(w, c, RoleOperate) {
		return
	}
	if c.id.present {
		actor = c.id.person
	}
	kase, found, err := s.ledger.GetCase(r.Context(), c.filter(), number)
	var last store.LastNotice
	notified := false
	if err == nil && found {
		last, notified, err = s.ledger.LastNotice(r.Context(), kase.ID)
	}
	switch {
	case err != nil:
		s.logger.Print(oplog.Str("app", c.app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	case !found:
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	case !notified:
		respond.Error(w, http.StatusConflict, errNothingToResend)
		return
	}

	s.logger.Print(oplog.Str("app", c.app.Name), oplog.Str("op", "resend"), oplog.Str("number", kase.Number))
	respond.JSON(w, http.StatusOK, toItem(kase, true))
	s.dispatch(notify.Event{
		CaseID:    kase.ID,
		Trigger:   last.Trigger,
		TriggerID: last.TriggerID,
		Actor:     actor,
		Text:      last.Text,
		Resend:    true,
	})
}

// handleResendApproval は、承認待ちの案件のお願いを、いま承認できる人へ送り直す。
//
// 承認待ちでない・終わっている・承認できる人が渡っていないときは、送る相手がいないので 409。
func (s *Server) handleResendApproval(w http.ResponseWriter, r *http.Request, c *caller, number, actor string) {
	if !s.require(w, c, RoleOperate) {
		return
	}
	if c.id.present {
		actor = c.id.person
	}
	kase, found, err := s.ledger.GetCase(r.Context(), c.filter(), number)
	switch {
	case err != nil:
		s.logger.Print(oplog.Str("app", c.app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	case !found:
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	case kase.ApprovalState != s.cfg.Approvals.Initial, s.cfg.Statuses.IsTerminal(kase.Status), len(c.id.approvers) == 0:
		respond.Error(w, http.StatusConflict, errNothingToResend)
		return
	}
	s.logger.Print(oplog.Str("app", c.app.Name), oplog.Str("op", "resend_approval"), oplog.Str("number", kase.Number))
	respond.JSON(w, http.StatusOK, toItem(kase, true))
	s.askApproval(c, kase.ID, 0, actor)
}

// decodeChanges は本文を読んで検証し、変更の形にする。code が空なら成功。
// resend は送り直しだけの要求で、そのとき変更は空。
//
// **値は設定の一覧に対して検査する**（設計文書 §2）。一覧に無い状態を受けると、
// 誰待ちの集計にも、終端かどうかの判定にも入らない行ができる。
func (s *Server) decodeChanges(r *http.Request) (store.Changes, resendWhat, int, respond.Code) {
	var req patchRequest
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxRequestBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return store.Changes{}, resendNone, http.StatusRequestEntityTooLarge, errBodyTooLong
		}
		return store.Changes{}, resendNone, http.StatusBadRequest, respond.InvalidRequest
	}

	// 状態・承認・種別・区分は空にできない（列が NOT NULL）。null を受けたらそこで弾く。
	if req.Status.null || req.ApprovalState.null || req.Reply.null || req.Kind.null || req.Category.null {
		return store.Changes{}, resendNone, http.StatusBadRequest, respond.InvalidRequest
	}
	if req.Status.set && !s.cfg.Statuses.Has(req.Status.value) {
		return store.Changes{}, resendNone, http.StatusBadRequest, errUnknownStatus
	}
	if req.ApprovalState.set && !s.cfg.Approvals.Has(req.ApprovalState.value) {
		return store.Changes{}, resendNone, http.StatusBadRequest, errUnknownApproval
	}

	for _, d := range []nullable{req.PromisedDue, req.HoldUntil} {
		if d.set && !d.null && !isDate(d.value) {
			return store.Changes{}, resendNone, http.StatusBadRequest, respond.InvalidRequest
		}
	}
	// 保留の解除期限は、承認が保留のときだけ持てる。
	// **同じ要求で承認を保留にするなら通す。**2 回に分けさせると、
	// 1 回目と 2 回目の間に期限の無い保留ができる。
	if req.HoldUntil.set && !req.HoldUntil.null {
		if !req.ApprovalState.set || req.ApprovalState.value != s.cfg.Approvals.Hold {
			return store.Changes{}, resendNone, http.StatusBadRequest, errHoldWithoutHoldState
		}
	}

	if utf8.RuneCountInString(req.ActorRef) > maxRefRunes || !isPrintable(req.ActorRef) ||
		utf8.RuneCountInString(req.Note) > maxNoteRunes {
		return store.Changes{}, resendNone, http.StatusBadRequest, respond.InvalidRequest
	}
	if req.Reply.set {
		if req.Reply.value == "" {
			return store.Changes{}, resendNone, http.StatusBadRequest, respond.InvalidRequest
		}
		if len(req.Reply.value) > maxBodyBytes {
			return store.Changes{}, resendNone, http.StatusRequestEntityTooLarge, errBodyTooLong
		}
	}
	// 担当を外すのは null。空文字を「外す」と読むと、書き損じた値で担当が消える。
	if req.AssigneeRef.set && !req.AssigneeRef.null && !isRef(req.AssigneeRef.value) {
		return store.Changes{}, resendNone, http.StatusBadRequest, respond.InvalidRequest
	}
	expected, ok := req.Expected.decode()
	if !ok {
		return store.Changes{}, resendNone, http.StatusBadRequest, respond.InvalidRequest
	}

	ch := store.Changes{
		Expected:      expected,
		Kind:          req.Kind.text(),
		Category:      req.Category.text(),
		Status:        req.Status.text(),
		ApprovalState: req.ApprovalState.text(),
		PromisedDue:   req.PromisedDue.text(),
		HoldUntil:     req.HoldUntil.text(),
		Assignee:      req.AssigneeRef.text(),
		Reply:         req.Reply.text(),
		ActorRef:      req.ActorRef,
		Note:          req.Note,
	}
	// 終端かどうかを決めるのは設定なので、判定はここで済ませて渡す。
	// closed_at の出し入れは台帳の仕事で、どの語が終端かは台帳の知るところではない。
	if req.Status.set {
		terminal := s.cfg.Statuses.IsTerminal(req.Status.value)
		ch.Terminal = &terminal
	}
	if req.ApprovalState.set {
		hold := req.ApprovalState.value == s.cfg.Approvals.Hold
		ch.Hold = &hold
	}
	if req.Resend || req.ResendApproval {
		if !ch.Empty() || req.Note != "" || req.Expected != nil || (req.Resend && req.ResendApproval) {
			return store.Changes{}, resendNone, http.StatusBadRequest, respond.InvalidRequest
		}
		if req.ResendApproval {
			return ch, resendApproval, 0, ""
		}
		return ch, resendNotice, 0, ""
	}
	if ch.Empty() {
		// 変えるものが 1 つも無い。受けると、何も起きないのに 200 が返る。
		return store.Changes{}, resendNone, http.StatusBadRequest, respond.InvalidRequest
	}
	return ch, resendNone, 0, ""
}

// personRequest は POST /v1/cases/{number}/people の本文。
type personRequest struct {
	ReporterRef string `json:"reporter_ref"`
}

// handleAddPerson は「同じことに当たった人」を 1 人足す。
//
// **2 件目以降の報告は、新しい案件を作らずここへ送る**（設計文書 §3）。
// この件数が優先順位の根拠になる。
//
// 身元のヘッダーがあるときは、ヘッダーの人を足す（本文は無くてよく、書いてあっても捨てる）。
func (s *Server) handleAddPerson(w http.ResponseWriter, r *http.Request, number string) {
	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	app := c.app

	var req personRequest
	if c.id.present {
		if !decodeOptionalBody(r, &req) {
			respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
			return
		}
		req.ReporterRef = c.id.person
	} else if !decodeBody(r, &req) {
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}
	if !isRef(req.ReporterRef) {
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}

	added, found, err := s.ledger.AddPerson(r.Context(), c.filter(), number, req.ReporterRef)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if !found {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	s.logger.Print(
		oplog.Str("app", app.Name),
		oplog.Str("op", "people"),
		oplog.Str("number", number),
		oplog.Bool("added", added),
	)
	// 既に数えられていた人なら 200。どちらも「その人は数えられている」で変わらない。
	respond.JSON(w, createdOr200(added), map[string]bool{"added": added})
}

// replyRequest は POST /v1/cases/{number}/replies の本文。
type replyRequest struct {
	Body      string `json:"body"`
	AuthorRef string `json:"author_ref"`
}

// handleAddReply は返事を 1 件足す。
//
// 身元のヘッダーがあるときは operate の役割が要り、書いた人はヘッダーの人になる。
func (s *Server) handleAddReply(w http.ResponseWriter, r *http.Request, number string) {
	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	app := c.app
	if !s.require(w, c, RoleOperate) {
		return
	}

	var req replyRequest
	if !decodeBody(r, &req) {
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}
	if c.id.present {
		req.AuthorRef = c.id.person
	}
	if req.Body == "" {
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}
	if len(req.Body) > maxBodyBytes {
		respond.Error(w, http.StatusRequestEntityTooLarge, errBodyTooLong)
		return
	}
	if !isRef(req.AuthorRef) {
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}

	id, caseID, found, err := s.ledger.AddReply(r.Context(), c.filter(), number, req.Body, req.AuthorRef)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if !found {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	// **本文は書かない。**返事は報告した人へ向けた文で、運用ログに残す理由が無い。
	s.logger.Print(
		oplog.Str("app", app.Name),
		oplog.Str("op", "reply"),
		oplog.Str("number", number),
	)
	respond.JSON(w, http.StatusCreated, map[string]uint64{"id": id})

	// 届いたかどうかは知らせの側が残す（case_replies.delivered_at）。保存の成否とは分ける。
	s.dispatch(notify.Event{
		CaseID:    caseID,
		Trigger:   notify.TriggerReply,
		TriggerID: id,
		Actor:     req.AuthorRef,
		Text:      req.Body,
	})
}

// linkRequest は POST /v1/cases/{number}/links の本文。
type linkRequest struct {
	Type string `json:"type"`
	Ref  string `json:"ref"`
}

// handleAddLink はコミット・文書・URL を 1 つ足す。
//
// **同じものを 2 回送っても 1 行**（設計文書 §3）。ビルドの仕組みが再実行されるたびに
// 同じコミットが積み上がると、直した証拠が読めなくなる。
func (s *Server) handleAddLink(w http.ResponseWriter, r *http.Request, number string) {
	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	app := c.app
	// 関連は直した側が足すもの。身元があるなら operate の役割が要る。
	if !s.require(w, c, RoleOperate) {
		return
	}

	var req linkRequest
	if !decodeBody(r, &req) {
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}
	switch req.Type {
	case linkCommit, linkDoc, linkURL:
	default:
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}
	if req.Ref == "" || utf8.RuneCountInString(req.Ref) > maxLinkRefRunes {
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}

	id, added, found, err := s.ledger.AddLink(r.Context(), c.filter(), number, req.Type, req.Ref)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if !found {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	s.logger.Print(
		oplog.Str("app", app.Name),
		oplog.Str("op", "link"),
		oplog.Str("number", number),
		oplog.Str("type", req.Type),
		oplog.Bool("added", added),
	)
	respond.JSON(w, createdOr200(added), map[string]any{"id": strconv.FormatUint(id, 10), "added": added})
}

// decodeBody は小さい本文を読む。知らないフィールドは拒否する。
func decodeBody(r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxRequestBytes))
	dec.DisallowUnknownFields()
	return dec.Decode(into) == nil
}

// decodeOptionalBody は、無くてもよい本文を読む。空なら何もしないで通す。
func decodeOptionalBody(r *http.Request, into any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxRequestBytes))
	if err != nil {
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(into) == nil
}

// createdOr200 は、新しく作ったなら 201、既にあったなら 200。
func createdOr200(added bool) int {
	if added {
		return http.StatusCreated
	}
	return http.StatusOK
}

// isDate は YYYY-MM-DD かを見る。時刻もタイムゾーンも受けない。
func isDate(v string) bool {
	_, err := time.ParseInLocation(dateLayout, v, time.UTC)
	return err == nil
}

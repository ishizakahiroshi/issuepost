// 人ごとの口（部品・設計文書 §5 と、知らせ・§8）。
//
//	POST   /v1/cases/{number}/reads        見た人と日時を残す。204
//	GET    /v1/people/me                   ヘッダーの身元をそのまま返す
//	GET    /v1/people/me/unread            未読の数と番号
//	GET    /v1/people/me/notify            受け取りの設定（受け取り先は末尾だけ）
//	PUT    /v1/people/me/notify            受け取りの設定を変える
//	DELETE /v1/people/me/notify            自分で登録した受け取り先を外す
//	POST   /v1/people/me/notify/test       登録した受け取り先へ試しに 1 通送る
//
// **me は身元のヘッダーの人。**me の代わりに人を名指し（/v1/people/{ref}/...）できるのは、
// 範囲が source = ["*"] の運営側の合言葉だけ。名指しのときの顧客は ?tenant= で渡す。
package api

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ishizakahiroshi/doorpost/oplog"
	"github.com/ishizakahiroshi/doorpost/respond"

	"github.com/ishizakahiroshi/issuepost/internal/notify"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// errEndpointNotAllowed は、登録しようとした受け取り先が許されない宛先。
const errEndpointNotAllowed respond.Code = "endpoint_not_allowed"

// endpointNotAllowedMessage は 422 に添える説明。**受け取り先の値そのものは載せない。**
const endpointNotAllowedMessage = "登録できるのは、https で、許可されたホストの決まったパスで始まる宛先だけです。"

// meRef は「ヘッダーの人」を指す道の名前。
const meRef = "me"

// handleMarkRead は POST /v1/cases/{number}/reads。本文は無い。
//
// 部品が詳細を開いたときに呼ぶ。未読の数（[Server.handleUnread]）は、これより後に
// **その人以外**が起こした変更・返事があるかで決まる。
func (s *Server) handleMarkRead(w http.ResponseWriter, r *http.Request, number string) {
	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	if !c.id.present {
		respond.Error(w, http.StatusBadRequest, errPersonRequired)
		return
	}

	// 「関わった案件だけ」の人は、開けない案件に既読を付けられない（「無い」と答える）。
	if c.involvedOnly() {
		kase, ok, err := s.ledger.GetCase(r.Context(), c.readFilter(), number)
		if err == nil && ok {
			ok, err = s.canSeeCase(r.Context(), c, kase)
		}
		if err != nil {
			s.logger.Print(oplog.Str("app", c.app.Name), oplog.Str("error", errLedgerUnavailable))
			respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
			return
		}
		if !ok {
			respond.Error(w, http.StatusNotFound, errNotFound)
			return
		}
	}

	found, err := s.ledger.MarkRead(r.Context(), c.readFilter(), number, c.id.person)
	if err != nil {
		s.logger.Print(oplog.Str("app", c.app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if !found {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// who は人ごとの口が相手にする人。
type who struct {
	person string
	tenant string
	roles  []string
	// filter は未読を数える範囲。
	filter store.Filter
}

// handlePeople は /v1/people/... を振り分ける。
//
// 知らない道は、method も合言葉も見ずに「無い」で返す（/v1/cases/... と同じ）。
func (s *Server) handlePeople(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/people/")
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" {
			respond.Error(w, http.StatusNotFound, errNotFound)
			return
		}
	}
	ref, sub := parts[0], strings.Join(parts[1:], "/")

	var handler func(http.ResponseWriter, *http.Request, who)
	allowed := map[string]bool{}
	switch sub {
	case "":
		allowed[http.MethodGet] = true
		handler = s.handleMe
	case "unread":
		allowed[http.MethodGet] = true
		handler = s.handleUnread
	case "notify":
		allowed[http.MethodGet] = true
		allowed[http.MethodPut] = true
		allowed[http.MethodDelete] = true
		handler = s.handleNotify
	case "notify/test":
		allowed[http.MethodPost] = true
		handler = s.handleNotifyTest
	default:
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}
	if !allowed[r.Method] {
		respond.Error(w, http.StatusMethodNotAllowed, respond.InvalidRequest)
		return
	}

	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	target, status, code := resolveWho(r, c, ref)
	if code != "" {
		s.logger.Print(oplog.Str("app", c.app.Name), oplog.Str("error", code))
		respond.Error(w, status, code)
		return
	}
	handler(w, r, target)
}

// resolveWho は、道の {ref} から相手の人を決める。
func resolveWho(r *http.Request, c *caller, ref string) (who, int, respond.Code) {
	if ref == meRef {
		if !c.id.present {
			return who{}, http.StatusBadRequest, errPersonRequired
		}
		return who{person: c.id.person, tenant: c.id.tenant, roles: c.id.roleList(), filter: c.readFilter()}, 0, ""
	}

	// 人を名指しできるのは運営側の合言葉だけ。アプリの合言葉で他人の設定を読めると、
	// 画面を開いた人が識別子を差し替えるだけで、別の人の受け取り先の末尾が見える。
	if !c.scope.Operator() {
		return who{}, http.StatusForbidden, errOutOfScope
	}
	if !isRef(ref) {
		return who{}, http.StatusBadRequest, respond.InvalidRequest
	}
	q := r.URL.Query()
	for key := range q {
		if key != "tenant" {
			return who{}, http.StatusBadRequest, respond.InvalidRequest
		}
	}
	f := filterFor(c.scope)
	tenant := q.Get("tenant")
	if tenant == "" {
		// 書かなければ範囲から決める（受け口の resolveTenant と同じ）。**空の顧客を黙って使わない。**
		// 範囲が具体的な顧客だけの合言葉で空を使うと、範囲の外（顧客 ""）の人の設定に届く。
		// 範囲に顧客が複数あるなら決められないので、書いてもらう。
		v, ok := c.scope.DefaultTenant()
		if !ok {
			return who{}, http.StatusBadRequest, respond.InvalidRequest
		}
		tenant = v
	} else {
		if utf8.RuneCountInString(tenant) > maxRefRunes || !isPrintable(tenant) {
			return who{}, http.StatusBadRequest, respond.InvalidRequest
		}
		if !c.scope.AllowsTenant(tenant) {
			return who{}, http.StatusForbidden, errOutOfScope
		}
	}
	if tenant != "" {
		f.Tenants = []string{tenant}
	}
	return who{person: ref, tenant: tenant, roles: []string{}, filter: f}, 0, ""
}

// meResponse は GET /v1/people/me の応答。ヘッダーの値を返すだけ。
type meResponse struct {
	Person string   `json:"person"`
	Tenant string   `json:"tenant"`
	Roles  []string `json:"roles"`
}

func (s *Server) handleMe(w http.ResponseWriter, _ *http.Request, p who) {
	respond.JSON(w, http.StatusOK, meResponse{Person: p.person, Tenant: p.tenant, Roles: p.roles})
}

// unreadResponse は GET /v1/people/me/unread の応答。
type unreadResponse struct {
	Unread  int      `json:"unread"`
	Numbers []string `json:"numbers"`
}

// handleUnread は、その人が報告した案件と「同じです」を押した案件のうち、未読のもの。
// **自分の操作では未読にしない**（受入条件 26）。
func (s *Server) handleUnread(w http.ResponseWriter, r *http.Request, p who) {
	numbers, err := s.ledger.Unread(r.Context(), p.filter, p.person)
	if err != nil {
		s.logger.Print(oplog.Str("op", "unread"), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if numbers == nil {
		numbers = []string{}
	}
	respond.JSON(w, http.StatusOK, unreadResponse{Unread: len(numbers), Numbers: numbers})
}

// notifyView は受け取りの設定の応答。**受け取り先は末尾しか返さない**（設計文書 §8）。
type notifyView struct {
	Enabled  bool          `json:"enabled"`
	Endpoint *endpointView `json:"endpoint"`
	Relay    *relayView    `json:"relay"`
}

type endpointView struct {
	Tail        string     `json:"tail"`
	LastStatus  *string    `json:"last_status"`
	LastTriedAt *time.Time `json:"last_tried_at"`
}

type relayView struct {
	LastResult string    `json:"last_result"`
	At         time.Time `json:"at"`
}

func toNotifyView(st store.NotifySettings) notifyView {
	v := notifyView{Enabled: st.Enabled}
	if e := st.Endpoint; e != nil {
		ev := &endpointView{Tail: e.Tail}
		if e.LastStatus != "" {
			status := e.LastStatus
			ev.LastStatus = &status
		}
		if e.LastTriedAt != nil {
			at := e.LastTriedAt.UTC()
			ev.LastTriedAt = &at
		}
		v.Endpoint = ev
	}
	if st.Relay != nil {
		v.Relay = &relayView{LastResult: st.Relay.Result, At: st.Relay.At.UTC()}
	}
	return v
}

// notifyRequest は PUT /v1/people/me/notify の本文。どれも省ける。
type notifyRequest struct {
	Enabled       *bool   `json:"enabled"`
	EndpointURL   *string `json:"endpoint_url"`
	ClearEndpoint *bool   `json:"clear_endpoint"`
}

// notifyErrorBody は 422 の本文。共通の形（ok・error）に、人が読む説明を 1 つ足す。
type notifyErrorBody struct {
	OK      bool         `json:"ok"`
	Error   respond.Code `json:"error"`
	Message string       `json:"message"`
}

func (s *Server) handleNotify(w http.ResponseWriter, r *http.Request, p who) {
	switch r.Method {
	case http.MethodPut:
		var req notifyRequest
		if !decodeBody(r, &req) {
			respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
			return
		}
		clear := req.ClearEndpoint != nil && *req.ClearEndpoint
		if clear && req.EndpointURL != nil {
			// 登録と取り外しを同じ要求で頼まれても、どちらの意味か決まらない。
			respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
			return
		}

		// **書く前にすべて検査する。**受け取り先だけ弾かれて、受け取るかどうかだけが
		// 変わった、という半端な状態を作らない。
		var sealed *store.NewEndpoint
		if req.EndpointURL != nil {
			u, ok := s.cfg.Notify.CheckEndpoint(*req.EndpointURL)
			if !ok {
				// **値そのものはログに書かない。**知っている者が本人あてに送れる値。
				s.logger.Print(oplog.Str("op", "notify_put"), oplog.Str("error", errEndpointNotAllowed))
				respond.JSON(w, http.StatusUnprocessableEntity, notifyErrorBody{
					OK: false, Error: errEndpointNotAllowed, Message: endpointNotAllowedMessage,
				})
				return
			}
			ct, keyID, err := s.cfg.Notify.Seal(u, p.tenant, p.person)
			if err != nil {
				s.logger.Print(oplog.Str("op", "notify_put"), oplog.Str("error", "seal_failed"))
				respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
				return
			}
			sealed = &store.NewEndpoint{Ciphertext: ct, KeyID: keyID, Tail: notify.Tail(u)}
		}

		ctx := r.Context()
		var err error
		if req.Enabled != nil {
			err = s.ledger.SetNotifyEnabled(ctx, p.tenant, p.person, *req.Enabled)
		}
		if err == nil && sealed != nil {
			err = s.ledger.SaveEndpoint(ctx, p.tenant, p.person, *sealed)
		}
		if err == nil && clear {
			err = s.ledger.ClearEndpoint(ctx, p.tenant, p.person)
		}
		if err != nil {
			s.logger.Print(oplog.Str("op", "notify_put"), oplog.Str("error", errLedgerUnavailable))
			respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
			return
		}
		s.logger.Print(
			oplog.Str("op", "notify_put"),
			oplog.Bool("enabled_set", req.Enabled != nil),
			oplog.Bool("endpoint_set", sealed != nil),
			oplog.Bool("endpoint_cleared", clear),
		)
	case http.MethodDelete:
		if err := s.ledger.ClearEndpoint(r.Context(), p.tenant, p.person); err != nil {
			s.logger.Print(oplog.Str("op", "notify_delete"), oplog.Str("error", errLedgerUnavailable))
			respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
			return
		}
	}

	st, err := s.ledger.NotifySettings(r.Context(), p.tenant, p.person)
	if err != nil {
		s.logger.Print(oplog.Str("op", "notify_get"), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	respond.JSON(w, http.StatusOK, toNotifyView(st))
}

// notifyTestResponse は POST /v1/people/me/notify/test の応答。
type notifyTestResponse struct {
	Result string `json:"result"`
}

// handleNotifyTest は登録した受け取り先へ試しに 1 通送る。**待って結果を返す。**
// 本人が「届くか」を確かめる操作なので、ここだけは送り終わるまで待つ。
func (s *Server) handleNotifyTest(w http.ResponseWriter, r *http.Request, p who) {
	if s.notifier == nil {
		respond.JSON(w, http.StatusOK, notifyTestResponse{Result: notify.ResultNotAllowed})
		return
	}
	result, err := s.notifier.SendTest(r.Context(), p.tenant, p.person)
	if err != nil {
		s.logger.Print(oplog.Str("op", "notify_test"), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	s.logger.Print(oplog.Str("op", "notify_test"), oplog.Str("result", result))
	respond.JSON(w, http.StatusOK, notifyTestResponse{Result: result})
}

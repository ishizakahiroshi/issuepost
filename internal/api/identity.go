// 中継の口が付ける身元（設計文書 §4「中継の口」・取り決め 1）。
//
// 部品はブラウザの中で動くが、台帳の合言葉はブラウザへ渡せない。だから各アプリが
// 自分の名前の下に中継の口を置き、そこが合言葉と、ログインの状態から取った身元を付けて
// 台帳へ送る。台帳は、合言葉でアプリを確かめ、身元のヘッダーで「誰の操作か」を知る。
//
//   - X-Issuepost-Person があるとき、本文の reporter_ref・tenant_ref は捨ててヘッダーの値を使う
//   - X-Issuepost-Tenant は合言葉の範囲の中でなければ 403
//   - ヘッダーがあるときの書き換えは役割で止める（状態と返事は operate、承認は approve、担当は assign）
//   - **ヘッダーが無い呼び出し（サーバー同士・既存の使い方）は、今の動きを変えない**
package api

import (
	"net/http"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ishizakahiroshi/doorpost/config"
	"github.com/ishizakahiroshi/doorpost/oplog"
	"github.com/ishizakahiroshi/doorpost/respond"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 身元のヘッダー。中継の口が付け、ブラウザから来たものは中継の口が捨てる。
const (
	HeaderPerson = "X-Issuepost-Person"
	HeaderTenant = "X-Issuepost-Tenant"
	HeaderRoles  = "X-Issuepost-Roles"
)

// 役割。設計が決めた値で、組織ごとに変わらない。誰がどの役割を持つかの名簿は
// アプリ側に残す（設計文書 §5「承認」）。台帳はヘッダーで受け取るだけ。
const (
	RoleApprove = "approve"
	RoleAssign  = "assign"
	RoleOperate = "operate"
)

const (
	// errRoleRequired は、その書き換えに要る役割を、見ている人が持っていない。
	errRoleRequired respond.Code = "role_required"

	// errPersonRequired は、人ごとの口（既読・自分の設定）なのに、誰の操作かが無い。
	errPersonRequired respond.Code = "person_required"
)

// identity は中継の口が付けた身元。present が false なら、ヘッダーの無い呼び出し。
type identity struct {
	present bool
	person  string
	tenant  string
	roles   map[string]bool
}

func (id identity) has(role string) bool { return id.roles[role] }

// roleList は役割を決まった順で返す。無ければ空の配列（null にしない）。
func (id identity) roleList() []string {
	out := make([]string, 0, len(id.roles))
	for r := range id.roles {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// caller は 1 つの要求を出した相手。合言葉で決まるアプリと範囲、ヘッダーで決まる身元。
type caller struct {
	app   *config.App
	scope *Scope
	id    identity
}

// filter は読み書きの範囲。**身元があるときは、その人の顧客に絞る。**
//
// 1 つの合言葉が複数の顧客を持つ中継の口では、合言葉の範囲のままだと、
// 顧客 A の人に顧客 B の案件が見える（受入条件 13）。
//
// **合言葉の範囲に operate_all_tenants があるときだけ、operate の人を絞らない**
// （合言葉の範囲のまま）。運営側が 1 つの会社にいて、どの顧客の案件にも答える構成のための
// 明示の設定で、既定では operate の人も身元の顧客に絞る。operate を顧客側の担当者に
// 渡すアプリで、担当者が他の顧客を読めないようにするため。報告を入れるときの顧客は、
// どちらでも身元の顧客になる（decodeCase）。
func (c *caller) filter() store.Filter {
	f := filterFor(c.scope)
	if c.id.present && !(c.id.has(RoleOperate) && c.scope.OperateAllTenants) {
		f.Tenants = []string{c.id.tenant}
	}
	return f
}

// require は、身元があるときだけ役割を確かめる。ヘッダーの無い呼び出しは今のまま通す。
// 通らなければ応答を書き終えて false を返す。
func (s *Server) require(w http.ResponseWriter, c *caller, roles ...string) bool {
	if !c.id.present {
		return true
	}
	for _, r := range roles {
		if !c.id.has(r) {
			s.logger.Print(oplog.Str("app", c.app.Name), oplog.Str("error", errRoleRequired), oplog.Str("role", r))
			respond.Error(w, http.StatusForbidden, errRoleRequired)
			return false
		}
	}
	return true
}

// authorizeCaller は鍵を見て、身元のヘッダーを読む。返り値が nil なら応答は書き終えている。
func (s *Server) authorizeCaller(w http.ResponseWriter, r *http.Request) *caller {
	app, scope := s.authorize(w, r)
	if scope == nil {
		return nil
	}
	id, status, code := readIdentity(r, scope)
	if code != "" {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", code))
		respond.Error(w, status, code)
		return nil
	}
	return &caller{app: app, scope: scope, id: id}
}

// readIdentity は身元のヘッダーを読む。code が空なら成功。
//
// **人のヘッダーが無いのに顧客や役割のヘッダーがある呼び出しは弾く。**中継の口が人を
// 付け忘れたまま通すと、ヘッダーの無いサーバー同士の呼び出し（役割で止めない）として
// 扱われてしまう。
func readIdentity(r *http.Request, scope *Scope) (identity, int, respond.Code) {
	persons := r.Header.Values(HeaderPerson)
	tenants := r.Header.Values(HeaderTenant)
	roles := r.Header.Values(HeaderRoles)

	if len(persons) == 0 {
		if len(tenants) > 0 || len(roles) > 0 {
			return identity{}, http.StatusBadRequest, errPersonRequired
		}
		return identity{}, 0, ""
	}
	// 同じヘッダーが 2 つあると、どちらが正か決まらない。
	if len(persons) > 1 || len(tenants) > 1 || len(roles) > 1 {
		return identity{}, http.StatusBadRequest, respond.InvalidRequest
	}

	id := identity{present: true, person: strings.TrimSpace(persons[0]), roles: map[string]bool{}}
	if !isRef(id.person) {
		return identity{}, http.StatusBadRequest, errPersonRequired
	}

	tenant := ""
	if len(tenants) == 1 {
		tenant = strings.TrimSpace(tenants[0])
	}
	if tenant != "" {
		if utf8.RuneCountInString(tenant) > maxRefRunes || !isPrintable(tenant) {
			return identity{}, http.StatusBadRequest, respond.InvalidRequest
		}
		if !scope.AllowsTenant(tenant) {
			return identity{}, http.StatusForbidden, errOutOfScope
		}
		id.tenant = tenant
	} else {
		// 顧客を付けないアプリ（分かれていない・1 つに決まっている）は、範囲から決める。
		// 範囲に顧客が複数あるのに付いていなければ、どれか決められない。
		v, ok := scope.DefaultTenant()
		if !ok {
			return identity{}, http.StatusBadRequest, respond.InvalidRequest
		}
		id.tenant = v
	}

	if len(roles) == 1 {
		for _, part := range strings.Split(roles[0], ",") {
			role := strings.TrimSpace(part)
			if role == "" {
				continue
			}
			switch role {
			case RoleApprove, RoleAssign, RoleOperate:
				id.roles[role] = true
			default:
				// 知らない役割を黙って捨てない。綴りの違いで権限が消えたことに気づけなくなる。
				return identity{}, http.StatusBadRequest, respond.InvalidRequest
			}
		}
	}
	return id, 0, ""
}

// isRef は人の識別子として受けられるか（空でない・128 文字以内・制御文字が無い）を見る。
func isRef(v string) bool {
	return v != "" && utf8.RuneCountInString(v) <= maxRefRunes && isPrintable(v)
}

// isPrintable は、改行・制御文字・行や段落の区切り・書く向きを変える文字が無いかを見る。
//
// 識別子と発生場所は、一覧の欄やコマンドの出力の見出しに 1 行で出る。改行があると
// 別の行を装えるし、書く向きを変える文字があると、見えている並びと中身が食い違う。
func isPrintable(v string) bool {
	for _, r := range v {
		if isControlLike(r) {
			return false
		}
	}
	return true
}

// isControlLike は、目に見えないか、見えている並びを変える文字かを見る。
//
// 「見える文字」（文字・記号・数字・句読点・結合文字・空白）以外をすべて断る。
// 改行・制御文字・行や段落の区切り・書く向きを変える文字に加え、幅の無い空白（U+200B）・
// 向きの印（U+200E・U+061C）・BOM（U+FEFF）・タグ文字（U+E0000 台）・私用の文字・
// 割り当ての無い文字も入る。**危ない文字を 1 つずつ数え上げる形にしない。**
// 数え忘れた文字が、見出しに 1 行で出る欄へそのまま通る。
func isControlLike(r rune) bool {
	return !unicode.IsGraphic(r) || r == utf8.RuneError
}

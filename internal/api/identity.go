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
	// HeaderReadTenants は、その人が読んでよい顧客（自分の顧客のほか）。カンマ区切り。
	// 読むとき（一覧・詳細・添付・既読・未読）だけ広げ、書くときは自分の顧客のまま。
	HeaderReadTenants = "X-Issuepost-Read-Tenants"
	// HeaderApprovers は、案件が承認待ちになったときに知らせる人。カンマ区切り。
	// 承認できる人の名簿はアプリが持つ（設計文書 §5「承認」）ので、台帳は覚えず、書くたびに受け取る。
	HeaderApprovers = "X-Issuepost-Approvers"
)

// maxReadTenants は、読んでよい顧客として受け付ける数の上限。
const maxReadTenants = 100

// maxApprovers は、承認待ちを知らせる人として受け付ける数の上限。
const maxApprovers = 50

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
	// readTenants は、自分の顧客のほかに読んでよい顧客（範囲の中だけ・重なりなし）。
	readTenants []string
	// approvers は、承認待ちになったときに知らせる人（重なりなし）。付いていなければ知らせない。
	approvers []string
	// approversDropped は、形が違うか上限を超えたので宛先に入れなかった数。
	approversDropped int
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
//
// これは**書くときの範囲**。読むときは [caller.readFilter] を使う。
func (c *caller) filter() store.Filter {
	f := filterFor(c.scope)
	if c.id.present && !(c.id.has(RoleOperate) && c.scope.OperateAllTenants) {
		f.Tenants = []string{c.id.tenant}
	}
	if c.involvedOnly() {
		f.Origins = []string{originHuman}
	}
	return f
}

// readFilter は**読むときの範囲**（一覧・詳細・添付を開く・既読・未読）。
//
// 書くときの範囲（[caller.filter]）に、中継の口が X-Issuepost-Read-Tenants で渡した顧客を足す。
// 管理者が自分の会社のほかに、許された会社の案件も読む（書くのは自分の会社だけ）アプリのため。
// 渡す顧客は readIdentity が範囲の中であることを確かめている。
func (c *caller) readFilter() store.Filter {
	f := c.filter()
	if !c.id.present || len(c.id.readTenants) == 0 || len(f.Tenants) == 0 {
		return f
	}
	seen := map[string]bool{}
	tenants := make([]string, 0, len(f.Tenants)+len(c.id.readTenants))
	for _, t := range append(append([]string{}, f.Tenants...), c.id.readTenants...) {
		if !seen[t] {
			seen[t] = true
			tenants = append(tenants, t)
		}
	}
	f.Tenants = tenants
	return f
}

// involvedOnly は、この呼び出しが「関わった案件だけ」の見せ方になるかを返す。
// 合言葉の範囲に involved_only があり、身元があり、operate を持たない人。
func (c *caller) involvedOnly() bool {
	return c.id.present && c.scope.InvolvedOnly && !c.id.has(RoleOperate)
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
	if id.approversDropped > 0 {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", "approvers_dropped"), oplog.Int("count", id.approversDropped))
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
	reads := r.Header.Values(HeaderReadTenants)
	approvers := r.Header.Values(HeaderApprovers)

	if len(persons) == 0 {
		if len(tenants) > 0 || len(roles) > 0 || len(reads) > 0 || len(approvers) > 0 {
			return identity{}, http.StatusBadRequest, errPersonRequired
		}
		return identity{}, 0, ""
	}
	// 同じヘッダーが 2 つあると、どちらが正か決まらない。
	if len(persons) > 1 || len(tenants) > 1 || len(roles) > 1 || len(reads) > 1 || len(approvers) > 1 {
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

	// 読んでよい顧客。どれも範囲の中でなければ 403（顧客のヘッダーと同じ）。
	if len(reads) == 1 {
		seen := map[string]bool{id.tenant: true}
		for _, part := range strings.Split(reads[0], ",") {
			t := strings.TrimSpace(part)
			if t == "" || seen[t] {
				continue
			}
			if utf8.RuneCountInString(t) > maxRefRunes || !isPrintable(t) {
				return identity{}, http.StatusBadRequest, respond.InvalidRequest
			}
			if !scope.AllowsTenant(t) {
				return identity{}, http.StatusForbidden, errOutOfScope
			}
			seen[t] = true
			id.readTenants = append(id.readTenants, t)
			if len(id.readTenants) > maxReadTenants {
				return identity{}, http.StatusBadRequest, respond.InvalidRequest
			}
		}
	}

	// 承認待ちを知らせる人。**権限を与えない、ただの宛先**なので、1 人の形が違うときや人数が
	// 上限を超えたときに要求ごと断らない（断ると、宛先のせいで報告そのものが受け付けられなくなる）。
	if len(approvers) == 1 {
		seen := map[string]bool{}
		for _, part := range strings.Split(approvers[0], ",") {
			p := strings.TrimSpace(part)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			if !isRef(p) || len(id.approvers) >= maxApprovers {
				id.approversDropped++
				continue
			}
			id.approvers = append(id.approvers, p)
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

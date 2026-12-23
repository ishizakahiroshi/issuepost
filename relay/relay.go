// Package relay は、アプリが自分の名前の下に置く「中継の口」（設計文書 §4）。
//
// 台帳の部品（§5）はブラウザの中で動くが、台帳の合言葉はブラウザへ渡せない。
// だからアプリは同じドメインの下（例 /kaizen）にこの口を置く。部品はここへ、台帳と同じ
// パス（/kaizen/v1/...）で送る。この口は先頭の /kaizen を外して台帳へ送り、次を付ける。
//
//   - Authorization: Bearer <合言葉>（アプリのサーバーの設定から。ブラウザには一度も出さない）
//   - X-Issuepost-Person / X-Issuepost-Tenant / X-Issuepost-Roles / X-Issuepost-Read-Tenants
//     （アプリのログインの状態から）
//
// **ブラウザから来た X-Issuepost-*・Authorization・Cookie は台帳へ送らない。**送るヘッダーは
// 決まった数個だけ（並べた以外は送らない方式）。本文は読み替えない。本文に書かれた人の欄
// （reporter_ref・actor_ref・author_ref など）は、身元のヘッダーがあるときに台帳が捨てて
// ヘッダーの人に置き換える。
//
// **書き込み（GET・HEAD 以外）は、よそのサイトから来ていないことを確かめてから通す。**
// 人を決めるのはアプリのログイン（Cookie）なので、確かめないと、よそのページがログイン中の
// 人として書き込める。Sec-Fetch-Site が same-origin（無いブラウザでは Origin がアプリ自身）で、
// X-Requested-With: issuepost があり、本文が JSON（添付だけは multipart）のときだけ通す。
//
// この口がしてよいのは、決まった口だけを通すことと、大きさの上限で止めることだけ。
// 中身を読み替えたり、溜めて後で送ったりはしない（§3「送れなかったとき」）。
//
//	h, err := relay.New(relay.Config{
//		LedgerURL: "https://ledger.example.com",
//		Token:     os.Getenv("ISSUEPOST_TOKEN"),
//		Base:      "/kaizen",
//		Identify:  func(r *http.Request) (relay.Identity, error) { ... },
//	})
//	mux.Handle("/kaizen/", h)
package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// 身元のヘッダー。台帳（internal/api）と同じ名前。
const (
	HeaderPerson = "X-Issuepost-Person"
	HeaderTenant = "X-Issuepost-Tenant"
	HeaderRoles  = "X-Issuepost-Roles"
	// HeaderReadTenants は、その人が自分の顧客のほかに読んでよい顧客（カンマ区切り）。
	HeaderReadTenants = "X-Issuepost-Read-Tenants"
	// HeaderApprovers は、案件が承認待ちになったときに台帳が知らせる人（カンマ区切り）。
	HeaderApprovers = "X-Issuepost-Approvers"
)

// 役割。誰がどれを持つかはアプリが決める（名簿は台帳へ写さない）。
const (
	RoleApprove = "approve" // 承認できる
	RoleAssign  = "assign"  // 担当を変えられる
	RoleOperate = "operate" // 状態・返事を書ける
)

const (
	// DefaultMaxBodyBytes は本文の上限の既定。画像 1 枚（10MB）と multipart の余白。
	DefaultMaxBodyBytes = 11 << 20
	// DefaultTimeout は台帳へ送る 1 回の待ち時間の既定。
	DefaultTimeout = 30 * time.Second
)

// Identity は見ている人。アプリのログインの状態から作る。
type Identity struct {
	// Person はその人の識別子。空なら「ログインしていない」として 401 を返す。
	Person string
	// Tenant はその人の顧客の識別子。顧客で分かれていないアプリは空。
	Tenant string
	// Roles は approve・assign・operate の部分集合。
	Roles []string
	// ReadTenants は、自分の顧客のほかに読んでよい顧客。空なら自分の顧客だけ。
	// 台帳は、一覧・詳細・添付を開く・既読・未読でだけ広げ、書くときは Tenant のまま。
	// どれも台帳の合言葉の範囲の中でなければ、台帳が 403 を返す。
	ReadTenants []string
	// Approvers は、このアプリで承認できる人の識別子。案件が承認待ちになったとき、台帳が
	// 「承認をお願いします」を送る。**役割は与えない**（宛先だけ）。空なら送らない。50 人まで。
	// 使うのは報告と案件の変更だけなので、ほかの要求では引かなくてよい。
	Approvers []string
}

// Config は中継の口の設定。
type Config struct {
	// LedgerURL は台帳の入口（例 https://ledger.example.com）。後ろに /v1/... を付けて送る。
	LedgerURL string
	// Token はこのアプリの台帳の合言葉。**ブラウザへは一度も出さない。**
	Token string
	// Base は部品が送ってくるパスの先頭（例 /kaizen）。空なら先頭を外さない。
	Base string
	// Identify はアプリのログインの状態から見ている人を返す。エラーなら 401。
	// **ブラウザが送ってきた値（ヘッダー・本文・問い合わせ文字列）から作らない。**
	Identify func(*http.Request) (Identity, error)
	// AllowedOrigins はアプリ自身の起点（例 https://app-one.example.com）。
	// Sec-Fetch-Site を送らないブラウザからの書き込みは、Origin がこのどれかと一致したときだけ通す。
	// 空なら、Sec-Fetch-Site: same-origin の書き込みだけを通す。
	AllowedOrigins []string
	// MaxBodyBytes は本文の上限。0 なら DefaultMaxBodyBytes。
	MaxBodyBytes int64
	// Timeout は台帳へ送る 1 回の待ち時間。0 なら DefaultTimeout。
	Timeout time.Duration
	// Transport は台帳へ送る経路。nil なら既定。
	Transport http.RoundTripper
	// Names は、人の識別子（報告した人・担当・返事を書いた人）を表示名へ引く。任意。
	// 部品は GET <Base>/v1/names?refs=a,b で呼ぶ。**台帳へは送らず、この関数が答える**
	// （台帳は名簿を持たない。名前を知っているのはアプリだけ）。
	// 返すのは、id の人に見せてよい人の名前だけにする（引けない・見せない識別子は入れない）。
	// 頼まれていない識別子を返しても、口の側で捨てる。nil なら口は 404（部品は識別子をそのまま出す）。
	Names func(r *http.Request, id Identity, refs []string) (map[string]string, error)
}

// NamesPath は、アプリ自身が答える「識別子 → 表示名」の口（Base を外した形）。
const NamesPath = "v1/names"

// MaxNameRefs は、名前の口が 1 回に受ける識別子の数の上限。
const MaxNameRefs = 200

// maxNameRefLen は、名前の口が受ける識別子 1 つの長さの上限（バイト）。
const maxNameRefLen = 128

// route は通してよい口 1 つ。public はログインしていなくても通す（部品のファイルだけ）。
// multipart は本文に multipart/form-data を許す（添付の口だけ）。
type route struct {
	method    string
	segments  []string // "{n}" は案件番号 1 つに当たる
	public    bool
	multipart bool
}

// routes は部品が使う口の一覧（取り決め 2 と、既存の口のうち部品が使うもの）。
// **ここに無い口は通さない。**関連（links）・添付の削除・人の名指し（/v1/people/{ref}）・
// 生きているか（health）は、部品が使わないので通さない。
var routes = []route{
	{http.MethodGet, seg("v1/component.js"), true, false},
	{http.MethodHead, seg("v1/component.js"), true, false},
	{http.MethodGet, seg("v1/component.css"), true, false},
	{http.MethodHead, seg("v1/component.css"), true, false},
	{http.MethodGet, seg("v1/vocab"), false, false},
	{http.MethodGet, seg("v1/cases"), false, false},
	{http.MethodPost, seg("v1/cases"), false, false},
	{http.MethodGet, seg("v1/cases/{n}"), false, false},
	{http.MethodPatch, seg("v1/cases/{n}"), false, false},
	{http.MethodPost, seg("v1/cases/{n}/people"), false, false},
	{http.MethodPost, seg("v1/cases/{n}/replies"), false, false},
	{http.MethodPost, seg("v1/cases/{n}/attachments"), false, true},
	{http.MethodGet, seg("v1/cases/{n}/attachments/{id}"), false, false},
	{http.MethodPost, seg("v1/cases/{n}/reads"), false, false},
	{http.MethodGet, seg("v1/people/me"), false, false},
	{http.MethodGet, seg("v1/people/me/unread"), false, false},
	{http.MethodGet, seg("v1/people/me/notify"), false, false},
	{http.MethodPut, seg("v1/people/me/notify"), false, false},
	{http.MethodPost, seg("v1/people/me/notify/test"), false, false},
}

// RequestedWith は部品がすべての要求に付ける X-Requested-With の値。
// よそのサイトのページは、事前確認（preflight）なしにこのヘッダーを付けられない。
// **台帳へは送らない**（送るヘッダーの一覧に入れていない）。
const RequestedWith = "issuepost"

func seg(p string) []string { return strings.Split(p, "/") }

// forwardRequestHeaders はブラウザから台帳へ渡すヘッダー。**これ以外は渡さない。**
var forwardRequestHeaders = []string{"Content-Type", "Accept", "If-None-Match"}

// forwardResponseHeaders は台帳からブラウザへ返すヘッダー。Set-Cookie などは返さない。
// Content-Disposition・Content-Security-Policy・Cross-Origin-Resource-Policy は添付を開く口のため
// （画像は inline、それ以外は attachment で保存させ、どちらもアプリの画面として動かないよう
// sandbox を付け、よそのサイトから読ませない形で返す）。
var forwardResponseHeaders = []string{
	"Content-Type", "ETag", "Cache-Control", "Last-Modified",
	"Content-Disposition", "Content-Security-Policy", "Cross-Origin-Resource-Policy",
}

// エラーの語。台帳の応答と同じ形（{"ok":false,"error":"..."}）で返す。
const (
	errNotFound          = "not_found"
	errBadRequest        = "invalid_request"
	errNotSignedIn       = "not_signed_in"
	errTooLarge          = "request_too_large"
	errLedgerUnreachable = "ledger_unreachable"
	errLedgerTimeout     = "ledger_timeout"
	errIdentityInvalid   = "identity_invalid"
	errCrossSite         = "cross_site_request"
	errMediaType         = "unsupported_media_type"
	errNamesUnavailable  = "names_unavailable"
)

type handler struct {
	ledger   *url.URL
	token    string
	base     string
	origins  map[string]bool
	identify func(*http.Request) (Identity, error)
	maxBody  int64
	timeout  time.Duration
	client   *http.Client
	names    func(*http.Request, Identity, []string) (map[string]string, error)
}

// New は中継の口を作る。設定が足りなければエラーを返す（穴の空いた口を作らない）。
func New(cfg Config) (http.Handler, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.LedgerURL), "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("relay: LedgerURL が URL として読めない")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		// 合言葉を平文で流さない。同じホストの中だけは許す。
		return nil, fmt.Errorf("relay: LedgerURL は https にする")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, fmt.Errorf("relay: Token が空")
	}
	if cfg.Identify == nil {
		return nil, fmt.Errorf("relay: Identify が無い")
	}
	if cfg.Base != "" && (!strings.HasPrefix(cfg.Base, "/") || strings.HasSuffix(cfg.Base, "/")) {
		return nil, fmt.Errorf("relay: Base は / で始まり / で終わらない形にする（例 /kaizen）")
	}
	if cfg.MaxBodyBytes < 0 || cfg.Timeout < 0 {
		return nil, fmt.Errorf("relay: MaxBodyBytes と Timeout は 0 以上にする")
	}
	origins := make(map[string]bool, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		norm, ok := normalizeOrigin(o)
		if !ok {
			return nil, fmt.Errorf("relay: AllowedOrigins は https://host[:port] の形だけを書く")
		}
		origins[norm] = true
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody == 0 {
		maxBody = DefaultMaxBodyBytes
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	transport := cfg.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &handler{
		ledger:   u,
		token:    cfg.Token,
		base:     cfg.Base,
		origins:  origins,
		identify: cfg.Identify,
		maxBody:  maxBody,
		timeout:  timeout,
		names:    cfg.Names,
		client: &http.Client{
			Transport: transport,
			// 転送を追わない。追った先は台帳とは限らず、合言葉を付けたまま送ることになる。
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 符号にした区切り（%2F など）を含む道は通さない。外した先で別の道に読まれうる。
	if r.URL.RawPath != "" {
		writeError(w, http.StatusNotFound, errNotFound)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, h.base+"/")
	if !ok {
		writeError(w, http.StatusNotFound, errNotFound)
		return
	}
	// 名前の口はアプリが答える。台帳へは送らない。
	if r.Method == http.MethodGet && rest == NamesPath {
		h.serveNames(w, r)
		return
	}
	rt := match(r.Method, rest)
	if rt == nil {
		writeError(w, http.StatusNotFound, errNotFound)
		return
	}

	// 書き込みは、よそのサイトから来ていないことを確かめてから。
	// **人を決めるのはアプリのログイン（Cookie）なので、確かめないと、よそのページが
	// ログイン中の人として書き込める。**身元を引く前・台帳へ送る前に止める。
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if status, code := h.checkWrite(r, rt); code != "" {
			writeError(w, status, code)
			return
		}
	}

	var id Identity
	if !rt.public {
		got, err := h.identify(r)
		if err != nil || strings.TrimSpace(got.Person) == "" {
			writeError(w, http.StatusUnauthorized, errNotSignedIn)
			return
		}
		if !headerSafe(got.Person) || !headerSafe(got.Tenant) {
			writeError(w, http.StatusInternalServerError, errIdentityInvalid)
			return
		}
		for _, role := range got.Roles {
			if !headerSafe(role) || strings.Contains(role, ",") {
				writeError(w, http.StatusInternalServerError, errIdentityInvalid)
				return
			}
		}
		for _, t := range got.ReadTenants {
			if !headerSafe(t) || strings.Contains(t, ",") {
				writeError(w, http.StatusInternalServerError, errIdentityInvalid)
				return
			}
		}
		id = got
	}

	body, ok := h.readBody(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()
	target := *h.ledger
	target.Path = h.ledger.Path + "/" + rest
	target.RawQuery = r.URL.RawQuery
	out, err := http.NewRequestWithContext(ctx, r.Method, target.String(), bodyReader(body))
	if err != nil {
		writeError(w, http.StatusBadGateway, errLedgerUnreachable)
		return
	}
	for _, name := range forwardRequestHeaders {
		if v := r.Header.Get(name); v != "" {
			out.Header.Set(name, v)
		}
	}
	out.Header.Set("Authorization", "Bearer "+h.token)
	if !rt.public {
		out.Header.Set(HeaderPerson, strings.TrimSpace(id.Person))
		if t := strings.TrimSpace(id.Tenant); t != "" {
			out.Header.Set(HeaderTenant, t)
		}
		out.Header.Set(HeaderRoles, strings.Join(id.Roles, ","))
		var reads []string
		for _, t := range id.ReadTenants {
			if t = strings.TrimSpace(t); t != "" {
				reads = append(reads, t)
			}
		}
		if len(reads) > 0 {
			out.Header.Set(HeaderReadTenants, strings.Join(reads, ","))
		}
		// 承認できる人はただの宛先なので、送れない値が混じっていても要求は止めず、その人だけを外す。
		if mayAskApproval(r.Method, rest) {
			if list := approverList(id.Approvers); list != "" {
				out.Header.Set(HeaderApprovers, list)
			}
		}
	}

	res, err := h.client.Do(out)
	if err != nil {
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			writeError(w, http.StatusGatewayTimeout, errLedgerTimeout)
			return
		}
		writeError(w, http.StatusBadGateway, errLedgerUnreachable)
		return
	}
	defer func() { _ = res.Body.Close() }()

	// 304（部品のファイルが変わっていない）以外の転送は、台帳の応答として扱わない。
	if res.StatusCode >= 300 && res.StatusCode < 400 && res.StatusCode != http.StatusNotModified {
		writeError(w, http.StatusBadGateway, errLedgerUnreachable)
		return
	}
	for _, name := range forwardResponseHeaders {
		if v := res.Header.Get(name); v != "" {
			w.Header().Set(name, v)
		}
	}
	if !rt.public {
		// 人ごとの応答（自分の設定・未読・一覧）は、間の共有キャッシュに残させない。
		// 台帳が何も付けなくても、アプリの前に CDN や共有キャッシュがあると、
		// ある人の応答が別の人へ返りうる。
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Vary", "Cookie")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
}

// serveNames は名前の口（GET <Base>/v1/names?refs=a,b）に答える。
//
// 答えるのはアプリの Names。**台帳へは送らない**（台帳は名簿を持たない）。
// ログインしていなければ 401。識別子が多すぎる・形が読めなければ 400。
// Names が頼まれていない識別子や空の名前を返しても、ここで捨てる（よけいな名簿を出さない）。
func (h *handler) serveNames(w http.ResponseWriter, r *http.Request) {
	if h.names == nil {
		writeError(w, http.StatusNotFound, errNotFound)
		return
	}
	id, err := h.identify(r)
	if err != nil || strings.TrimSpace(id.Person) == "" {
		writeError(w, http.StatusUnauthorized, errNotSignedIn)
		return
	}
	refs, ok := parseNameRefs(r.URL.Query()["refs"])
	if !ok {
		writeError(w, http.StatusBadRequest, errBadRequest)
		return
	}
	out := make(map[string]string, len(refs))
	if len(refs) > 0 {
		got, err := h.names(r, id, refs)
		if err != nil {
			writeError(w, http.StatusInternalServerError, errNamesUnavailable)
			return
		}
		for _, ref := range refs {
			if name := strings.TrimSpace(got[ref]); name != "" && headerSafe(name) {
				out[ref] = name
			}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "Cookie")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "names": out})
}

// parseNameRefs は refs をカンマで分け、空白を落とし、重なりを除く。
// 上限（MaxNameRefs）を超える・長すぎる・制御文字を含む識別子があれば ok=false。
func parseNameRefs(values []string) ([]string, bool) {
	seen := make(map[string]bool)
	var refs []string
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			ref := strings.TrimSpace(part)
			if ref == "" || seen[ref] {
				continue
			}
			if len(ref) > maxNameRefLen || !headerSafe(ref) {
				return nil, false
			}
			seen[ref] = true
			refs = append(refs, ref)
			if len(refs) > MaxNameRefs {
				return nil, false
			}
		}
	}
	return refs, true
}

// checkWrite は GET・HEAD 以外の要求を確かめる（取り決め 1「よそのサイトからの書き込みを通さない」）。
// 3 つがそろったときだけ通す。code が空なら通す。
//
//  1. Sec-Fetch-Site が same-origin。このヘッダーが無いブラウザでは、Origin がアプリ自身と一致。
//     どちらも無ければ断る
//  2. X-Requested-With: issuepost がある
//  3. Content-Type が application/json。添付の口だけは multipart/form-data
func (h *handler) checkWrite(r *http.Request, rt *route) (int, string) {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		if !strings.EqualFold(site, "same-origin") {
			return http.StatusForbidden, errCrossSite
		}
	} else {
		origin, ok := normalizeOrigin(r.Header.Get("Origin"))
		if !ok || !h.origins[origin] {
			return http.StatusForbidden, errCrossSite
		}
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Requested-With")), RequestedWith) {
		return http.StatusForbidden, errCrossSite
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch {
	case err != nil:
		return http.StatusUnsupportedMediaType, errMediaType
	case mediaType == "application/json":
	case mediaType == "multipart/form-data" && rt.multipart:
	default:
		return http.StatusUnsupportedMediaType, errMediaType
	}
	return 0, ""
}

// normalizeOrigin は起点を比べる形（小文字の scheme://host[:port]、既定のポートは書かない）にする。
func normalizeOrigin(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" || v == "null" {
		return "", false
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && isLoopback(u.Hostname())) {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host, true
}

// readBody は本文を上限まで読む。超えたら 413 を返し、台帳へは送らない。
func (h *handler) readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Body == nil || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil, true
	}
	if r.ContentLength > h.maxBody {
		writeError(w, http.StatusRequestEntityTooLarge, errTooLarge)
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, h.maxBody+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest)
		return nil, false
	}
	if int64(len(b)) > h.maxBody {
		writeError(w, http.StatusRequestEntityTooLarge, errTooLarge)
		return nil, false
	}
	return b, true
}

func bodyReader(b []byte) io.Reader {
	if b == nil {
		return nil
	}
	return bytes.NewReader(b)
}

// match はメソッドと道に合う口を返す。無ければ nil。
// maxApprovers は、承認できる人として送る数の上限（台帳の上限と同じ）。
const maxApprovers = 50

// mayAskApproval は、案件が承認待ちになりうる要求か（報告と、案件の変更）。
func mayAskApproval(method, path string) bool {
	return method == http.MethodPatch || (method == http.MethodPost && path == "v1/cases")
}

// approverList は承認できる人をヘッダーの値にする。送れない値・重なり・上限を超えた分は外す。
func approverList(refs []string) string {
	var out []string
	seen := map[string]bool{}
	for _, p := range refs {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] || !headerSafe(p) || strings.Contains(p, ",") {
			continue
		}
		seen[p] = true
		if out = append(out, p); len(out) == maxApprovers {
			break
		}
	}
	return strings.Join(out, ",")
}

func match(method, path string) *route {
	parts := strings.Split(path, "/")
	for i := range routes {
		rt := &routes[i]
		if rt.method != method || len(rt.segments) != len(parts) {
			continue
		}
		ok := true
		for j, s := range rt.segments {
			if s == "{n}" {
				if !isCaseNumber(parts[j]) {
					ok = false
					break
				}
				continue
			}
			if s == "{id}" {
				if !isAttachmentID(parts[j]) {
					ok = false
					break
				}
				continue
			}
			if s != parts[j] {
				ok = false
				break
			}
		}
		if ok {
			return rt
		}
	}
	return nil
}

// isCaseNumber は案件番号の形（<source>-<seq>）に使える文字だけかを見る。
func isCaseNumber(v string) bool {
	if v == "" || len(v) > 110 || v == "." || v == ".." {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

// isAttachmentID は添付の id の形（1〜20 桁の数字）かを見る。
func isAttachmentID(v string) bool {
	if v == "" || len(v) > 20 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

func headerSafe(v string) bool {
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func isLoopback(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": code})
}

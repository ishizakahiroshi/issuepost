package api

// 台帳の設定。共通部分（待ち受け・鍵・許可 IP）は doorpost が持ち、
// ここには issuepost だけの項目を書く。
//
// **業務固有の語（種別・状態・承認状態）はコードに 1 つも書かない**（設計文書 §2）。
// 値は設定で定義し、受け口はその一覧に対して検査する。一覧に無い値は最初から弾かれる。
//
// 設定ファイルは TOML。鍵と許可 IP と語の一覧が並ぶファイルに「それが何か」を
// 書き残せることが、外部依存 1 本より価値がある。

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ishizakahiroshi/doorpost/config"

	"github.com/ishizakahiroshi/issuepost/internal/blobs"
	"github.com/ishizakahiroshi/issuepost/internal/cleanup"
	"github.com/ishizakahiroshi/issuepost/internal/notify"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// Wildcard は見える範囲の「全部」。
//
// 文字列 1 つで表し、他の値と混ぜて書けない。混ぜられると
// 「全部と、そのうちの 1 つ」という読み方の要らない曖昧さが生まれる。
const Wildcard = "*"

// Config は台帳 1 台ぶんの設定。
type Config struct {
	config.Base

	Database store.Database `toml:"database"`

	// Scopes は合言葉ごとに読める範囲。[[apps]] の name で結ぶ。
	//
	// 設計文書 §4 は [[tokens]] に scope を内包した形で書いてあるが、
	// 鍵・許可 IP・環境名を持つのは doorpost の [[apps]] なので、範囲だけを
	// 別の表として持ち、name で対応させる。1 つのアプリにつき 1 つ必要。
	Scopes []Scope `toml:"scopes"`

	Kinds     Kinds     `toml:"kinds"`
	Statuses  Statuses  `toml:"statuses"`
	Approvals Approvals `toml:"approval_states"`

	Attachments Attachments `toml:"attachments"`

	// Notify は知らせ（設計文書 §8）。**書かなければ送らない。**
	Notify notify.Config `toml:"notify"`

	// Labels は画面に出す言葉。言語ごとに、識別子 1 つにつき 1 つ（設計文書 §2）。
	// **保存するのは識別子で、これは見せ方。**ここに無い言語・識別子は、識別子をそのまま出す
	// （黙って別の言語へ倒さない）。
	Labels map[string]map[string]string `toml:"labels"`

	scopeByApp map[string]*Scope
}

// Scope は 1 つの合言葉が触れる範囲。
//
// source と tenant は必ず配列で書く（設計文書 §4）。片方を文字列、片方を配列に
// すると、読む実装が 2 通りになる。
type Scope struct {
	App    string   `toml:"app"`
	Source []string `toml:"source"`
	Tenant []string `toml:"tenant"`

	// OperateAllTenants は、operate の役割を持つ人に、範囲の全顧客を読ませるか。
	//
	// **既定は読ませない**（身元の顧客だけ）。operate を顧客側の担当者にも渡すアプリで、
	// 担当者が他の顧客の案件と添付を読めてしまわないように、合言葉ごとに明示して有効にする。
	// 有効にするのは、人の識別子が範囲の全顧客で一意なとき（例: グループで共通の社員番号）
	// だけにする。顧客ごとに同じ識別子が別の人を指すと、既読と「自分」の見分けが混ざる。
	OperateAllTenants bool `toml:"operate_all_tenants"`

	// InvolvedOnly は、身元があり operate を持たない人に、関わった案件だけの詳細を見せるか。
	//
	// 関わった案件は、報告した本人か、「同じです」を押した（case_people にいる）案件。
	// それ以外の案件は、一覧に番号・状態・題名だけを出し（開けない印を付ける）、
	// 報告した人・担当・発生した URL を出さない。検知した異常（origin=detected）は一覧にも出さない。
	// **既定は false**（同じ顧客の人は、どの案件の詳細も読める）。
	InvolvedOnly bool `toml:"involved_only"`

	// ShowEnvironment は、部品の一覧に環境の欄と絞り込みを出すか。
	//
	// 1 つの台帳に本番と検証のような複数の環境の案件を並べるアプリで true にする。
	// 選べる環境は [[apps]] の envs。**既定は false**（環境の欄は出ない）。
	ShowEnvironment bool `toml:"show_environment"`

	// Kinds は、このアプリで使う種別（[kinds] values の一部）。**書かなければ全部。**
	//
	// 種別の一覧は全アプリで 1 セットなので、1 つのアプリのために足した種別が、
	// ほかのアプリの窓の選択肢に出ないように、アプリごとに絞る。
	Kinds []string `toml:"kinds"`

	// IntakeKind は、部品の窓が種別と区分を聞かずに報告を受けるときの種別（例: 未分類）。
	//
	// 書くと、窓から種別と区分の欄が消え、報告はこの種別で入る。種別と区分は、
	// 受け取った側（operate の役割の人）が案件を開いて付ける。**既定は聞く。**
	IntakeKind string `toml:"intake_kind"`

	// Categories は、このアプリの中での案件の区分（例: 担当する業務ごと）。
	//
	// 種別（kinds）は全アプリで 1 セットだが、区分はアプリごとに違うので範囲に持つ。
	// 書かなければ、区分の欄は出ず、受け口は区分の付いた報告を断る。
	Categories []string `toml:"categories"`

	// AttachmentDaysAfterClose は、案件が終端になってから添付の実体を消すまでの日数。
	//
	// **既定の 0 は「期限で消さない」。**起点は受け付けた日ではなく closed_at（設計文書 §6）。
	AttachmentDaysAfterClose int `toml:"attachment_days_after_close"`
}

// maxCategoryRunes は区分の識別子の長さの上限（cases.category の列の長さ）。
const maxCategoryRunes = 64

// maxVocabRunes は種別・状態・承認状態の識別子の長さの上限（cases の 3 つの列の長さ）。
const maxVocabRunes = 32

// maxSourceBytes は source の長さの上限（cases.source の列の長さ。ASCII だけ）。
const maxSourceBytes = 100

// isSourceName は、source が表に入る形（ASCII の 100 文字まで。改行などの見えない文字は除く）かを見る。番号の接頭辞にもなる。
func isSourceName(v string) bool {
	for i := 0; i < len(v); i++ {
		if v[i] < ' ' || v[i] > '~' {
			return false
		}
	}
	return v != "" && len(v) <= maxSourceBytes
}

// SourcesClosedToRelay は、中継の口（relay）から案件の詳細・返事・添付を開けない source を返す。
//
// 中継の口が通す案件番号は英数字と「_」「-」「.」だけ（relay の isCaseNumber と docs/relay.md）。
// 番号は <source>-<seq> なので、ほかの文字が入った source の案件は、1 件も開けない。
func (c *Config) SourcesClosedToRelay() []string {
	var out []string
	for i := range c.Scopes {
		src, ok := c.Scopes[i].IntakeSource()
		if !ok || contains(out, src) {
			continue
		}
		if strings.ContainsFunc(src, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("_-.", r)
		}) {
			out = append(out, src)
		}
	}
	return out
}

// maxAttachmentDays は添付の期限に書ける日数の上限。桁の書き間違いを起動時に止める。
const maxAttachmentDays = 3650

// validateOptions は範囲に足した任意の項目を検証する。
func (s *Scope) validateOptions(label string) error {
	if s.AttachmentDaysAfterClose < 0 || s.AttachmentDaysAfterClose > maxAttachmentDays {
		return fmt.Errorf("%s.attachment_days_after_close は 0〜%d にする（0 は期限で消さない）", label, maxAttachmentDays)
	}
	if len(s.Categories) > 0 {
		if err := checkVocabulary(label+".categories", s.Categories, maxCategoryRunes); err != nil {
			return err
		}
	}
	if len(s.Categories) > 0 || s.AttachmentDaysAfterClose > 0 {
		// どちらも「このアプリの案件」に効くので、source が 1 つに決まらない範囲には書けない。
		if _, ok := s.IntakeSource(); !ok {
			return fmt.Errorf("%s の categories と attachment_days_after_close は、source が 1 つの範囲にだけ書ける", label)
		}
	}
	return nil
}

// validateKinds は範囲に書いた種別を、全体の種別の一覧と突き合わせる。
func (s *Scope) validateKinds(label string, kinds Kinds) error {
	if len(s.Kinds) > 0 {
		if err := checkVocabulary(label+".kinds", s.Kinds, maxVocabRunes); err != nil {
			return err
		}
		if err := checkSubset(label+".kinds", s.Kinds, kinds.Values); err != nil {
			return err
		}
	}
	if s.IntakeKind == "" {
		return nil
	}
	if !s.HasKind(kinds, s.IntakeKind) {
		return fmt.Errorf("%s.intake_kind がこの範囲の種別に無い: %s", label, s.IntakeKind)
	}
	if kinds.NeedsApproval(s.IntakeKind) {
		// まだ分けていない報告が、分ける前から承認待ちになる。
		return fmt.Errorf("%s.intake_kind に承認の要る種別は使えない: %s", label, s.IntakeKind)
	}
	if _, ok := s.IntakeSource(); !ok {
		return fmt.Errorf("%s.intake_kind は、source が 1 つの範囲にだけ書ける", label)
	}
	return nil
}

// HasKind は、この範囲で使える種別かを返す。範囲に書いていなければ全体の一覧で見る。
func (s *Scope) HasKind(kinds Kinds, v string) bool {
	if len(s.Kinds) > 0 {
		return contains(s.Kinds, v)
	}
	return kinds.Has(v)
}

// HasCategory は区分が一覧にあるかを返す。
func (s *Scope) HasCategory(v string) bool { return contains(s.Categories, v) }

// Attachments は添付の受け取り方。
//
// **書かなければ添付の口だけが動かない。**置き場が決まっていない間も、
// 案件そのものは受け付けられる（設計文書 §6「添付が入らないことを理由に
// 案件を落とすほうが、損失が大きい」）。
type Attachments struct {
	blobs.Config

	// MaxFileBytes は 1 件の上限。超えたものは切らずに拒否する。
	MaxFileBytes int64 `toml:"max_file_bytes"`
	// TotalLimitBytes は置き場ぜんたいの上限。
	// **当たったら受け付けない。**古いものから押し出さない（§6）。
	TotalLimitBytes int64 `toml:"total_limit_bytes"`
	// MaxFiles は部品の窓が 1 回の報告に付けられる枚数。0 なら既定の 5。
	// 部品へは GET /v1/vocab で渡す（窓の案内に使う数で、受け口は 1 件ずつ受ける）。
	MaxFiles int `toml:"max_files"`
}

// defaultMaxFiles は 1 回の報告に付けられる枚数の既定（取り決め 4）。
const defaultMaxFiles = 5

// maxFilesPerReport は 1 回の報告に付けられる枚数。
func (a Attachments) maxFilesPerReport() int {
	if a.MaxFiles == 0 {
		return defaultMaxFiles
	}
	return a.MaxFiles
}

func (a Attachments) validate() error {
	if err := a.Config.Validate(); err != nil {
		return err
	}
	if a.MaxFiles < 0 || a.MaxFiles > 50 {
		return fmt.Errorf("attachments.max_files は 0〜50 にする（0 は既定の %d）", defaultMaxFiles)
	}
	if !a.Configured() {
		// 置き場を書いていないなら、上限も要らない。
		return nil
	}
	if a.MaxFileBytes <= 0 {
		return fmt.Errorf("attachments.max_file_bytes が空。上限の無い受け口を作らない")
	}
	if a.TotalLimitBytes <= 0 {
		return fmt.Errorf("attachments.total_limit_bytes が空。上限の無い置き場を作らない")
	}
	if a.MaxFileBytes > a.TotalLimitBytes {
		return fmt.Errorf("attachments.max_file_bytes が total_limit_bytes より大きい")
	}
	return nil
}

// Kinds は案件の種別。
type Kinds struct {
	Values           []string `toml:"values"`
	RequiresApproval []string `toml:"requires_approval"`
}

// Statuses は案件の状態。全アプリ・全画面が 1 セットを使う。
type Statuses struct {
	Values   []string `toml:"values"`
	Open     []string `toml:"open"`
	Terminal []string `toml:"terminal"`
	Initial  string   `toml:"initial"`
	// Waiting は「誰待ちか」の対応。状態は進み具合で、誰待ちとは別の軸なので設定で持つ。
	// 受け口は使わないが、同じ設定ファイルを画面が読むので、ここで形だけ検証する。
	Waiting map[string]string `toml:"waiting"`
}

// Approvals は承認状態。
type Approvals struct {
	Values      []string `toml:"values"`
	Initial     string   `toml:"initial"`
	InitialFree string   `toml:"initial_free"`
	// Hold は「保留」を表す識別子。保留の解除期限（hold_until）を持てるのは
	// この状態のときだけ（設計文書 §2）。
	//
	// **どの語が保留かをコードに書かない。**値は組織ごとに差し替えられるので、
	// 受け口が名指しできるのは設定を通したときだけ。書き忘れたら起動しない。
	Hold string `toml:"hold"`
}

// Validate は issuepost が足した項目を検証する。
// 共通部分の検証がすべて通ったあとで config.Decode から呼ばれる。
func (c *Config) Validate() error {
	if err := c.rejectSampleKeys(); err != nil {
		return err
	}
	if err := c.Database.Validate(); err != nil {
		return err
	}
	if err := c.Kinds.validate(); err != nil {
		return err
	}
	if err := c.Statuses.validate(); err != nil {
		return err
	}
	if err := c.Approvals.validate(); err != nil {
		return err
	}
	if err := c.Attachments.validate(); err != nil {
		return err
	}
	if err := c.Notify.Validate(); err != nil {
		return err
	}
	if err := c.validateLabels(); err != nil {
		return err
	}
	return c.indexScopes()
}

// sampleKeyPrefix は、見本の設定（config.example.toml）の合言葉の始まり。
const sampleKeyPrefix = "replace-me"

// rejectSampleKeys は、見本の合言葉のままなら起動を断る。
//
// 見本は公開されているので、1 つでも書き換え忘れると、誰でも知っている値で案件を読み書きできる。
// 長さは足りているので、共通部分の検査は通ってしまう。
func (c *Config) rejectSampleKeys() error {
	for i := range c.Apps {
		for j, k := range c.Apps[i].Keys {
			if strings.HasPrefix(k, sampleKeyPrefix) {
				// 値は出さない。起動失敗のログは人の目に残る。
				return fmt.Errorf("apps[%d](%s).keys[%d] が見本の設定の値のまま。openssl rand -base64 32 などで作った値にする", i, c.Apps[i].Name, j)
			}
		}
	}
	return nil
}

// validateLabels は画面の言葉を検証する。
//
// **一覧に無い識別子の言葉は起動しない。**綴りを間違えた識別子に言葉を付けても、
// その言葉はどこにも出ず、正しい識別子のほうは識別子のまま出る。黙って効かない設定を作らない。
func (c *Config) validateLabels() error {
	known := map[string]bool{}
	for _, list := range [][]string{c.Kinds.Values, c.Statuses.Values, c.Approvals.Values} {
		for _, v := range list {
			known[v] = true
		}
	}
	for _, v := range c.Statuses.Waiting {
		known[v] = true
	}
	// 環境と区分は言葉が無くても動く（識別子のまま出る）。書いたときに綴りの間違いだけを止める。
	for i := range c.Apps {
		for _, v := range c.Apps[i].Envs {
			known[v] = true
		}
	}
	for i := range c.Scopes {
		for _, v := range c.Scopes[i].Categories {
			known[v] = true
		}
	}
	for lang, labels := range c.Labels {
		if !isLangTag(lang) {
			return fmt.Errorf("labels.%s は言語の名前として使えない", lang)
		}
		for id, label := range labels {
			if !known[id] {
				return fmt.Errorf("labels.%s に一覧に無い識別子がある: %s", lang, id)
			}
			if strings.TrimSpace(label) == "" {
				return fmt.Errorf("labels.%s.%s が空", lang, id)
			}
		}
	}
	return nil
}

// Label は識別子を画面の言葉にする。設定に無ければ識別子をそのまま返す。
func (c *Config) Label(lang, id string) string {
	if v, ok := c.Labels[lang][id]; ok {
		return v
	}
	return id
}

// isLangTag は言語の名前（ja・en・pt-BR のような形）かを見る。
func isLangTag(v string) bool {
	if v == "" || len(v) > 16 {
		return false
	}
	for i := 0; i < len(v); i++ {
		ch := v[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' {
			continue
		}
		return false
	}
	return true
}

// indexScopes は合言葉と範囲を突き合わせ、引けるようにする。
//
// **範囲の無いアプリを「全部見える」と読まない。** 書き忘れたら起動しない。
// 空を全許可と読む実装は、書き忘れがそのまま穴になる。
func (c *Config) indexScopes() error {
	byApp := make(map[string]*Scope, len(c.Scopes))
	daysBySource := make(map[string]bool, len(c.Scopes))
	for i := range c.Scopes {
		s := &c.Scopes[i]
		if strings.TrimSpace(s.App) == "" {
			return fmt.Errorf("scopes[%d].app が空", i)
		}
		if byApp[s.App] != nil {
			return fmt.Errorf("scopes[%d].app が重複している: %s", i, s.App)
		}
		if c.AppNamed(s.App) == nil {
			return fmt.Errorf("scopes[%d].app に対応する apps が無い: %s", i, s.App)
		}
		if err := checkRange(fmt.Sprintf("scopes[%d].source", i), s.Source); err != nil {
			return err
		}
		if err := checkRange(fmt.Sprintf("scopes[%d].tenant", i), s.Tenant); err != nil {
			return err
		}
		if err := s.validateOptions(fmt.Sprintf("scopes[%d]", i)); err != nil {
			return err
		}
		if err := s.validateKinds(fmt.Sprintf("scopes[%d]", i), c.Kinds); err != nil {
			return err
		}
		if src, ok := s.IntakeSource(); ok && !isSourceName(src) {
			return fmt.Errorf("scopes[%d].source は ASCII の %d 文字までにする: %q", i, maxSourceBytes, src)
		}
		if src, ok := s.IntakeSource(); ok && s.AttachmentDaysAfterClose > 0 {
			// 同じ source に 2 つの期限があると、どちらで消えるかが並び順で決まってしまう。
			if daysBySource[src] {
				return fmt.Errorf("scopes[%d]: %s の attachment_days_after_close が 2 か所にある", i, src)
			}
			daysBySource[src] = true
		}
		byApp[s.App] = s
	}
	for i := range c.Apps {
		if byApp[c.Apps[i].Name] == nil {
			return fmt.Errorf("apps[%d](%s) に対応する scopes が無い", i, c.Apps[i].Name)
		}
	}
	c.scopeByApp = byApp
	return nil
}

// AttachmentRules は、添付の期限を決めたアプリと日数を返す。期限の無いアプリは入らない。
func (c *Config) AttachmentRules() []cleanup.Rule {
	var out []cleanup.Rule
	for i := range c.Scopes {
		s := &c.Scopes[i]
		if src, ok := s.IntakeSource(); ok && s.AttachmentDaysAfterClose > 0 {
			out = append(out, cleanup.Rule{Source: src, Days: s.AttachmentDaysAfterClose})
		}
	}
	return out
}

// AppNamed は名前でアプリを引く。無ければ nil。
func (c *Config) AppNamed(name string) *config.App {
	for i := range c.Apps {
		if c.Apps[i].Name == name {
			return &c.Apps[i]
		}
	}
	return nil
}

// ScopeFor はアプリの範囲を返す。検証を通った設定では必ず見つかる。
func (c *Config) ScopeFor(name string) *Scope {
	return c.scopeByApp[name]
}

func checkRange(label string, values []string) error {
	if len(values) == 0 {
		return fmt.Errorf("%s が空。空のリストは「全部」ではない", label)
	}
	seen := make(map[string]bool, len(values))
	wild := false
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s に空の要素がある", label)
		}
		if seen[v] {
			return fmt.Errorf("%s に重複がある: %s", label, v)
		}
		seen[v] = true
		if v == Wildcard {
			wild = true
		}
	}
	if wild && len(values) > 1 {
		return fmt.Errorf("%s は %q を他の値と混ぜて書けない", label, Wildcard)
	}
	return nil
}

// Allows は値が範囲の中かを返す。
func allows(values []string, v string) bool {
	for _, x := range values {
		if x == Wildcard || x == v {
			return true
		}
	}
	return false
}

// AllowsSource は出どころのアプリが範囲の中かを返す。
func (s *Scope) AllowsSource(v string) bool { return allows(s.Source, v) }

// AllowsTenant は顧客が範囲の中かを返す。
func (s *Scope) AllowsTenant(v string) bool { return allows(s.Tenant, v) }

// Operator は運営側の合言葉（範囲の source が "*"）かを返す。
// 人を名指しして（/v1/people/{ref}/...）読み書きできるのは、この合言葉だけ。
func (s *Scope) Operator() bool { return containsWildcard(s.Source) }

// IntakeSource は、この合言葉で案件を入れるときの source を返す。
//
// 範囲が具体的な 1 つに固定されているときだけ決まる。**合言葉が source を固定する**
// ことが、知らない接頭辞が勝手に採番されない理由そのもの（設計文書 §4）なので、
// 複数または "*" の合言葉は案件を入れられない（横断で見る画面の合言葉がこれに当たる）。
func (s *Scope) IntakeSource() (string, bool) {
	if len(s.Source) != 1 || s.Source[0] == Wildcard {
		return "", false
	}
	return s.Source[0], true
}

// DefaultTenant は、本文が顧客を書かなかったときに入れる値を返す。
//
// 範囲が "*" なら空（顧客で分かれていないアプリ・設計文書 §4）。
// 具体的な 1 つならそれ。複数あるときは決まらないので、本文に書いてもらう。
func (s *Scope) DefaultTenant() (string, bool) {
	if len(s.Tenant) == 1 {
		if s.Tenant[0] == Wildcard {
			return "", true
		}
		return s.Tenant[0], true
	}
	return "", false
}

// Has は種別が一覧にあるかを返す。
func (k Kinds) Has(v string) bool { return contains(k.Values, v) }

// NeedsApproval は種別が承認を要するかを返す。
func (k Kinds) NeedsApproval(v string) bool { return contains(k.RequiresApproval, v) }

func (k Kinds) validate() error {
	if err := checkVocabulary("kinds.values", k.Values, maxVocabRunes); err != nil {
		return err
	}
	return checkSubset("kinds.requires_approval", k.RequiresApproval, k.Values)
}

// Has は状態が一覧にあるかを返す。
func (s Statuses) Has(v string) bool { return contains(s.Values, v) }

// IsTerminal は状態が終端かを返す。
//
// 終端に入った瞬間に closed_at が入り、外れたら空へ戻る（設計文書 §2）。
// 添付の寿命の起点なので、判定はこの 1 か所だけが持つ。
func (s Statuses) IsTerminal(v string) bool { return contains(s.Terminal, v) }

func (s Statuses) validate() error {
	if err := checkVocabulary("statuses.values", s.Values, maxVocabRunes); err != nil {
		return err
	}
	if err := checkSubset("statuses.open", s.Open, s.Values); err != nil {
		return err
	}
	if err := checkSubset("statuses.terminal", s.Terminal, s.Values); err != nil {
		return err
	}
	for _, v := range s.Open {
		if contains(s.Terminal, v) {
			return fmt.Errorf("statuses: %q が open と terminal の両方にある", v)
		}
	}
	if strings.TrimSpace(s.Initial) == "" {
		return fmt.Errorf("statuses.initial が空")
	}
	// 受け口が入れる最初の値なので、開いている状態でなければならない。
	// 終端の値を入れると、入れた瞬間に closed_at を入れる話になり、
	// 届いたばかりの案件が「終わったもの」として数えられる。
	if !contains(s.Open, s.Initial) {
		return fmt.Errorf("statuses.initial が open に無い: %s", s.Initial)
	}
	if len(s.Waiting) > 0 {
		for k := range s.Waiting {
			if !contains(s.Values, k) {
				return fmt.Errorf("statuses.waiting に values に無い状態がある: %s", k)
			}
		}
		for _, v := range s.Values {
			if strings.TrimSpace(s.Waiting[v]) == "" {
				return fmt.Errorf("statuses.waiting に %q の行が無い", v)
			}
		}
	}
	return nil
}

func (a Approvals) validate() error {
	if err := checkVocabulary("approval_states.values", a.Values, maxVocabRunes); err != nil {
		return err
	}
	if !contains(a.Values, a.Initial) {
		return fmt.Errorf("approval_states.initial が values に無い: %s", a.Initial)
	}
	if !contains(a.Values, a.InitialFree) {
		return fmt.Errorf("approval_states.initial_free が values に無い: %s", a.InitialFree)
	}
	if !contains(a.Values, a.Hold) {
		return fmt.Errorf("approval_states.hold が values に無い: %s", a.Hold)
	}
	return nil
}

// Has は承認状態が一覧にあるかを返す。
func (a Approvals) Has(v string) bool { return contains(a.Values, v) }

// For は種別に対する最初の承認状態を返す。
func (a Approvals) For(needsApproval bool) string {
	if needsApproval {
		return a.Initial
	}
	return a.InitialFree
}

// checkVocabulary は識別子の一覧を検証する。maxRunes は、保存する列の長さ。
//
// **列に入らない値は起動時に止める。**通すと、その値の案件だけが毎回保存に失敗し、
// 運用ログからは設定が原因だと分からない。
func checkVocabulary(label string, values []string, maxRunes int) error {
	if len(values) == 0 {
		return fmt.Errorf("%s が空", label)
	}
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s に空の要素がある", label)
		}
		if seen[v] {
			return fmt.Errorf("%s に重複がある: %s", label, v)
		}
		if utf8.RuneCountInString(v) > maxRunes || !isPrintable(v) {
			return fmt.Errorf("%s に使えない値がある（%d 文字まで・改行や見えない文字は不可）: %q", label, maxRunes, v)
		}
		seen[v] = true
	}
	return nil
}

func checkSubset(label string, sub, all []string) error {
	for _, v := range sub {
		if !contains(all, v) {
			return fmt.Errorf("%s に一覧に無い値がある: %s", label, v)
		}
	}
	return nil
}

func contains(values []string, v string) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}

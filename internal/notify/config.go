// Package notify は知らせを送る（設計文書 §8）。
//
// 状態・承認・担当・返事が変わったら、その案件に関わる人へ知らせる。新しい人の報告は
// 運営側の部屋へ知らせる。**送れなくても、変更そのものは止めない。**送るのは要求の処理とは
// 別の流れで、結果は宛先 1 人につき 1 行、notify_deliveries に残す。
//
// 届け方は 2 つ。中継（人の識別子を渡すと、中継がチャットの宛先を引いて送る）と、
// 中継で届かない人が自分で登録した受け取り先。どちらもアプリごとには持たない。
package notify

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultSendTimeoutSeconds = 10
	// maxSendTimeoutSeconds より長く待つ知らせは、待っても届かない。
	// 上限を置かないと、桁を間違えた設定で送る流れが溜まり続ける。
	maxSendTimeoutSeconds = 60

	defaultTitleField = "title"
	defaultTextField  = "text"

	// keyBytes は AES-256 の鍵の長さ。
	keyBytes = 32
	// maxKeyIDLen は notify_endpoints.key_id VARCHAR(32) から来ている。
	maxKeyIDLen = 32
	// maxEndpointURLLen は受け取り先の URL の上限。暗号にした長さ
	// （nonce 12 + 本文 + tag 16）が notify_endpoints.url_ciphertext VARBINARY(2048) に収まる。
	maxEndpointURLLen = 1024
	// tailLen は画面とログに出す末尾の長さ（notify_endpoints.url_tail）。
	tailLen = 4
)

// Config は知らせの設定（[notify]）。**書かなければ、知らせは送らない。**
//
// 値はすべて設定に置き、コードに宛先を書かない。鍵もデータベースに置かない
// （データベースの控えだけが漏れても、登録した受け取り先が読めないようにするため）。
type Config struct {
	// Enabled は送るかどうかの元栓。false なら、どの知らせも送らず記録もしない。
	Enabled bool `toml:"enabled"`
	// SendTimeoutSeconds は 1 回の送信の待ち時間。0 なら既定の 10 秒。
	SendTimeoutSeconds int `toml:"send_timeout_seconds"`

	// EndpointAllowedHosts は、本人が登録できる受け取り先のホスト。**完全一致で見る。**
	// 既定の 443 以外のポートを使うなら "host:port" で書く。
	EndpointAllowedHosts []string `toml:"endpoint_allowed_hosts"`
	// EndpointPathPrefixes は、受け取り先のパスが始まってよい形。
	EndpointPathPrefixes []string `toml:"endpoint_path_prefixes"`
	// EndpointTitleField / EndpointTextField は、受け取り先へ送る欄の名前。
	EndpointTitleField string `toml:"endpoint_title_field"`
	EndpointTextField  string `toml:"endpoint_text_field"`

	// Keys は受け取り先を暗号にする鍵。**先頭が今の鍵**で、新しく保存するものは先頭で暗号にする。
	// 2 本目以降は、入れ替えの途中で古い鍵で暗号にしたものを読むために残す。
	Keys []Key `toml:"keys"`

	// Relays は顧客（tenant）ごとの中継。"*" は全部。
	Relays []Relay `toml:"relays"`

	// OperatorRoom は、新しい人の報告を知らせる運営側の部屋。書かなければ送らない。
	OperatorRoom Room `toml:"operator_room"`

	// CaseURLs は、知らせに載せる「開く先」。アプリ（source）ごとに 1 つ。
	CaseURLs []CaseURL `toml:"case_urls"`

	hosts   map[string]bool
	sealers []sealer
}

// Key は暗号の鍵 1 本。値はログにも応答にも出さない。
type Key struct {
	ID        string `toml:"id"`
	KeyBase64 string `toml:"key_base64"`
}

// Relay は中継 1 つ。
type Relay struct {
	Tenant string `toml:"tenant"`
	URL    string `toml:"url"`
	// Key は中継の合言葉。ログにも応答にも出さない。
	Key string `toml:"key"`
	// Env は中継へそのまま渡す環境の名前（中継が送り先を選ぶのに使う）。
	Env string `toml:"env"`
}

// Room は運営側の部屋。
type Room struct {
	URL string `toml:"url"`
	// Enabled は送るかどうかの切り替え。書かなければ送る（URL があるときだけ）。
	// false にすると、URL を残したまま止められる。止めるために URL を消すと、
	// 送り直すときに宛先を探し直すことになる。
	Enabled *bool `toml:"enabled"`
	// Sources は、この部屋あての知らせにだけ足すアプリごとの表示。書かなくてよい。
	// 人あての知らせは変えない（運営の中の呼び名を、利用者へ出さないため）。
	Sources []RoomSource `toml:"sources"`
}

// RoomSource は部屋あての知らせでの、アプリ 1 つぶんの表示。
type RoomSource struct {
	Source string `toml:"source"`
	// Name は件名の番号の前に置くアプリの呼び名。
	Name string `toml:"name"`
	// OpenTemplate は「開く先」の形。{number} が案件番号に置き換わる。
	// 書かなければ case_urls の形を使う。
	OpenTemplate string `toml:"open_template"`
}

// On は、この部屋へ送るかどうか。URL があり、止める設定が無いときだけ送る。
func (r Room) On() bool {
	if strings.TrimSpace(r.URL) == "" {
		return false
	}
	return r.Enabled == nil || *r.Enabled
}

// CaseURL は、知らせに載せる「開く先」の形。{number} が案件番号に置き換わる。
type CaseURL struct {
	Source   string `toml:"source"`
	Template string `toml:"template"`
}

type sealer struct {
	id   string
	aead cipher.AEAD
}

// Validate は設定を検証する。**知らない値・使えない値のまま起動しない。**
// 鍵を読み込み、許すホストの一覧を作るので、使う前に 1 回呼ぶ。
func (c *Config) Validate() error {
	if c.SendTimeoutSeconds < 0 || c.SendTimeoutSeconds > maxSendTimeoutSeconds {
		return fmt.Errorf("notify.send_timeout_seconds は 0〜%d にする（0 は既定の %d 秒）",
			maxSendTimeoutSeconds, defaultSendTimeoutSeconds)
	}
	if err := c.validateEndpointRules(); err != nil {
		return err
	}
	if err := c.loadKeys(); err != nil {
		return err
	}
	if len(c.hosts) > 0 && len(c.sealers) == 0 {
		return fmt.Errorf("notify.keys が空。本人が登録した受け取り先は暗号にして保存するので、鍵が要る")
	}
	if err := c.validateRelays(); err != nil {
		return err
	}
	if strings.TrimSpace(c.OperatorRoom.URL) != "" {
		if err := checkOperatorURL("notify.operator_room.url", c.OperatorRoom.URL); err != nil {
			return err
		}
	}
	if err := c.validateRoomSources(); err != nil {
		return err
	}
	return c.validateCaseURLs()
}

func (c *Config) validateRoomSources() error {
	seen := make(map[string]bool, len(c.OperatorRoom.Sources))
	for i, s := range c.OperatorRoom.Sources {
		if strings.TrimSpace(s.Source) == "" {
			return fmt.Errorf("notify.operator_room.sources[%d].source が空", i)
		}
		if seen[s.Source] {
			return fmt.Errorf("notify.operator_room.sources[%d].source が重複している: %s", i, s.Source)
		}
		seen[s.Source] = true
		if utf8.RuneCountInString(s.Name) > maxRoomNameRunes || strings.ContainsAny(s.Name, "\r\n[]") {
			return fmt.Errorf("notify.operator_room.sources[%d].name は %d 文字までで、改行と [ ] は使えない", i, maxRoomNameRunes)
		}
		if s.OpenTemplate != "" && !validOpenTemplate(s.OpenTemplate) {
			return fmt.Errorf("notify.operator_room.sources[%d].open_template は %s を含む http(s) の URL にする", i, numberPlaceholder)
		}
	}
	return nil
}

const maxRoomNameRunes = 40

func validOpenTemplate(t string) bool {
	if !strings.Contains(t, numberPlaceholder) {
		return false
	}
	parsed, err := url.Parse(strings.ReplaceAll(t, numberPlaceholder, "app-1"))
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != ""
}

// forSource は、部屋あての知らせでのアプリの表示を返す。設定に無ければ空の値。
func (r Room) forSource(source string) RoomSource {
	for _, s := range r.Sources {
		if s.Source == source {
			return s
		}
	}
	return RoomSource{}
}

func (c *Config) validateEndpointRules() error {
	hosts := make(map[string]bool, len(c.EndpointAllowedHosts))
	for i, h := range c.EndpointAllowedHosts {
		norm, ok := normalizeAllowedHost(h)
		if !ok {
			return fmt.Errorf("notify.endpoint_allowed_hosts[%d] はホスト名（必要なら :ポート）だけを小文字で書く", i)
		}
		if hosts[norm] {
			return fmt.Errorf("notify.endpoint_allowed_hosts[%d] が重複している", i)
		}
		hosts[norm] = true
	}
	seen := make(map[string]bool, len(c.EndpointPathPrefixes))
	for i, p := range c.EndpointPathPrefixes {
		if !strings.HasPrefix(p, "/") || !isPrintableASCII(p) ||
			strings.ContainsAny(p, "?#\\%") || hasDotSegment(p) {
			return fmt.Errorf("notify.endpoint_path_prefixes[%d] は / で始まるパスだけを書く", i)
		}
		if seen[p] {
			return fmt.Errorf("notify.endpoint_path_prefixes[%d] が重複している", i)
		}
		seen[p] = true
	}
	// 片方だけ書いた形を「全部許す」と読まない。
	if (len(hosts) == 0) != (len(c.EndpointPathPrefixes) == 0) {
		return fmt.Errorf("notify.endpoint_allowed_hosts と notify.endpoint_path_prefixes は両方書くか、両方空にする（空は「全部」ではない）")
	}
	title, text := c.titleField(), c.textField()
	if !isFieldName(title) {
		return fmt.Errorf("notify.endpoint_title_field が欄の名前として使えない")
	}
	if !isFieldName(text) {
		return fmt.Errorf("notify.endpoint_text_field が欄の名前として使えない")
	}
	if title == text {
		return fmt.Errorf("notify.endpoint_title_field と endpoint_text_field が同じ名前")
	}
	c.hosts = hosts
	return nil
}

// sampleKey は config.example.toml に載せた鍵（base64 を解いた形）。この値では起動しない。
const sampleKey = "replace-me-with-32-random-bytes!"

func (c *Config) loadKeys() error {
	c.sealers = nil
	seen := make(map[string]bool, len(c.Keys))
	for i, k := range c.Keys {
		if !isKeyID(k.ID) {
			return fmt.Errorf("notify.keys[%d].id は 1〜%d 文字の英数字・_・-・. にする", i, maxKeyIDLen)
		}
		if seen[k.ID] {
			return fmt.Errorf("notify.keys[%d].id が重複している: %s", i, k.ID)
		}
		seen[k.ID] = true
		// 値そのものはエラー文に出さない。起動失敗のログは人の目に残る。
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(k.KeyBase64))
		if err != nil || len(raw) != keyBytes {
			return fmt.Errorf("notify.keys[%d](%s).key_base64 が %d バイトの base64 になっていない", i, k.ID, keyBytes)
		}
		// 見本の設定（config.example.toml）の鍵は公開されている。写したまま動かすと、
		// 受け取り先の URL が誰でも開ける鍵で暗号にされる。
		if string(raw) == sampleKey {
			return fmt.Errorf("notify.keys[%d](%s).key_base64 が見本の設定の値のまま。openssl rand -base64 32 などで作った値にする", i, k.ID)
		}
		block, err := aes.NewCipher(raw)
		if err != nil {
			return fmt.Errorf("notify.keys[%d](%s) で暗号を作れない", i, k.ID)
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return fmt.Errorf("notify.keys[%d](%s) で暗号を作れない", i, k.ID)
		}
		c.sealers = append(c.sealers, sealer{id: k.ID, aead: aead})
	}
	return nil
}

func (c *Config) validateRelays() error {
	seen := make(map[string]bool, len(c.Relays))
	for i, r := range c.Relays {
		if strings.TrimSpace(r.Tenant) == "" || r.Tenant != strings.TrimSpace(r.Tenant) {
			return fmt.Errorf("notify.relays[%d].tenant が空（全部なら \"*\"）", i)
		}
		if seen[r.Tenant] {
			return fmt.Errorf("notify.relays[%d].tenant が重複している: %s", i, r.Tenant)
		}
		seen[r.Tenant] = true
		if err := checkOperatorURL(fmt.Sprintf("notify.relays[%d].url", i), r.URL); err != nil {
			return err
		}
		if strings.TrimSpace(r.Key) == "" {
			return fmt.Errorf("notify.relays[%d].key が空", i)
		}
	}
	return nil
}

func (c *Config) validateCaseURLs() error {
	seen := make(map[string]bool, len(c.CaseURLs))
	for i, u := range c.CaseURLs {
		if strings.TrimSpace(u.Source) == "" {
			return fmt.Errorf("notify.case_urls[%d].source が空", i)
		}
		if seen[u.Source] {
			return fmt.Errorf("notify.case_urls[%d].source が重複している: %s", i, u.Source)
		}
		seen[u.Source] = true
		if !strings.Contains(u.Template, numberPlaceholder) {
			return fmt.Errorf("notify.case_urls[%d].template に %s が無い", i, numberPlaceholder)
		}
		parsed, err := url.Parse(strings.ReplaceAll(u.Template, numberPlaceholder, "app-1"))
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
			return fmt.Errorf("notify.case_urls[%d].template が http(s) の URL として読めない", i)
		}
	}
	return nil
}

// numberPlaceholder は開く先の形の中で、案件番号に置き換わる印。
const numberPlaceholder = "{number}"

// Timeout は 1 回の送信の待ち時間。
func (c *Config) Timeout() time.Duration {
	if c.SendTimeoutSeconds == 0 {
		return defaultSendTimeoutSeconds * time.Second
	}
	return time.Duration(c.SendTimeoutSeconds) * time.Second
}

func (c *Config) titleField() string {
	if c.EndpointTitleField == "" {
		return defaultTitleField
	}
	return c.EndpointTitleField
}

func (c *Config) textField() string {
	if c.EndpointTextField == "" {
		return defaultTextField
	}
	return c.EndpointTextField
}

// RelayFor は顧客に合う中継を返す。同じ名前の中継が先、無ければ "*"。どちらも無ければ nil。
func (c *Config) RelayFor(tenant string) *Relay {
	var wild *Relay
	for i := range c.Relays {
		r := &c.Relays[i]
		if tenant != "" && r.Tenant == tenant {
			return r
		}
		if r.Tenant == "*" {
			wild = r
		}
	}
	return wild
}

// CaseURL は案件を開く先を返す。アプリの形が設定に無ければ空（知らせには書かない）。
func (c *Config) CaseURL(source, number string) string {
	for _, u := range c.CaseURLs {
		if u.Source == source {
			return strings.ReplaceAll(u.Template, numberPlaceholder, url.PathEscape(number))
		}
	}
	return ""
}

// EndpointsAllowed は、本人が受け取り先を登録できる設定かを返す。
func (c *Config) EndpointsAllowed() bool { return len(c.hosts) > 0 }

// CheckEndpoint は本人が登録しようとした受け取り先を検査し、保存する形にして返す。
//
// 許すのは https で、ホストが設定と完全に一致し、パスが決まった形で始まるものだけ
// （設計文書 §8）。**受け取り先は、知っている者が本人あてに何でも送れる値**なので、
// 台帳から好きな宛先へ送らせる口にしない。
func (c *Config) CheckEndpoint(raw string) (string, bool) {
	if len(c.hosts) == 0 || raw == "" || len(raw) > maxEndpointURLLen || !isPrintableASCII(raw) {
		return "", false
	}
	if strings.ContainsAny(raw, "#\\") {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Host == "" {
		return "", false
	}
	if !c.hosts[endpointHost(u)] {
		return "", false
	}
	// 符号にした区切り（%2f）や .. で、決まった形の外へ出られないようにする。
	escaped := strings.ToLower(u.EscapedPath())
	if strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") || hasDotSegment(u.Path) {
		return "", false
	}
	allowed := false
	for _, p := range c.EndpointPathPrefixes {
		if strings.HasPrefix(u.Path, p) {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", false
	}
	return u.String(), true
}

// errNoKey は暗号の鍵が設定に無い。
var errNoKey = errors.New("notify: 暗号の鍵が無い")

// errUnknownKey は、保存された受け取り先を暗号にした鍵が、いまの設定に無い。
var errUnknownKey = errors.New("notify: 受け取り先を暗号にした鍵が設定に無い")

// Seal は受け取り先を暗号にする。返すのは nonce を先頭に付けた暗号文と、使った鍵の id。
//
// 顧客と人を付加データに入れる。暗号文を別の人の行へ書き写しても、解けない。
func (c *Config) Seal(plain, tenant, person string) ([]byte, string, error) {
	if len(c.sealers) == 0 {
		return nil, "", errNoKey
	}
	s := c.sealers[0]
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, "", fmt.Errorf("notify: nonce を作れない")
	}
	return s.aead.Seal(nonce, nonce, []byte(plain), sealAAD(tenant, person)), s.id, nil
}

// Open は Seal で暗号にしたものを解く。
func (c *Config) Open(sealed []byte, keyID, tenant, person string) (string, error) {
	for _, s := range c.sealers {
		if s.id != keyID {
			continue
		}
		n := s.aead.NonceSize()
		if len(sealed) < n {
			return "", fmt.Errorf("notify: 暗号文が短すぎる")
		}
		plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], sealAAD(tenant, person))
		if err != nil {
			return "", fmt.Errorf("notify: 暗号文を解けない")
		}
		return string(plain), nil
	}
	return "", errUnknownKey
}

func sealAAD(tenant, person string) []byte {
	return []byte("notify_endpoints\x00" + tenant + "\x00" + person)
}

// Tail は画面とログに出す末尾を返す。**それより前は出さない。**
func Tail(u string) string {
	if len(u) <= tailLen {
		return u
	}
	return u[len(u)-tailLen:]
}

// checkOperatorURL は運営側が設定に書く宛先（中継・運営側の部屋・開く先）を見る。
//
// 平文の宛先を既定にしない。同じホストの中だけは、前段を挟まない構成があるので許す
// （添付の置き場と同じ扱い）。
func checkOperatorURL(label, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%s が URL として読めない", label)
	}
	if u.User != nil {
		return fmt.Errorf("%s に利用者名やパスワードを書かない", label)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && isLoopbackName(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("%s は https にする", label)
}

func isLoopbackName(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// endpointHost は比べる形のホスト。既定のポート（443）は書かなかったのと同じに扱う。
func endpointHost(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || port == "443" {
		return host
	}
	return net.JoinHostPort(host, port)
}

func normalizeAllowedHost(h string) (string, bool) {
	if h == "" || h != strings.TrimSpace(h) || h != strings.ToLower(h) || !isPrintableASCII(h) {
		return "", false
	}
	if strings.ContainsAny(h, "/*@?#\\") {
		return "", false
	}
	u, err := url.Parse("https://" + h)
	if err != nil || u.Host != h || u.Hostname() == "" {
		return "", false
	}
	return endpointHost(u), true
}

func hasDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func isKeyID(s string) bool {
	if s == "" || len(s) > maxKeyIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func isFieldName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '.' || c == '[' || c == ']' {
			continue
		}
		return false
	}
	return true
}

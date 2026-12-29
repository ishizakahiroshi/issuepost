// Package aitriage は Workers AI による分類・重複「候補」出しの移植案。
//
// 本人決定 2026-12-27: AI へ送るのは題名＋マスク済み抜粋のみ。
// 生本文・添付は送らない。自動クローズ・自動確定はしない。
// issuepost の設計原則「台帳は保管する。加工しない。台帳が自分で
// 分類することはない」に合わせ、結果は候補提示までで、種別・区分の
// 付け直しは受け取った側の人（operate）が行う。種別は設定定義なので、
// 候補の検証も呼び出し側が渡す許可一覧に対して行う（値を埋め込まない）。
package aitriage

import (
	"regexp"
	"strings"
)

// ExcerptRunes は本文抜粋の上限（文字数）。題名は別に上限を持つ。
const (
	ExcerptRunes = 300
	TitleRunes   = 120
)

var (
	reEmail = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reURL   = regexp.MustCompile(`https?://[^\s<>"'）)]+`)
	// Bearer トークンや key=value 形式の秘密らしき値
	reSecretAssign = regexp.MustCompile(`(?i)\b(bearer|token|api[_-]?key|secret|password|passwd)\b\s*[:=]?\s*[A-Za-z0-9._\-+/=]{8,}`)
	// sk- / ghp_ 等の既知プレフィックス付きトークン
	reKnownToken = regexp.MustCompile(`\b(sk|ghp|gho|github_pat|xox[baprs]|AKIA)[-_A-Za-z0-9]{8,}\b`)
	// 電話番号らしき並び（区切りあり・なし）
	rePhone = regexp.MustCompile(`\b0\d{1,4}[- ]?\d{1,4}[- ]?\d{3,4}\b`)
	// IPv4
	reIPv4 = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b`)
	// 長い数字列（注文番号・カード・識別番号など）。区切り入りも拾う
	reLongDigits = regexp.MustCompile(`\b\d[\d\- ]{6,}\d\b`)
	// 長い英数字列（ハッシュ・セッションID等）
	reLongAlnum = regexp.MustCompile(`\b[A-Za-z0-9_\-]{24,}\b`)
)

// Mask は外部送信前に個人情報・秘密らしき文字列を決定的に伏せる。
// 順序が大事: URL・メールを先に潰し、残りを広いパターンで拾う。
func Mask(s string) string {
	s = reURL.ReplaceAllString(s, "[URL]")
	s = reEmail.ReplaceAllString(s, "[メール]")
	s = reSecretAssign.ReplaceAllString(s, "[秘密]")
	s = reKnownToken.ReplaceAllString(s, "[秘密]")
	s = reIPv4.ReplaceAllString(s, "[IP]")
	s = rePhone.ReplaceAllString(s, "[電話]")
	s = reLongDigits.ReplaceAllString(s, "[番号]")
	s = reLongAlnum.ReplaceAllString(s, "[ID]")
	return s
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// Payload は AI へ送ってよい形。題名＋マスク済み抜粋だけを持つ。
// 生本文・添付・報告者識別子はここに入れない。
type Payload struct {
	Title   string
	Excerpt string
}

// BuildPayload は題名と本文から送信ペイロードを作る。
// 本文は冒頭 ExcerptRunes 文字だけを切り、マスクしてから持つ。
func BuildPayload(title, body string) Payload {
	return Payload{
		Title:   truncateRunes(Mask(strings.TrimSpace(title)), TitleRunes),
		Excerpt: truncateRunes(Mask(strings.TrimSpace(body)), ExcerptRunes),
	}
}

// Text は分類・埋め込みに渡す1本の文字列。
func (p Payload) Text() string {
	if p.Excerpt == "" {
		return p.Title
	}
	return p.Title + "\n" + p.Excerpt
}

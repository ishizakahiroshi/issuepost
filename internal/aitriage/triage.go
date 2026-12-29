package aitriage

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

// DuplicateThreshold は重複候補の類似度閾値。
// 実測: 言い換え 0.765〜0.812 / 無関係 0.494〜0.510。
// 0.65 では無関係ペア 0.663 が混入したため 0.70（2026-12-26 実測）。
const DuplicateThreshold = 0.70

var Severities = []string{"low", "medium", "high", "critical"}

// Candidate は分類候補。確定ではない。Kind が空なら未分類。
type Candidate struct {
	Index       int
	Kind        string // 設定の許可一覧にある値だけ。無ければ空（未分類）
	Severity    string
	Summary     string
	KeywordHint *Hint
	Problems    []string
}

type Hint struct {
	Kind     string
	Severity string
}

// 決定的キーワード（候補の裏付け用。確定はしない）。
// 種別名は設定のサンプル値に合わせた既定で、設定が違う台帳では
// 呼び出し側が差し替える前提。許可一覧に無い種別は候補から落とす。
var keywordHints = []struct {
	Words    []string
	Kind     string
	Severity string
}{
	{[]string{"全ユーザー", "全員使えない", "サービス停止"}, "incident", "critical"},
	{[]string{"落ちる", "クラッシュ", "起動しない"}, "bug", "high"},
	{[]string{"追加してほしい", "対応してほしい"}, "request", "low"},
	{[]string{"分かりません", "ありますか", "教えて"}, "question", "low"},
}

func KeywordHint(text string) *Hint {
	for _, h := range keywordHints {
		for _, w := range h.Words {
			if strings.Contains(text, w) {
				return &Hint{Kind: h.Kind, Severity: h.Severity}
			}
		}
	}
	return nil
}

const systemPrompt = "You output only valid JSON. No markdown fences, no commentary, no extra keys."

// BuildPrompt は分類プロンプトを作る。kind の許可一覧は設定から渡す。
func BuildPrompt(payloads []Payload, allowedKinds []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "各報告を分類し、JSON配列だけを返せ。各要素は {\"i\":番号,\"kind\":%q のいずれか,\"severity\":\"low|medium|high|critical\",\"summary\":\"15字以内の要約\"}。\n\n",
		strings.Join(allowedKinds, "|"))
	b.WriteString("kindの定義:\n- bug: 動くはずのものが動かない・表示が違う\n- request: 機能追加・改善の要望\n- question: 使い方の質問\n- incident: サービス全体が使えない・データが壊れる等の障害\n- note: 上記に当たらないメモ\n\n")
	b.WriteString("severityの定義:\n- critical: 全ユーザー利用不可、データ損失\n- high: 主要機能が使えない、回避策なし\n- medium: 一部機能の不具合、回避策あり、表示の不一致\n- low: 軽微な表示崩れ、要望、質問\n\n報告:\n")
	for i, p := range payloads {
		fmt.Fprintf(&b, "%d: %s\n", i, strings.ReplaceAll(p.Text(), "\n", " "))
	}
	return b.String()
}

type rawRow struct {
	I        *int   `json:"i"`
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
}

// Validate はモデル出力をスキーマ検証する。余計なキーは無視し、
// 許可一覧に無い kind・severity は落として未分類にする。
func Validate(raw []byte, n int, allowedKinds []string) ([]Candidate, []string) {
	allowed := map[string]bool{}
	for _, k := range allowedKinds {
		allowed[k] = true
	}
	sevOK := map[string]bool{}
	for _, s := range Severities {
		sevOK[s] = true
	}
	// コードフェンス付きで返る場合があるので剥がす
	text := strings.TrimSpace(string(raw))
	text = strings.TrimPrefix(text, "```json")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	var rows []rawRow
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &rows); err != nil {
		return unclassified(n, "response is not a JSON array"), []string{err.Error()}
	}
	byI := map[int]Candidate{}
	var problems []string
	for _, row := range rows {
		if row.I == nil || *row.I < 0 || *row.I >= n {
			problems = append(problems, "bad index")
			continue
		}
		c := Candidate{Index: *row.I}
		if allowed[row.Kind] {
			c.Kind = row.Kind
		} else {
			c.Problems = append(c.Problems, "kind invalid")
		}
		if sevOK[row.Severity] {
			c.Severity = row.Severity
		} else {
			c.Problems = append(c.Problems, "severity invalid")
		}
		c.Summary = truncateRunes(strings.TrimSpace(row.Summary), 30)
		byI[c.Index] = c
	}
	out := make([]Candidate, n)
	for i := 0; i < n; i++ {
		if c, ok := byI[i]; ok {
			out[i] = c
		} else {
			out[i] = Candidate{Index: i, Problems: []string{"missing in response"}}
		}
	}
	return out, problems
}

func unclassified(n int, why string) []Candidate {
	out := make([]Candidate, n)
	for i := range out {
		out[i] = Candidate{Index: i, Problems: []string{"unclassified: " + why}}
	}
	return out
}

// Client は Workers AI 呼び出しの口。実装は呼び出し側が用意する
// （REST API トークン等はここに持たない）。枠切れ・障害は error で返す。
type Client interface {
	Chat(ctx context.Context, system, prompt string) ([]byte, error)
	Embed(ctx context.Context, texts []string) ([][]float64, error)
}

// Classify は分類候補を返す。AI が使えないときは未分類候補を返し、
// 受付そのものは止めない（従来動作へ戻る）。
func Classify(ctx context.Context, c Client, payloads []Payload, allowedKinds []string) []Candidate {
	hints := make([]*Hint, len(payloads))
	for i, p := range payloads {
		hints[i] = KeywordHint(p.Text())
	}
	raw, err := c.Chat(ctx, systemPrompt, BuildPrompt(payloads, allowedKinds))
	if err != nil {
		out := unclassified(len(payloads), "AI unavailable")
		for i := range out {
			out[i].KeywordHint = hints[i]
		}
		return out
	}
	out, _ := Validate(raw, len(payloads), allowedKinds)
	for i := range out {
		out[i].KeywordHint = hints[i]
	}
	return out
}

type DuplicatePair struct {
	A, B  int
	Score float64
}

func Cosine(a, b []float64) float64 {
	var dot, na, nb float64
	for i := range a {
		if i >= len(b) {
			break
		}
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// Duplicates は重複候補ペアを返す。合流・自動クローズはしない。
// AI が使えないときは空（従来動作）。
func Duplicates(ctx context.Context, c Client, payloads []Payload) []DuplicatePair {
	texts := make([]string, len(payloads))
	for i, p := range payloads {
		texts[i] = p.Text()
	}
	vecs, err := c.Embed(ctx, texts)
	if err != nil || len(vecs) != len(payloads) {
		return nil
	}
	var out []DuplicatePair
	for i := 0; i < len(vecs); i++ {
		for j := i + 1; j < len(vecs); j++ {
			if s := Cosine(vecs[i], vecs[j]); s >= DuplicateThreshold {
				out = append(out, DuplicatePair{A: i, B: j, Score: math.Round(s*10000) / 10000})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

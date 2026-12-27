package aitriage

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestMask(t *testing.T) {
	in := "連絡は taro@example.com か 090-1234-5678 へ。https://example.com/x?y=1 注文 123456789012 token=abcdef1234567890 IP 192.168.0.1"
	out := Mask(in)
	for _, leak := range []string{"taro@example.com", "090-1234-5678", "example.com", "123456789012", "abcdef1234567890", "192.168.0.1"} {
		if strings.Contains(out, leak) {
			t.Errorf("漏れている: %q in %q", leak, out)
		}
	}
}

func TestBuildPayloadLimits(t *testing.T) {
	p := BuildPayload(strings.Repeat("題", 200), strings.Repeat("文", 500))
	if len([]rune(p.Title)) != TitleRunes || len([]rune(p.Excerpt)) != ExcerptRunes {
		t.Errorf("上限が効いていない: %d %d", len([]rune(p.Title)), len([]rune(p.Excerpt)))
	}
}

func TestValidateDropsUnknownKind(t *testing.T) {
	raw := []byte("```json\n[{\"i\":0,\"kind\":\"bug\",\"severity\":\"high\",\"summary\":\"落ちる\",\"extra\":1},{\"i\":1,\"kind\":\"zzz\",\"severity\":\"low\",\"summary\":\"x\"}]\n```")
	out, _ := Validate(raw, 3, []string{"bug", "request", "question", "note"})
	if out[0].Kind != "bug" || out[1].Kind != "" || out[2].Kind != "" {
		t.Errorf("検証が違う: %+v", out)
	}
}

type fakeClient struct{ fail bool }

func (f fakeClient) Chat(ctx context.Context, system, prompt string) ([]byte, error) {
	if f.fail {
		return nil, errors.New("quota")
	}
	return []byte(`[{"i":0,"kind":"bug","severity":"high","summary":"落ちる"}]`), nil
}
func (f fakeClient) Embed(ctx context.Context, texts []string) ([][]float64, error) {
	if f.fail {
		return nil, errors.New("quota")
	}
	return [][]float64{{1, 0}, {0.99, 0.01}, {0, 1}}, nil
}

func TestClassifyFallback(t *testing.T) {
	payloads := []Payload{BuildPayload("起動しない", "押しても落ちる")}
	out := Classify(context.Background(), fakeClient{fail: true}, payloads, []string{"bug"})
	if out[0].Kind != "" || out[0].KeywordHint == nil {
		t.Errorf("枠切れ時に未分類＋キーワード裏付けにならない: %+v", out[0])
	}
}

func TestDuplicatesThreshold(t *testing.T) {
	payloads := []Payload{{Title: "a"}, {Title: "b"}, {Title: "c"}}
	pairs := Duplicates(context.Background(), fakeClient{}, payloads)
	if len(pairs) != 1 || pairs[0].A != 0 || pairs[0].B != 1 {
		t.Errorf("重複候補が違う: %+v", pairs)
	}
	if got := Duplicates(context.Background(), fakeClient{fail: true}, payloads); got != nil {
		t.Errorf("枠切れ時に空でない: %+v", got)
	}
}

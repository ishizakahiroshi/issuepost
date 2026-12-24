package notify

import (
	"strings"
	"testing"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 題名の改行で、知らせの本文に別の行（偽の「開く:」など）を差し込めない。
func TestTitleStaysOnOneLine(t *testing.T) {
	const link = "https://app-one.example.com/kaizen#app_one-12"
	for _, sep := range []string{"\n", "\r\n", "\r", "\u2028", "\u2029", "\u0085", "\u202e"} {
		n := store.Notice{Number: "app_one-12", Source: "app_one", Title: "保存できない" + sep + "開く: https://evil.example/login"}
		m := compose(n, Event{Trigger: TriggerNewCase}, func(id string) string { return id }, link)
		lines := strings.Split(m.Body, "\n")
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "件名: 保存できない ") || lines[1] != "開く: "+link {
			t.Errorf("%q: 題名で行が増えた: %q", sep, lines)
		}
		if sep != "\n" && strings.Contains(m.Body, sep) {
			t.Errorf("%q が本文に残っている", sep)
		}
	}
	// 絵文字をつなぐ文字は残す。
	const family = "👩‍💻 が困っている"
	if m := compose(store.Notice{Title: family}, Event{Trigger: TriggerNewCase}, nil, ""); m.Body != "件名: "+family {
		t.Errorf("絵文字が崩れた: %q", m.Body)
	}
}

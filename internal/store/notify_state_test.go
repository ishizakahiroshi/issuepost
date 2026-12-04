package store

import (
	"testing"
	"time"
)

// 1 人でも届いていなければ failed。受け取らない設定の人は数えない。日時は最後に送ったもの。
func TestNotifyStateWith(t *testing.T) {
	t1 := time.Date(2026, 12, 4, 5, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	for _, c := range []struct {
		name    string
		results []string
		want    string
	}{
		{"全員に届いた", []string{"ok", "ok"}, NotifySent},
		{"1 人だけ届いていない", []string{"ok", "no_route"}, NotifyFailed},
		{"届いていない人が先", []string{"timeout", "ok"}, NotifyFailed},
		{"受け取らない人を除いて届いた", []string{"skipped_disabled", "ok"}, NotifySent},
		{"全員が受け取らない設定", []string{"skipped_disabled"}, NotifyOff},
	} {
		var n NotifyState
		for i, r := range c.results {
			at := t2
			if i > 0 {
				at = t1
			}
			n = n.with(r, at)
		}
		if n.State != c.want || !n.At.Equal(t2) {
			t.Errorf("%s: got %+v want %s", c.name, n, c.want)
		}
	}
}

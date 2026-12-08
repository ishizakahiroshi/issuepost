package notify

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// 部屋あての知らせには、設定したアプリの呼び名と開く先が載る。
func TestOperatorRoomSource(t *testing.T) {
	var form url.Values
	room := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = r.PostForm
	}))
	defer room.Close()
	cfg := testConfig(t, func(c *Config) {
		c.OperatorRoom = Room{URL: room.URL + "/api/webhook/room", Sources: []RoomSource{
			{Source: "app_one", Name: "App One", OpenTemplate: "https://app-one.example.com/board#{number}"},
		}}
	})
	n, _ := newTestNotifier(cfg, newFakeStore(), nil)
	n.Dispatch(Event{CaseID: 12, Trigger: TriggerNewCase, Actor: reporter})
	n.Wait()

	if got := form.Get("title"); got != "[App One app_one-12] 新しい報告が届きました" {
		t.Errorf("件名が違う: %q", got)
	}
	if got := form.Get("text"); !strings.HasSuffix(got, "開く: https://app-one.example.com/board#app_one-12") {
		t.Errorf("開く先が違う: %q", got)
	}
	// 人あての形（case_urls）は変えない。
	if got := cfg.CaseURL("app_one", "app_one-12"); strings.Contains(got, "/board#") {
		t.Errorf("人あての開く先まで変わった: %q", got)
	}
}

func TestRoomSourceValidation(t *testing.T) {
	bad := map[string]RoomSource{
		"source が空":   {Name: "x"},
		"名前に括弧":       {Source: "app_one", Name: "[x]"},
		"番号の印が無い":     {Source: "app_one", OpenTemplate: "https://app-one.example.com/board"},
		"http(s) でない": {Source: "app_one", OpenTemplate: "ftp://app-one.example.com/{number}"},
	}
	for name, src := range bad {
		c := &Config{OperatorRoom: Room{Sources: []RoomSource{src}}}
		if err := c.validateRoomSources(); err == nil {
			t.Errorf("%s: 通ってしまった", name)
		}
	}
}

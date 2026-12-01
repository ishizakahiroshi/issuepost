package notify

import (
	"bytes"
	"strings"
	"testing"
)

// 設定の壊れ方を 1 つずつ見る。どれも起動しないことが正しい。
func TestConfigValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"待ち時間が負", func(c *Config) { c.SendTimeoutSeconds = -1 }},
		{"待ち時間が長すぎる", func(c *Config) { c.SendTimeoutSeconds = 600 }},
		{"ホストに道が付いている", func(c *Config) { c.EndpointAllowedHosts = []string{"chat.example.com/api"} }},
		{"ホストに方式が付いている", func(c *Config) { c.EndpointAllowedHosts = []string{"https://chat.example.com"} }},
		{"ホストが大文字", func(c *Config) { c.EndpointAllowedHosts = []string{"Chat.example.com"} }},
		{"ホストに * がある", func(c *Config) { c.EndpointAllowedHosts = []string{"*.example.com"} }},
		{"ホストが重複", func(c *Config) { c.EndpointAllowedHosts = []string{"chat.example.com", "chat.example.com:443"} }},
		{"パスが / で始まらない", func(c *Config) { c.EndpointPathPrefixes = []string{"api/webhook/"} }},
		{"パスに .. がある", func(c *Config) { c.EndpointPathPrefixes = []string{"/api/../"} }},
		{"ホストだけ書いた", func(c *Config) { c.EndpointPathPrefixes = nil }},
		{"パスだけ書いた", func(c *Config) { c.EndpointAllowedHosts = nil }},
		{"欄の名前が同じ", func(c *Config) { c.EndpointTitleField = "text" }},
		{"欄の名前に空白", func(c *Config) { c.EndpointTextField = "the text" }},
		{"鍵が無いのに登録を許す", func(c *Config) { c.Keys = nil }},
		{"鍵が 32 バイトでない", func(c *Config) { c.Keys = []Key{{ID: "k1", KeyBase64: "c2hvcnQ="}} }},
		{"鍵が base64 でない", func(c *Config) { c.Keys = []Key{{ID: "k1", KeyBase64: "not base64!"}} }},
		{"鍵が見本の設定の値のまま", func(c *Config) {
			c.Keys = []Key{{ID: "k1", KeyBase64: "cmVwbGFjZS1tZS13aXRoLTMyLXJhbmRvbS1ieXRlcyE="}}
		}},
		{"鍵の id が空", func(c *Config) { c.Keys = []Key{{ID: "", KeyBase64: testKey1}} }},
		{"鍵の id が長すぎる", func(c *Config) { c.Keys = []Key{{ID: strings.Repeat("k", 33), KeyBase64: testKey1}} }},
		{"鍵の id が重複", func(c *Config) {
			c.Keys = []Key{{ID: "k1", KeyBase64: testKey1}, {ID: "k1", KeyBase64: testKey2}}
		}},
		{"中継の顧客が空", func(c *Config) { c.Relays = []Relay{{URL: "https://relay.example.com", Key: "k"}} }},
		{"中継が平文", func(c *Config) {
			c.Relays = []Relay{{Tenant: "*", URL: "http://relay.example.com/v1/send", Key: "k"}}
		}},
		{"中継の合言葉が空", func(c *Config) {
			c.Relays = []Relay{{Tenant: "*", URL: "https://relay.example.com/v1/send"}}
		}},
		{"中継の顧客が重複", func(c *Config) {
			c.Relays = []Relay{
				{Tenant: "tenant_a", URL: "https://relay.example.com/a", Key: "k"},
				{Tenant: "tenant_a", URL: "https://relay.example.com/b", Key: "k"},
			}
		}},
		{"運営側の部屋が平文", func(c *Config) { c.OperatorRoom.URL = "http://chat.example.com/api/webhook/room" }},
		{"開く先に番号の印が無い", func(c *Config) {
			c.CaseURLs = []CaseURL{{Source: "app_one", Template: "https://app-one.example.com/kaizen"}}
		}},
		{"開く先の source が重複", func(c *Config) {
			c.CaseURLs = append(c.CaseURLs, CaseURL{Source: "app_one", Template: "https://x.example.com/#{number}"})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := &Config{
				Enabled:              true,
				EndpointAllowedHosts: []string{"chat.example.com"},
				EndpointPathPrefixes: []string{"/api/webhook/"},
				Keys:                 []Key{{ID: "k1", KeyBase64: testKey1}},
				CaseURLs:             []CaseURL{{Source: "app_one", Template: "https://app-one.example.com/#{number}"}},
			}
			c.mutate(cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("起動してはいけない設定が通った")
			}
		})
	}
}

// 書かない設定は通す（知らせを使わない構成）。鍵の値はエラー文に出さない。
func TestConfigValidateAccepts(t *testing.T) {
	if err := (&Config{}).Validate(); err != nil {
		t.Errorf("書いていない設定で止まっている: %v", err)
	}
	bad := &Config{Keys: []Key{{ID: "k1", KeyBase64: "c2hvcnQ="}}}
	if err := bad.Validate(); err == nil || strings.Contains(err.Error(), "c2hvcnQ=") {
		t.Errorf("鍵の値がエラー文に出ている: %v", err)
	}
	// 同じホストの中だけは平文の中継を許す（添付の置き場と同じ扱い）。
	local := &Config{Relays: []Relay{{Tenant: "*", URL: "http://127.0.0.1:8091/v1/send", Key: "k"}}}
	if err := local.Validate(); err != nil {
		t.Errorf("同じホストの中継で止まっている: %v", err)
	}
}

// 本人の登録は https・ホストの完全一致・決まったパスの形だけ。
func TestCheckEndpoint(t *testing.T) {
	cfg := testConfig(t, func(c *Config) {
		c.EndpointAllowedHosts = []string{"chat.example.com", "hooks.example.com:8443"}
	})
	ok := []string{
		"https://chat.example.com/api/webhook/tok-abcd",
		"https://chat.example.com:443/api/webhook/tok-abcd",
		"https://CHAT.example.com/api/webhook/tok-abcd",
		"https://hooks.example.com:8443/api/webhook/tok?x=1",
	}
	for _, u := range ok {
		if _, allowed := cfg.CheckEndpoint(u); !allowed {
			t.Errorf("通るはずが弾かれた: %s", u)
		}
	}
	ng := []string{
		"",
		"http://chat.example.com/api/webhook/tok",            // 平文
		"https://chat.example.com.evil.example/api/webhook/", // 前方一致ではない
		"https://sub.chat.example.com/api/webhook/tok",       // 下のホストも別物
		"https://chat.example.com:8443/api/webhook/tok",      // ポートが違う
		"https://hooks.example.com/api/webhook/tok",          // ポートが違う
		"https://chat.example.com/api/other/tok",             // パスが違う
		"https://chat.example.com/api/webhook/../admin",      // .. で外へ出る
		"https://chat.example.com/api/webhook/%2e%2e/admin",
		"https://chat.example.com/api/webhook/a%2Fb",
		"https://user:pass@chat.example.com/api/webhook/t", // 利用者名
		"https://chat.example.com/api/webhook/t#frag",
		"https://chat.example.com/api/webhook/あ", // ASCII でない
		"https://chat.example.com/api/webhook/" + strings.Repeat("a", 1100),
		"javascript:alert(1)",
	}
	for _, u := range ng {
		if _, allowed := cfg.CheckEndpoint(u); allowed {
			t.Errorf("通してはいけない宛先が通った: %s", u)
		}
	}
	// 設定が無ければ、どれも登録できない。
	if _, allowed := (&Config{}).CheckEndpoint(ok[0]); allowed {
		t.Error("設定の無い台帳で登録できてしまう")
	}
}

// 暗号にして戻せる。毎回 nonce が変わり、別の人の行へ書き写しても解けない。
func TestSealRoundTrip(t *testing.T) {
	cfg := testConfig(t, nil)
	u := "https://chat.example.com/api/webhook/tok-abcd-x9Qk"

	a, id, err := cfg.Seal(u, "tenant_a", reporter)
	if err != nil || id != "k1" {
		t.Fatalf("暗号にできない: %v %q", err, id)
	}
	b, _, _ := cfg.Seal(u, "tenant_a", reporter)
	if bytes.Equal(a, b) {
		t.Error("同じ値が同じ暗号文になる（nonce が使い回されている）")
	}
	if bytes.Contains(a, []byte("chat.example.com")) {
		t.Error("暗号文に平文が残っている")
	}
	if len(a) != 12+len(u)+16 {
		t.Errorf("暗号文の長さが nonce・本文・tag の合計でない: %d", len(a))
	}

	got, err := cfg.Open(a, id, "tenant_a", reporter)
	if err != nil || got != u {
		t.Fatalf("元に戻らない: %q %v", got, err)
	}
	if _, err := cfg.Open(a, id, "tenant_a", sameHere); err == nil {
		t.Error("別の人の行として解けてしまう")
	}
	if _, err := cfg.Open(a, id, "tenant_b", reporter); err == nil {
		t.Error("別の顧客の行として解けてしまう")
	}
	if _, err := cfg.Open(a, "k9", "tenant_a", reporter); err == nil {
		t.Error("知らない鍵の id で解けてしまう")
	}
	if Tail(u) != "x9Qk" {
		t.Errorf("末尾が違う: %q", Tail(u))
	}
}

// 鍵の入れ替え。新しい鍵を先頭に足すと、新しく保存するものは新しい鍵で、古いものも読める。
func TestKeyRotation(t *testing.T) {
	old := testConfig(t, nil)
	sealed, oldID, _ := old.Seal("https://chat.example.com/api/webhook/a", "tenant_a", reporter)

	rotated := testConfig(t, func(c *Config) {
		c.Keys = []Key{{ID: "k2", KeyBase64: testKey2}, {ID: "k1", KeyBase64: testKey1}}
	})
	if _, id, _ := rotated.Seal("x", "tenant_a", reporter); id != "k2" {
		t.Errorf("新しく保存するものが先頭の鍵になっていない: %q", id)
	}
	if got, err := rotated.Open(sealed, oldID, "tenant_a", reporter); err != nil || got == "" {
		t.Errorf("古い鍵で暗号にしたものが読めない: %v", err)
	}
}

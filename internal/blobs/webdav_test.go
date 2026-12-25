package blobs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// テストの fixture はすべて合成データ。

func newTestDAV(t *testing.T, h http.HandlerFunc) (*WebDAV, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	d, err := New(Config{BaseURL: srv.URL + "/box", User: "u", Password: "p"})
	if err != nil {
		t.Fatalf("置き場の口を作れない: %v", err)
	}
	return d, srv
}

// 置いたら、格納フォルダからの相対の位置を返す。**絶対 URL を保存しない。**
func TestPutReturnsRelativeRef(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody []byte
	d, _ := newTestDAV(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		buf := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buf)
		gotBody = buf
		w.WriteHeader(http.StatusCreated)
	})

	ref, err := d.Put(context.Background(), "app_one-1-abc-画面.png", []byte("bytes"))
	if err != nil {
		t.Fatalf("置けない: %v", err)
	}
	if ref != "app_one-1-abc-画面.png" {
		t.Errorf("参照が違う: %q", ref)
	}
	if gotPath != "/box/app_one-1-abc-画面.png" {
		t.Errorf("置いた先が違う: %q", gotPath)
	}
	if !strings.HasPrefix(gotAuth, "Basic ") {
		t.Error("認証を付けていない")
	}
	if string(gotBody) != "bytes" {
		t.Errorf("送ったバイト列が違う: %q", gotBody)
	}
}

// 読むときは同じ相対の位置へ行き、上限より大きいものは読み切らずにエラー。無ければ ErrNotFound。
func TestGet(t *testing.T) {
	var gotPath, gotMethod string
	d, _ := newTestDAV(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		switch r.URL.Path {
		case "/box/gone":
			w.WriteHeader(http.StatusNotFound)
		case "/box/big":
			_, _ = w.Write([]byte(strings.Repeat("x", 11)))
		case "/box/chunked":
			// 長さを名乗らない応答。読みながら上限で止める。
			_, _ = w.Write([]byte(strings.Repeat("x", 6)))
			w.(http.Flusher).Flush()
			_, _ = w.Write([]byte(strings.Repeat("x", 6)))
		default:
			_, _ = w.Write([]byte("bytes"))
		}
	})
	got, err := d.Get(context.Background(), "app_one-1-abc-画面.png", 10)
	if err != nil || string(got) != "bytes" {
		t.Fatalf("読めない: %q %v", got, err)
	}
	if gotMethod != http.MethodGet || gotPath != "/box/app_one-1-abc-画面.png" {
		t.Errorf("読んだ先が違う: %s %s", gotMethod, gotPath)
	}
	for _, name := range []string{"big", "chunked"} {
		if _, err := d.Get(context.Background(), name, 10); err == nil {
			t.Errorf("%s: 上限より大きいものを読んだ", name)
		}
	}
	if _, err := d.Get(context.Background(), "gone", 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("無いことが伝わらない: %v", err)
	}
}

// 消しに行って無かったことは、失敗ではなく 1 つの結果。
func TestRemoveMissingIsNotFound(t *testing.T) {
	d, _ := newTestDAV(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	if err := d.Remove(context.Background(), "gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("無いことが伝わらない: %v", err)
	}
}

// その 1 件だけの断りと、どの実体でも同じになる失敗を分ける。
func TestRemoveRefused(t *testing.T) {
	status := 0
	d, _ := newTestDAV(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
	for code, refused := range map[int]bool{403: true, 409: true, 423: true, 401: false, 407: false, 408: false, 429: false, 500: false, 503: false, 307: false} {
		status = code
		err := d.Remove(context.Background(), "a.bin")
		if err == nil || errors.Is(err, ErrRefused) != refused || errors.Is(err, ErrNotFound) {
			t.Errorf("%d: 分け方が違う: %v", code, err)
		}
	}
}

// **転送は追わない。**追った先は、問い合わせた相手とは限らない。
func TestPutDoesNotFollowRedirect(t *testing.T) {
	hops := 0
	d, _ := newTestDAV(t, func(w http.ResponseWriter, r *http.Request) {
		hops++
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	})
	if _, err := d.Put(context.Background(), "a.bin", []byte("x")); err == nil {
		t.Fatal("転送を成功として扱っている")
	}
	if hops != 1 {
		t.Errorf("転送を追っている: %d 回", hops)
	}
}

// 置き場を書いていない設定は通す（添付を使わない構成）。書いたなら足りない項目で止める。
func TestConfigValidate(t *testing.T) {
	if err := (Config{}).Validate(); err != nil {
		t.Errorf("書いていない設定で止まっている: %v", err)
	}
	for _, c := range []Config{
		{BaseURL: "http://files.example.com/box", User: "u"}, // 平文
		{BaseURL: "https://files.example.com/box"},           // 利用者名が無い
		{BaseURL: "not a url", User: "u"},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("通してはいけない設定が通った: %+v", c)
		}
	}
	if err := (Config{BaseURL: "https://files.example.com/box", User: "u"}).Validate(); err != nil {
		t.Errorf("正しい設定で止まっている: %v", err)
	}
}

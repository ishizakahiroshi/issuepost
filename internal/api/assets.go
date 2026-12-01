// 部品の口。
//
//	GET /v1/component.js
//	GET /v1/component.css
//
// 埋め込んだ部品をそのまま返す（設計文書 §5）。**合言葉は要る。**取りに来るのは
// ブラウザではなく中継の口で、中継の口がアプリ自身の名前で配る（§4）。
// ブラウザから見えるのはいつも自分のアプリだけなので、アプリの CSP を広げずに済む。
package api

import (
	"bytes"
	"net/http"
	"time"

	"github.com/ishizakahiroshi/doorpost/respond"

	"github.com/ishizakahiroshi/issuepost/internal/component"
)

func (s *Server) handleComponent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		respond.Error(w, http.StatusMethodNotAllowed, respond.InvalidRequest)
		return
	}
	if c := s.authorizeCaller(w, r); c == nil {
		return
	}
	asset := component.JS()
	if r.URL.Path == "/v1/component.css" {
		asset = component.CSS()
	}
	h := w.Header()
	h.Set("Content-Type", asset.ContentType)
	h.Set("ETag", asset.ETag)
	// 毎回確かめに来させる。中身が同じなら 304 で済むので、配る量は増えない。
	// 古い部品が残り続けると、直しを入れても一部のアプリにだけ出ない。
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, asset.Name, time.Time{}, bytes.NewReader(asset.Body))
}

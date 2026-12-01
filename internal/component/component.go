// Package component は台帳が配る部品（設計文書 §5）を持つ。
//
// 部品は報告の窓・一覧と詳細・受け取りの設定を持つ素の JavaScript と CSS で、
// 各アプリは中継の口（§4）越しにこれを取りに来て、アプリ自身の名前で配る。
// **窓の直しを 1 か所で入れると、全部のアプリに出る**（受入条件 22）。
//
// 中身はバイナリに埋め込む。台帳を置いたマシンのファイルを読みに行く形にすると、
// 版と部品の中身がずれる。
package component

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

//go:embed assets/component.js
var js []byte

//go:embed assets/component.css
var css []byte

// Asset は配る 1 ファイル。
type Asset struct {
	Name        string
	ContentType string
	Body        []byte
	// ETag は中身のハッシュから作る。中身が同じなら、取りに来た側が持っているものを使える。
	ETag string
}

var (
	jsAsset  = newAsset("component.js", "text/javascript; charset=utf-8", js)
	cssAsset = newAsset("component.css", "text/css; charset=utf-8", css)
)

func newAsset(name, contentType string, body []byte) Asset {
	sum := sha256.Sum256(body)
	return Asset{
		Name:        name,
		ContentType: contentType,
		Body:        body,
		ETag:        `"` + hex.EncodeToString(sum[:16]) + `"`,
	}
}

// JS は部品の JavaScript。
func JS() Asset { return jsAsset }

// CSS は部品の CSS。
func CSS() Asset { return cssAsset }

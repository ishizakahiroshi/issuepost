package main

import (
	"bytes"
	"strings"
	"testing"
)

// 打ち間違えたサブコマンドを、サーバーの起動として扱わない。-h は 3 つの使い方を全部見せる。
func TestServeArgs(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		path string
		code int
		run  bool
	}{
		{"何も付けない", nil, "config.toml", 0, true},
		{"設定ファイルを渡す", []string{"-config", "a.toml"}, "a.toml", 0, true},
		{"サブコマンドの打ち間違い", []string{"clenup", "-dry-run"}, "", 2, false},
		{"設定のあとに余計な引数", []string{"-config", "a.toml", "case"}, "", 2, false},
		{"知らない指定", []string{"-confg", "a.toml"}, "", 2, false},
		{"使い方", []string{"-h"}, "", 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var errw bytes.Buffer
			path, code, run := serveArgs(c.args, &errw)
			if run != c.run || code != c.code || (run && path != c.path) {
				t.Errorf("path=%q code=%d run=%v", path, code, run)
			}
			if run {
				return
			}
			for _, want := range []string{"-config", "issuepost case show", "issuepost cleanup"} {
				if !strings.Contains(errw.String(), want) {
					t.Errorf("使い方に %q が無い:\n%s", want, errw.String())
				}
			}
		})
	}
	var errw bytes.Buffer
	if serveArgs([]string{"clenup"}, &errw); !strings.Contains(errw.String(), `"clenup"`) {
		t.Errorf("何を打ち間違えたかが分からない:\n%s", errw.String())
	}
}

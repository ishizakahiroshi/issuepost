package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ishizakahiroshi/issuepost/internal/cleanup"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 値はすべて合成。データベースの宛先は、手元で誰も待っていない番号。
const cleanupConfig = `
listen = "127.0.0.1:8090"
[database]
host = "127.0.0.1"
port = 1
name = "issuepost"
user = "issuepost"
password = "synthetic"
[[apps]]
name = "app_one"
keys = ["synthetic-key-for-tests-only-0000000001"]
envs = ["production"]
allow_ips = ["127.0.0.1"]
[[scopes]]
app = "app_one"
source = ["app_one"]
tenant = ["*"]
%DAYS%
[kinds]
values = ["bug"]
[statuses]
values = ["new", "done"]
open = ["new"]
terminal = ["done"]
initial = "new"
waiting = { new = "us", done = "none" }
[approval_states]
values = ["not_required", "pending", "on_hold"]
initial = "pending"
initial_free = "not_required"
hold = "on_hold"
`

const cleanupFiles = `
[attachments]
base_url = "http://127.0.0.1:1/files"
user = "issuepost"
password = "synthetic"
max_file_bytes = 1000
total_limit_bytes = 10000
`

// 期限を決めたアプリが無くても、添付の置き場があれば消し直しのために動かす。
func TestCleanupRunsWithoutExpiry(t *testing.T) {
	const days = "attachment_days_after_close = 31"
	for _, c := range []struct {
		name, days, files string
		code              int
		out, errw         string
	}{
		{"期限も置き場も無い", "", "", 0, "何もしない", ""},
		{"期限はあるが置き場が無い", days, "", 1, "", "添付の置き場が設定に無い"},
		// 動き始めて、データベースに届かずに止まる
		{"置き場だけある", "", cleanupFiles, 1, "leftover_checked=0", "定期実行の記録を始められない"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(strings.Replace(cleanupConfig, "%DAYS%", c.days, 1)+c.files), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errw bytes.Buffer
			code := runCleanup([]string{"-config", path}, &out, &errw)
			if code != c.code || !strings.Contains(out.String(), c.out) || !strings.Contains(errw.String(), c.errw) {
				t.Errorf("code=%d out=%q err=%q", code, out.String(), errw.String())
			}
		})
	}
}

// 消し直せなかったものがあれば、終了コードで気づける。
func TestCleanupExitCode(t *testing.T) {
	for _, c := range []struct {
		name string
		r    cleanup.Result
		err  error
		want int
	}{
		{"終わった", cleanup.Result{LeftoverChecked: 4, LeftoverRemoved: 1}, nil, 0},
		{"期限の分を消せない", cleanup.Result{CleanupCounts: store.CleanupCounts{Failed: 1}}, nil, 1},
		{"消し直せない", cleanup.Result{LeftoverChecked: 4, LeftoverFailed: 3}, nil, 1},
		{"途中で止まった", cleanup.Result{}, errors.New("synthetic"), 1},
	} {
		var out, errw bytes.Buffer
		if got := reportCleanup(c.r, c.err, false, &out, &errw); got != c.want {
			t.Errorf("%s: %d（%d のはず）", c.name, got, c.want)
		}
		if !strings.Contains(out.String(), " leftover_checked=") {
			t.Errorf("%s: 数が出ていない: %s", c.name, out.String())
		}
	}
}

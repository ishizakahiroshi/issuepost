package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/ishizakahiroshi/doorpost/config"

	"github.com/ishizakahiroshi/issuepost/internal/api"
	"github.com/ishizakahiroshi/issuepost/internal/blobs"
	"github.com/ishizakahiroshi/issuepost/internal/cleanup"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// runCleanup は `issuepost cleanup [-config path] [-dry-run]`。定期実行（systemd の timer など）から呼ぶ。
//
// 終了コード: 0 = 終わった / 1 = 動かせなかったか、消せないものがあった / 2 = 使い方の誤り
func runCleanup(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cleanup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", "config.toml", "設定ファイル（TOML）のパス")
	dryRun := fs.Bool("dry-run", false, "数えるだけで、消さない")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}

	var cfg api.Config
	if err := config.Load(*path, &cfg); err != nil {
		fmt.Fprintf(stderr, "中止する: %v\n", err)
		return 1
	}
	rules := cfg.AttachmentRules()
	if !cfg.Attachments.Configured() {
		if len(rules) == 0 {
			fmt.Fprintln(stdout, "期限を決めたアプリも、添付の置き場も無いので、何もしない")
			return 0
		}
		fmt.Fprintln(stderr, "中止する: 期限はあるが、添付の置き場が設定に無い")
		return 1
	}
	files, err := blobs.New(cfg.Attachments.Config)
	if err != nil {
		fmt.Fprintf(stderr, "中止する: %v\n", err)
		return 1
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		fmt.Fprintf(stderr, "中止する: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	// 期限を決めたアプリが無くても、人が消した添付の消し直しだけは動かす。
	r, err := cleanup.Run(ctx, st, files, rules, time.Now(), *dryRun)
	return reportCleanup(r, err, *dryRun, stdout, stderr)
}

// reportCleanup は結果を 1 行で出し、終了コードを返す。
func reportCleanup(r cleanup.Result, err error, dryRun bool, stdout, stderr io.Writer) int {
	fmt.Fprintf(stdout, "dry_run=%t targeted=%d targeted_bytes=%d deleted=%d failed=%d bytes_freed=%d more=%t"+
		" leftover_checked=%d leftover_removed=%d leftover_failed=%d\n",
		dryRun, r.Targeted, r.TargetedBytes, r.Deleted, r.Failed, r.BytesFreed, r.More,
		r.LeftoverChecked, r.LeftoverRemoved, r.LeftoverFailed)
	if err != nil {
		fmt.Fprintf(stderr, "途中で止まった: %v\n", err)
		return 1
	}
	if r.Failed > 0 || r.LeftoverFailed > 0 {
		return 1
	}
	return 0
}

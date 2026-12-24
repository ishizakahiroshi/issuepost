// issuepost は複数のアプリが受け取った案件を 1 か所へ集める台帳である。
//
// このプロセスが持つのは受け口と、その下のデータベースだけ。案件を 1 件受け取り、
// 番号を発行して保存し、番号を返す。**送れなかったら、送ったことにしない。**
//
// `issuepost case show|set ...` は、同じ受け口を運営側の合言葉で呼ぶコマンド（internal/cli）。
// `issuepost cleanup` は、期限の来た添付と、人が消したのに残った添付の実体を消す定期実行の入口（internal/cleanup）。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ishizakahiroshi/doorpost/config"
	"github.com/ishizakahiroshi/doorpost/oplog"

	"github.com/ishizakahiroshi/issuepost/internal/api"
	"github.com/ishizakahiroshi/issuepost/internal/blobs"
	"github.com/ishizakahiroshi/issuepost/internal/cli"
	"github.com/ishizakahiroshi/issuepost/internal/notify"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "case" {
		os.Exit(cli.Run(os.Args[2:], cli.IO{Env: os.Getenv, In: pipedStdin(), Out: os.Stdout, Err: os.Stderr}))
	}

	if len(os.Args) > 1 && os.Args[1] == "cleanup" {
		os.Exit(runCleanup(os.Args[2:], os.Stdout, os.Stderr))
	}

	path, code, ok := serveArgs(os.Args[1:], os.Stderr)
	if !ok {
		os.Exit(code)
	}

	// 時刻を自分で出さない。常駐は systemd で、journald が 1 行ごとにホストの
	// 現地時刻を前置する。ここで別に時刻を足すと 1 行に 2 つ並び、片方がずれたときに
	// 気づけない。2 つの時計を合わせるより、1 つに減らすほうが後から狂わない。
	logger := oplog.New(os.Stdout)
	std := logger.Std()

	var cfg api.Config
	if err := config.Load(path, &cfg); err != nil {
		// 設定が通らないまま起動しない。穴の空いた状態で動くより止まるほうがよい。
		std.Fatalf("起動を中止する: %v", err)
	}

	for _, src := range cfg.SourcesClosedToRelay() {
		// 起動は続ける。中継の口を通さない呼び方（合言葉で直接読む・issuepost case）では開ける。
		std.Printf("source %q の案件は、中継の口（relay）から詳細・返事・添付を開けない。中継を使うなら、source は英数字と _ - . だけにする", src)
	}

	st, err := store.Open(cfg.Database)
	if err != nil {
		std.Fatalf("起動を中止する: %v", err)
	}
	defer func() { _ = st.Close() }()

	// 繋がらないなら起動しない。台帳へ書けないプロセスにできることは 1 つも無く、
	// 受け口だけ開いていると、呼ぶ側から見て「動いているのに毎回失敗する」になる。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = st.Ping(ctx)
	var missing []string
	if err == nil {
		missing, _ = st.MissingSchema(ctx) // 引けなくても起動は止めない（知らせるだけの確認）
	}
	cancel()
	if err != nil {
		std.Fatalf("起動を中止する: %v", err)
	}
	for _, file := range missing {
		// 起動は続ける。足りない列に触らない口は動く。
		std.Printf("データベースに %s が流されていない。流すまで、書き込みの一部が ledger_unavailable になる", file)
	}

	// 添付の置き場。設定に無ければ nil のままで、添付の口だけが動かない。
	// **案件は受け付ける**（設計文書 §6）。
	var files api.Files
	if cfg.Attachments.Configured() {
		dav, err := blobs.New(cfg.Attachments.Config)
		if err != nil {
			std.Fatalf("起動を中止する: %v", err)
		}
		files = dav
	}

	srv := api.New(&cfg, st, files, logger)

	// 知らせ。送るのは要求の処理とは別の流れで、送れなくても要求は成功で返す（設計文書 §8）。
	// 中身の言葉は画面と同じ設定の日本語（[labels.ja]）。
	notifier := notify.New(&cfg.Notify, st, func(id string) string { return cfg.Label("ja", id) }, logger, nil)
	srv.SetNotifier(notifier)

	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	idle := make(chan struct{})
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer shutCancel()
		if err := httpSrv.Shutdown(shutCtx); err != nil {
			std.Printf("停止中にエラー: %v", err)
		}
		// 送っている途中の知らせを待つ。待ちきれなければそのまま止まる（送れなかった分は
		// 記録が残らないが、変更そのものは保存済み）。
		done := make(chan struct{})
		go func() { notifier.Wait(); close(done) }()
		select {
		case <-done:
		case <-shutCtx.Done():
			std.Printf("送っている途中の知らせを待たずに止める")
		}
		close(idle)
	}()

	// 起動の 1 行。接続先も鍵も出さない（設定にパスワードが入っている）。
	logger.Print(
		oplog.Str("listen", cfg.Listen),
		oplog.Int("apps", len(cfg.Apps)),
		oplog.Int("kinds", len(cfg.Kinds.Values)),
		oplog.Int("statuses", len(cfg.Statuses.Values)),
		oplog.Bool("attachments", files != nil),
		oplog.Bool("notify", cfg.Notify.Enabled),
	)

	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		std.Fatalf("起動できない: %v", err)
	}
	<-idle
}

const usage = `使い方:
  issuepost [-config <path>]                      台帳のサーバーを起動する
  issuepost cleanup [-config <path>] [-dry-run]   期限の来た添付と、人が消したのに残った添付の実体を消す（定期実行から呼ぶ）
  issuepost case show <番号>                      案件を読む
  issuepost case set <番号> <状態> --as <ref>     案件の状態を変える（返事は標準入力）

サーバーの指定:
`

// serveArgs はサーバーを起動するときの引数を読む。run が false なら、code で終わる。
//
// **余った引数があれば起動しない。**サブコマンドの打ち間違いを、起動として扱わないため。
func serveArgs(args []string, stderr io.Writer) (path string, code int, run bool) {
	fs := flag.NewFlagSet("issuepost", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	fs.StringVar(&path, "config", "config.toml", "設定ファイル（TOML）のパス")
	switch err := fs.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return "", 0, false
	case err != nil:
		return "", 2, false
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "知らないコマンド: %q\n\n", fs.Arg(0))
		fs.Usage()
		return "", 2, false
	}
	return path, 0, true
}

// pipedStdin は、標準入力が端末でなければ（パイプやファイルなら）それを返す。
// 端末なら nil。返事を渡さずに打ったコマンドが、入力を待ち続けないようにする。
//
// 戻り値を *os.File にしない。nil の *os.File を io.Reader に入れると nil ではなくなり、
// 読みに行って失敗する。
func pipedStdin() io.Reader {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice != 0 {
		return nil
	}
	return os.Stdin
}

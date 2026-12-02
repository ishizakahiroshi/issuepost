// パネルの数字（設計文書 §5）。
//
// **数える範囲は 4 枚とも同じ。**設定の open に入っている状態の案件だけを、
// 期間で区切らずに数える。揃えないと、同じ画面の数字がアプリごとに違う意味になる。
//
// **範囲（[Filter]）は 5 枚すべてに掛かる。**顧客側の画面が自社の横断の数字を
// 引けないことは、画面ではなくここで決まる。
package store

import (
	"context"
	"fmt"
	"strings"
)

// Tally は「何が何件か」の 1 行。
type Tally struct {
	Key   string
	Count int
}

// Panels は画面 1 枚ぶんの数字。
//
// ByStatus を「誰待ちか」へ変えるのはここではない。**進み具合と誰待ちは別の軸**で、
// 対応は設定（statuses.waiting）が持つ（設計文書 §5）。この層は状態のまま数える。
type Panels struct {
	// Open は数えた母数。open に入っている状態の案件の総数。
	Open int
	// Overdue は約束した期日を過ぎたもの。**「期限を過ぎた」はこれだけを指す。**
	Overdue  int
	ByStatus []Tally
	ByScreen []Tally
	ByKind   []Tally
	// BySource はアプリ別の内訳。**運営側の画面にだけ置く 5 枚目**（設計文書 §5）。
	BySource []Tally
}

// Panels は 5 枚ぶんの数字をまとめて引く。
//
// open は設定の statuses.open。空で呼ばれたら数えない（0 件で返す）。
// 空を「全部」と読むと、終わった案件まで数えた数字が画面に出る。
func (s *Store) Panels(ctx context.Context, f Filter, open []string, screenLimit int) (Panels, error) {
	var p Panels
	if len(open) == 0 {
		return p, nil
	}
	scope, scopeArgs := f.where()

	// 共通の絞り込み。以降の 5 本はすべてこれを前置きする。
	where := " WHERE c.status IN (" + placeholders(len(open)) + ")" + scope
	base := make([]any, 0, len(open)+len(scopeArgs))
	for _, v := range open {
		base = append(base, v)
	}
	base = append(base, scopeArgs...)

	// 期限を過ぎた。CURDATE() ではなく UTC_DATE() を使う。
	// 日時はすべて UTC で保存すると決めてあり、接続も UTC に固定してあるが、
	// CURDATE() はサーバの現地時刻を見るので、ここだけ 1 日ずれる余地が残る。
	row := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*), COUNT(c.promised_due < UTC_DATE() OR NULL) FROM cases c"+where,
		base...)
	if err := row.Scan(&p.Open, &p.Overdue); err != nil {
		return Panels{}, fmt.Errorf("store: 期限のパネルを引けない")
	}

	for _, q := range []struct {
		column string
		into   *[]Tally
		limit  int
	}{
		{"c.status", &p.ByStatus, 0},
		{"c.kind", &p.ByKind, 0},
		{"c.source", &p.BySource, 0},
		{"c.screen_id", &p.ByScreen, screenLimit},
	} {
		got, err := s.tally(ctx, q.column, where, base, q.limit)
		if err != nil {
			return Panels{}, err
		}
		*q.into = got
	}
	return p, nil
}

// tally は 1 列ぶんの件数を多い順に返す。limit が 0 なら全部。
func (s *Store) tally(ctx context.Context, column, where string, args []any, limit int) ([]Tally, error) {
	q := "SELECT " + column + " AS k, COUNT(*) AS n FROM cases c" + where +
		" GROUP BY k ORDER BY n DESC, k ASC"
	if limit > 0 {
		q += " LIMIT ?"
		args = append(append([]any{}, args...), limit)
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: %s のパネルを引けない", strings.TrimPrefix(column, "c."))
	}
	defer func() { _ = rows.Close() }()

	var out []Tally
	for rows.Next() {
		var t Tally
		if err := rows.Scan(&t.Key, &t.Count); err != nil {
			return nil, fmt.Errorf("store: パネルの行を読めない")
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: パネルを読み切れない")
	}
	return out, nil
}

// 表の形が、このプログラムの前提にそろっているか。
package store

import (
	"context"
	"fmt"
	"strings"
)

// schemaNeeds は、sql/ のどのファイルを流すと、どの列（と ENUM の値）がそろうか。
// **sql/ に足したら、ここにも足す。**
var schemaNeeds = []struct {
	file, column, value string
}{
	{"sql/0001_initial.sql", "cases.number", ""},
	{"sql/0002_component_and_notify.sql", "cases.assignee_ref", ""},
	{"sql/0002_component_and_notify.sql", "notify_deliveries.result", ""},
	{"sql/0003_category_and_filters.sql", "cases.category", ""},
	{"sql/0004_triage_and_approval_request.sql", "case_events.event_type", "'approval_follow'"},
	{"sql/0004_triage_and_approval_request.sql", "notify_deliveries.trigger_type", "'approval_request'"},
}

const columnsSQL = `
SELECT CONCAT(TABLE_NAME, '.', COLUMN_NAME), COLUMN_TYPE
  FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE()`

// MissingSchema は、まだ流していない sql/ のファイルを順に返す。全部そろっていれば空。
//
// 流し忘れたまま新しい版へ入れ替えても、起動と /v1/health は成功し、書き込みだけが毎回失敗する。
// 起動のときに名指しできるようにする。
func (s *Store) MissingSchema(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, columnsSQL)
	if err != nil {
		return nil, fmt.Errorf("store: 表の形を引けない")
	}
	defer func() { _ = rows.Close() }()
	columns := map[string]string{}
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			return nil, fmt.Errorf("store: 表の形を読めない")
		}
		columns[strings.ToLower(name)] = kind
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 表の形を読み切れない")
	}
	return missingSchema(columns), nil
}

// missingSchema は、列の名前（表.列）と型から、足りないファイルを選ぶ。
func missingSchema(columns map[string]string) []string {
	var out []string
	for _, n := range schemaNeeds {
		kind, has := columns[n.column]
		if has && strings.Contains(kind, n.value) {
			continue
		}
		if len(out) == 0 || out[len(out)-1] != n.file {
			out = append(out, n.file)
		}
	}
	return out
}

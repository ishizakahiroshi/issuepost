package notify

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// ctxStore は、context が切れていれば書けない台帳（実物のドライバと同じ）。
type ctxStore struct{ *fakeStore }

func (s ctxStore) RecordDeliveries(ctx context.Context, rows []store.Delivery) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.fakeStore.RecordDeliveries(ctx, rows)
}

func (s ctxStore) MarkReplyDelivered(ctx context.Context, id uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.fakeStore.MarkReplyDelivered(ctx, id)
}

func (s ctxStore) SetEndpointStatus(ctx context.Context, tenant, p, status string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.fakeStore.SetEndpointStatus(ctx, tenant, p, status)
}

// 返事の遅い宛先が続いて 1 件の時間を使い切っても、送った結果は全員ぶん残る。
// 送れなかった人は「試していない」と残し、試して時間切れになった人と分ける。
func TestResultsSurviveBudget(t *testing.T) {
	es := newEndpointServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/"+reporter) {
			w.WriteHeader(http.StatusOK)
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	cfg := testConfig(t, func(c *Config) { c.EndpointAllowedHosts = []string{es.host()} })
	st := newFakeStore()
	st.notice.People = nil
	for i := 0; i < 4; i++ {
		st.notice.People = append(st.notice.People, fmt.Sprintf("u-%d", 2000+i))
	}
	for _, p := range append([]string{reporter}, st.notice.People...) {
		st.endpoints[p] = seal(t, cfg, es.url("/api/webhook/"+p), p)
	}
	n, logs := newTestNotifier(cfg, ctxStore{st}, es.srv.Client().Transport)
	n.budget = 500 * time.Millisecond

	n.Dispatch(Event{CaseID: 12, Trigger: TriggerReply, TriggerID: 7, Actor: operator, Text: "直りました。"})
	n.Wait()

	if got := st.result(reporter, RouteEndpoint); got != ResultOK {
		t.Errorf("届いた人の結果が残っていない: %q\n%s", got, logs.String())
	}
	if len(st.delivered) != 1 || st.delivered[0] != 7 {
		t.Errorf("返事が届いた日時が残っていない: %+v", st.delivered)
	}
	if got := st.result("u-2000", RouteEndpoint); got != ResultTimeout {
		t.Errorf("時間切れになった人の結果が違う: %q", got)
	}
	if st.statuses["u-2000"] != ResultTimeout {
		t.Errorf("受け取り先の直近の結果が残っていない: %q", st.statuses["u-2000"])
	}
	for _, p := range st.notice.People[1:] {
		if got := st.result(p, RouteEndpoint); got != ResultNotAttempted {
			t.Errorf("%s: 試していない人の結果が違う: %q", p, got)
		}
		if got, has := st.statuses[p]; has {
			t.Errorf("%s: 試していないのに、受け取り先の結果を書いた: %q", p, got)
		}
	}
}

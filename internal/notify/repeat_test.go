package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// RoomKnowsAnomaly は、store の文（roomKnowsAnomalySQL）と同じ見方をする代わり。
func (s *fakeStore) RoomKnowsAnomaly(_ context.Context, id uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.knowsErr != nil {
		return false, s.knowsErr
	}
	c := s.cases[id]
	for _, r := range s.rows {
		o := s.cases[r.CaseID]
		if r.CaseID != id && !s.closed[r.CaseID] && r.Trigger == TriggerNewCase &&
			(r.Result == ResultOK || r.Result == "skipped_repeat") &&
			o.Source == c.Source && o.TenantRef == c.TenantRef && o.Environment == c.Environment && o.Fingerprint == c.Fingerprint {
			return true, nil
		}
	}
	return false, nil
}

// anomalyRoom は、検知した異常の案件を id ごとに持つ台帳と、部屋の代わりを用意する。
func anomalyRoom(t *testing.T, h http.HandlerFunc) (*fakeStore, *Notifier, *atomic.Int32) {
	t.Helper()
	var posted atomic.Int32
	room := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posted.Add(1)
		if h != nil {
			h(w, r)
		}
	}))
	t.Cleanup(room.Close)
	st := newFakeStore()
	st.cases, st.closed = map[uint64]store.Notice{}, map[uint64]bool{}
	for id := uint64(1); id <= 20; id++ {
		st.cases[id] = store.Notice{Number: "app_one-1", Source: "app_one", TenantRef: "tenant_a", Title: "保存が 500",
			Origin: "detected", Environment: "production", Fingerprint: strings.Repeat("a", 64)}
	}
	n, _ := newTestNotifier(testConfig(t, func(c *Config) { c.OperatorRoom = Room{URL: room.URL + "/r"} }), st, nil)
	return st, n, &posted
}

func (n *Notifier) newCase(id uint64) {
	n.Dispatch(Event{CaseID: id, Trigger: TriggerNewCase})
	n.Wait()
}

// 同じ異常が続いても、部屋へは最初の 1 回だけ。全部終わったあとにまた起きたら、もう一度送る。
func TestSameAnomalyToldOnce(t *testing.T) {
	st, n, posted := anomalyRoom(t, nil)
	n.newCase(1)
	n.newCase(2)
	n.newCase(3)
	if got := posted.Load(); got != 1 {
		t.Fatalf("同じ異常 3 件で %d 回知らせた", got)
	}
	if len(st.rows) != 3 || st.rows[0].Result != ResultOK || st.rows[2].Result != "skipped_repeat" {
		t.Errorf("記録が違う: %+v", st.rows)
	}
	// 最初の 1 件だけを終わらせても、残りが続いているあいだは送らない。
	st.closed[1] = true
	n.newCase(4)
	if got := posted.Load(); got != 1 {
		t.Errorf("続いている異常をまた知らせた: %d 回", got)
	}
	st.closed[2], st.closed[3], st.closed[4] = true, true, true
	n.newCase(5)
	if got := posted.Load(); got != 2 {
		t.Errorf("終わったあとに起きた異常を知らせていない: %d 回", got)
	}
}

// 環境・顧客・アプリ・指紋のどれかが違えば別の異常。人の報告は何件でも送る。
func TestDifferentAnomaliesAreTold(t *testing.T) {
	st, n, posted := anomalyRoom(t, nil)
	change := map[uint64]func(*store.Notice){
		2: func(c *store.Notice) { c.Environment = "staging" },
		3: func(c *store.Notice) { c.TenantRef = "tenant_b" },
		4: func(c *store.Notice) { c.Source = "app_two" },
		5: func(c *store.Notice) { c.Fingerprint = strings.Repeat("b", 64) },
		6: func(c *store.Notice) { c.Origin, c.Fingerprint, c.ReporterRef = "human", "", reporter },
		7: func(c *store.Notice) { c.Origin, c.Fingerprint, c.ReporterRef = "human", "", reporter },
	}
	for id, f := range change {
		c := st.cases[id]
		f(&c)
		st.cases[id] = c
	}
	for id := uint64(1); id <= 7; id++ {
		n.newCase(id)
	}
	if got := posted.Load(); got != 7 {
		t.Errorf("別の案件 7 件のうち %d 件しか知らせていない", got)
	}
}

// 前の知らせが届いていないか、確かめられないときは省かない。
func TestAnomalyIsToldUntilDelivered(t *testing.T) {
	var broken atomic.Bool
	broken.Store(true)
	st, n, posted := anomalyRoom(t, func(w http.ResponseWriter, _ *http.Request) {
		if broken.Load() {
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	n.newCase(1)
	broken.Store(false)
	n.newCase(2)
	n.newCase(3)
	if got := posted.Load(); got != 2 || st.rows[1].Result != ResultOK {
		t.Errorf("届かなかった異常を次の 1 件で知らせていない: %d 回 %+v", got, st.rows)
	}
	st.knowsErr = errors.New("引けない")
	n.newCase(4)
	if got := posted.Load(); got != 3 {
		t.Errorf("確かめられないのに省いた: %d 回", got)
	}
}

// 一度に届いた同じ異常も 1 通。前の 1 通を送り終える前でも重ねて送らない。
func TestAnomalyBurstIsToldOnce(t *testing.T) {
	_, n, posted := anomalyRoom(t, func(http.ResponseWriter, *http.Request) { time.Sleep(200 * time.Millisecond) })
	for id := uint64(1); id <= 20; id++ {
		n.Dispatch(Event{CaseID: id, Trigger: TriggerNewCase})
	}
	n.Wait()
	if got := posted.Load(); got != 1 {
		t.Errorf("一度に来た同じ異常 20 件で %d 回知らせた", got)
	}
}

// 一度に届いた同じ異常のうち、先の 1 通が届かなければ、待っていた分で送り直す。
// 送らなかった案件にも結果の行を残し、知らせた 1 件だけを終わらせても、また知らせ始めない。
func TestAnomalyBurstSurvivesFailedFirst(t *testing.T) {
	var tries atomic.Int32
	st, n, posted := anomalyRoom(t, func(w http.ResponseWriter, _ *http.Request) {
		first := tries.Add(1) == 1
		time.Sleep(200 * time.Millisecond)
		if first {
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	for id := uint64(1); id <= 5; id++ {
		n.Dispatch(Event{CaseID: id, Trigger: TriggerNewCase})
	}
	n.Wait()
	if got := posted.Load(); got != 2 {
		t.Errorf("先の 1 通が届かなかったあと、待っていた分で送り直していない: %d 回", got)
	}
	results, told := map[string]int{}, uint64(0)
	for _, r := range st.rows {
		results[r.Result]++
		if r.Result == ResultOK {
			told = r.CaseID
		}
	}
	if len(st.rows) != 5 || results[ResultHTTPError] != 1 || results[ResultOK] != 1 || results[ResultSkippedRepeat] != 3 {
		t.Fatalf("案件ごとの結果が残っていない: %+v", st.rows)
	}
	st.closed[told] = true
	n.newCase(6)
	if got := posted.Load(); got != 2 {
		t.Errorf("続いている異常をまた知らせた: %d 回", got)
	}
}

// 部屋がずっと止まっていても、送る試みは数通で済み、送れなかったことは案件ごとに残る。次に届いた 1 件でまた試す。
func TestAnomalyBurstToDeadRoom(t *testing.T) {
	st, n, posted := anomalyRoom(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.WriteHeader(http.StatusBadGateway)
	})
	for id := uint64(1); id <= 19; id++ {
		n.Dispatch(Event{CaseID: id, Trigger: TriggerNewCase})
	}
	n.Wait()
	tried := posted.Load()
	if tried < 2 || tried > 5 || len(st.rows) != 19 {
		t.Errorf("%d 回試して、結果は %d 行", tried, len(st.rows))
	}
	for _, r := range st.rows {
		if r.Result != ResultHTTPError && r.Result != ResultNotAttempted {
			t.Errorf("届いていないのに %s と残した", r.Result)
		}
	}
	n.newCase(20)
	if got := posted.Load(); got != tried+1 {
		t.Errorf("届いていない異常を次の 1 件で試していない: %d 回", got)
	}
}

package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ishizakahiroshi/doorpost/oplog"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 送った結果の語。notify_deliveries.result と notify_endpoints.last_status に入る。
const (
	ResultOK              = "ok"
	ResultSkippedDisabled = "skipped_disabled"
	ResultNoRoute         = "no_route"
	ResultHTTPError       = "http_error"
	ResultBadResponse     = "bad_response"
	ResultTimeout         = "timeout"
	ResultNetwork         = "network"
	// ResultNotAllowed は、宛先がいまの設定で許されない（設定が変わった・鍵が無い）。
	ResultNotAllowed = "not_allowed"
	// ResultNoEndpoint は、試しに送ろうとしたが受け取り先が登録されていない。
	ResultNoEndpoint = "no_endpoint"
	// ResultNotAttempted は、送信待ちの列が満杯か、1 つの出来事にかける時間を使い切って、
	// 送信処理を試行できなかった。まとめて届いた同じ異常の代表の 1 通が、部屋へ届かなかったときも。
	ResultNotAttempted = "not_attempted"
	// ResultSkippedRepeat は、同じ異常の終わっていない案件を既に部屋へ知らせてあるので送らなかった。
	ResultSkippedRepeat = store.ResultSkippedRepeat
)

// 届け方。notify_deliveries.route に入る。
const (
	RouteRelay        = "relay"
	RouteEndpoint     = "endpoint"
	RouteOperatorRoom = "operator_room"
)

// 何が起きて送ったか。notify_deliveries.trigger_type に入る。
const (
	TriggerStatus   = store.EventStatus
	TriggerApproval = store.EventApproval
	TriggerAssignee = store.EventAssignee
	TriggerReply    = "reply"
	TriggerNewCase  = "new_case"
	// TriggerApprovalRequest は、承認待ちになった案件を、承認できる人へ知らせるもの。
	TriggerApprovalRequest = "approval_request"
)

// 中継の応答の status の語（中継の形・取り決め 3）。
const (
	relaySent          = "sent"
	relayNoDestination = "no_destination"
)

// maxResponseBytes は相手の応答を読む上限。知らせの応答に大きいものは要らない。
const maxResponseBytes = 64 << 10

// maxConcurrent は同時に送る流れ（働き手）の数。
const maxConcurrent = 8

// queueSize は送るのを待てる出来事の数。**溢れたら積まずに捨て、運用ログに 1 行残す。**
//
// 待つ出来事ごとに流れを起こす形にすると、中継や運営側の部屋が遅い・止まっているあいだ、
// 返事や新しい報告の数だけ流れと本文がメモリに積み上がる（500 件で約 500 MiB を実測）。
const queueSize = 256

// Store は知らせが読み書きする先。*store.Store が満たす。
type Store interface {
	CaseForNotice(ctx context.Context, caseID uint64) (store.Notice, bool, error)
	DisabledAmong(ctx context.Context, tenant string, refs []string) (map[string]bool, error)
	EndpointsFor(ctx context.Context, tenant string, refs []string) (map[string]store.Endpoint, error)
	Endpoint(ctx context.Context, tenant, person string) (store.Endpoint, bool, error)
	SetEndpointStatus(ctx context.Context, tenant, person, status string) error
	RecordDeliveries(ctx context.Context, rows []store.Delivery) error
	MarkReplyDelivered(ctx context.Context, replyID uint64) error
	RoomKnowsAnomaly(ctx context.Context, caseID uint64) (bool, error)
}

// Change は 1 つの変更。状態・承認・担当のどれか。
type Change struct {
	What string // TriggerStatus / TriggerApproval / TriggerAssignee
	From string
	To   string
}

// Event は知らせる出来事 1 つ。受け口が、保存できたあとに渡す。
type Event struct {
	CaseID uint64
	// Trigger は何が起きたか。1 回の変更で状態と承認が同時に変わったときは、
	// 先に変わったもの（状態 → 承認 → 担当の順）を入れ、Changes に全部を並べる。
	// 返事を一緒に足したときは reply を入れ、変わったものも Changes に並べて 1 通で送る。
	Trigger   string
	TriggerID uint64 // case_events か case_replies の行。new_case は 0
	// Actor は変えた人。**この人には送らない。**
	Actor   string
	Changes []Change
	// Text は返事の本文か、変更の理由。どちらも長ければ切って載せる。
	Text string
	// To は知らせる相手。**空なら、報告した人と「同じです」を押した人。**
	// 承認のお願いのように、案件に関わっていない人へ知らせるときだけ入れる。
	To []string
	// ToTenant は To の人たちの顧客。受け取らない設定と受け取り先は、この顧客で引く
	// （承認する人が、案件の顧客とは別の顧客にいるアプリがある）。
	ToTenant string
	// Resend は人が押した送り直し。変わった中身の代わりに、いまの状態を載せる。
	Resend bool
}

// droppedEvent は、列が満杯で送信を試行できなかった出来事の最小限の記録。
// 本文は持たない（メモリと閲覧範囲を広げない）。
type droppedEvent struct {
	CaseID    uint64
	Trigger   string
	TriggerID uint64
	Route     string
}

// Notifier は知らせを送る。
type Notifier struct {
	cfg    *Config
	st     Store
	label  func(string) string
	logger *oplog.Logger
	client *http.Client
	queue  chan Event
	drops  chan droppedEvent
	start  sync.Once
	wg     sync.WaitGroup
	// budget は 1 つの出来事にかける時間の上限。送る相手が何人いても、ここで切る。
	budget time.Duration
	// anomalies は、いま部屋へ送っている途中の異常と、そのあいだに届いた同じ異常。同時に送らないため。
	anomalies   map[anomalyKey][]roomNotice
	anomaliesMu sync.Mutex
}

// New は知らせを送る口を作る。cfg は [Config.Validate] を通したもの。
//
// label は識別子を画面の言葉（日本語）にする。transport は送る経路で、nil なら既定。
// **転送（リダイレクト）は追わない。**追った先は、登録した相手とは限らない（設計文書 §8）。
func New(cfg *Config, st Store, label func(string) string, logger *oplog.Logger, transport http.RoundTripper) *Notifier {
	if logger == nil {
		logger = oplog.Wrap(nil)
	}
	if label == nil {
		label = func(id string) string { return id }
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &Notifier{
		cfg:    cfg,
		st:     st,
		label:  label,
		logger: logger,
		client: &http.Client{
			Transport: transport,
			Timeout:   cfg.Timeout(),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		queue:     make(chan Event, queueSize),
		drops:     make(chan droppedEvent, queueSize),
		budget:    3*cfg.Timeout() + 30*time.Second,
		anomalies: map[anomalyKey][]roomNotice{},
	}
}

// Dispatch は知らせを送る列に積んで、すぐ戻る。**要求の処理を待たせない。**
//
// 送れても送れなくても、呼んだ側の結果は変わらない。結果は notify_deliveries に残る。
// 列が溢れていれば積まずに捨て、運用ログに queue_full を 1 行残す。
func (n *Notifier) Dispatch(ev Event) {
	if n == nil || !n.cfg.Enabled {
		return
	}
	n.start.Do(func() {
		for i := 0; i < maxConcurrent; i++ {
			go n.work()
		}
		go n.recordDrops()
	})
	// 載せるのは先頭の maxTextRunes 文字だけ。待つあいだ本文を丸ごと持たない。
	// 1 文字多く残すのは、組み立てるときに「切った」印（…）を付けられるように。
	if utf8.RuneCountInString(ev.Text) > maxTextRunes {
		ev.Text = string([]rune(ev.Text)[:maxTextRunes+1])
	}
	n.wg.Add(1)
	select {
	case n.queue <- ev:
	default:
		n.logger.Print(oplog.Str("op", "notify"), oplog.Str("trigger", ev.Trigger), oplog.Str("error", "queue_full"))
		if ev.Trigger == TriggerNewCase && !n.cfg.OperatorRoom.On() {
			n.wg.Done()
			return
		}
		route := RouteEndpoint
		if ev.Trigger == TriggerNewCase {
			route = RouteOperatorRoom
		} else if len(n.cfg.Relays) > 0 {
			route = RouteRelay
		}
		select {
		case n.drops <- droppedEvent{CaseID: ev.CaseID, Trigger: ev.Trigger, TriggerID: ev.TriggerID, Route: route}:
		default:
			n.wg.Done()
		}
	}
}

// recordDrops は列が満杯で送信を試行できなかった出来事を案件の配送履歴へ残す。
func (n *Notifier) recordDrops() {
	for d := range n.drops {
		n.recordDropSafely(d)
	}
}

// recordContext は、送った結果を残すための context。
//
// **送る側の時間の上限と分ける。**同じものを使うと、遅い宛先が時間を使い切ったときに、
// 届いた人の分まで結果が 1 行も残らない。
func recordContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

func (n *Notifier) recordDropSafely(d droppedEvent) {
	defer n.wg.Done()
	defer func() {
		if v := recover(); v != nil {
			n.logger.Print(oplog.Str("op", "notify"), oplog.Str("error", "notify_panic"))
		}
	}()
	ctx, cancel := recordContext()
	defer cancel()
	row := store.Delivery{
		CaseID:    d.CaseID,
		Trigger:   d.Trigger,
		TriggerID: d.TriggerID,
		Route:     d.Route,
		Result:    ResultNotAttempted,
	}
	if err := n.st.RecordDeliveries(ctx, []store.Delivery{row}); err != nil {
		n.logger.Print(oplog.Str("op", "notify"), oplog.Str("trigger", d.Trigger), oplog.Str("error", "deliveries_unwritable"))
	}
}

// work は列から 1 つずつ取り出して送る。働き手は maxConcurrent 個で、増えない。
func (n *Notifier) work() {
	for ev := range n.queue {
		n.deliverSafely(ev)
	}
}

// deliverSafely は 1 つ送る。送る流れが落ちても、台帳そのものと働き手は落とさない。
func (n *Notifier) deliverSafely(ev Event) {
	defer n.wg.Done()
	defer func() {
		if v := recover(); v != nil {
			n.logger.Print(oplog.Str("op", "notify"), oplog.Str("error", "notify_panic"))
		}
	}()
	n.deliver(ev)
}

// Wait は始めた流れがすべて終わるまで待つ。止めるときとテストで使う。
func (n *Notifier) Wait() {
	if n == nil {
		return
	}
	n.wg.Wait()
}

func (n *Notifier) deliver(ev Event) {
	ctx, cancel := context.WithTimeout(context.Background(), n.budget)
	defer cancel()

	notice, found, err := n.st.CaseForNotice(ctx, ev.CaseID)
	if err != nil || !found {
		n.logger.Print(oplog.Str("op", "notify"), oplog.Str("error", "case_unreadable"))
		return
	}
	link := n.cfg.CaseURL(notice.Source, notice.Number)
	msg := compose(notice, ev, n.label, link)

	if ev.Trigger == TriggerNewCase {
		room := forRoom(notice, ev, n.label, link, n.cfg.OperatorRoom.forSource(notice.Source))
		n.toOperatorRoom(ctx, ev, notice, room)
		return
	}

	rcpts, tenant := Recipients(notice.ReporterRef, notice.People, ev.Actor), notice.TenantRef
	if ev.Trigger == TriggerApprovalRequest {
		rcpts, tenant = Recipients("", ev.To, ev.Actor), ev.ToTenant
	}
	if len(rcpts) == 0 {
		return
	}
	disabled, err := n.st.DisabledAmong(ctx, tenant, rcpts)
	if err != nil {
		n.logger.Print(oplog.Str("op", "notify"), oplog.Str("number", notice.Number), oplog.Str("error", "prefs_unreadable"))
		return
	}

	relay := n.cfg.RelayFor(tenant)
	skipRoute := RouteEndpoint
	if relay != nil {
		skipRoute = RouteRelay
	}

	row := func(person, route, result string) store.Delivery {
		return store.Delivery{
			CaseID: ev.CaseID, Trigger: ev.Trigger, TriggerID: ev.TriggerID,
			PersonRef: person, Route: route, Result: result,
		}
	}

	var (
		rows     []store.Delivery
		active   []string
		fallback []string
		final    = map[string]string{}
	)
	for _, p := range rcpts {
		if disabled[p] {
			rows = append(rows, row(p, skipRoute, ResultSkippedDisabled))
			continue
		}
		active = append(active, p)
	}

	if relay != nil && len(active) > 0 {
		results := n.sendRelay(ctx, relay, msg, active)
		for _, p := range active {
			r := results[p]
			rows = append(rows, row(p, RouteRelay, r))
			final[p] = r
			// 中継が届けられなかった人だけ、本人の登録へ回す。
			if r == ResultNoRoute {
				fallback = append(fallback, p)
			}
		}
	} else {
		fallback = active
	}

	if len(fallback) > 0 {
		eps, err := n.st.EndpointsFor(ctx, tenant, fallback)
		if err != nil {
			n.logger.Print(oplog.Str("op", "notify"), oplog.Str("number", notice.Number), oplog.Str("error", "endpoints_unreadable"))
			eps = nil
		}
		for _, p := range fallback {
			ep, ok := eps[p]
			if !ok {
				// 中継も本人の登録も無い。中継を通ったなら、その行が既に no_route を言っている。
				if relay == nil {
					rows = append(rows, row(p, RouteEndpoint, ResultNoRoute))
					final[p] = ResultNoRoute
				}
				continue
			}
			if ctx.Err() != nil {
				// この出来事にかける時間を使い切った。残りの人へは送らず、試していないと残す。
				rows = append(rows, row(p, RouteEndpoint, ResultNotAttempted))
				final[p] = ResultNotAttempted
				continue
			}
			r := n.sendToEndpoint(ctx, tenant, p, ep, msg)
			rows = append(rows, row(p, RouteEndpoint, r))
			final[p] = r
		}
	}

	recCtx, recCancel := recordContext()
	defer recCancel()
	if err := n.st.RecordDeliveries(recCtx, rows); err != nil {
		n.logger.Print(oplog.Str("op", "notify"), oplog.Str("number", notice.Number), oplog.Str("error", "deliveries_unwritable"))
	}
	// 返事が報告した人へ届いたときだけ、届いた日時を入れる。
	if ev.Trigger == TriggerReply && notice.ReporterRef != "" && final[notice.ReporterRef] == ResultOK {
		if err := n.st.MarkReplyDelivered(recCtx, ev.TriggerID); err != nil {
			n.logger.Print(oplog.Str("op", "notify"), oplog.Str("number", notice.Number), oplog.Str("error", "reply_unmarked"))
		}
	}

	// 1 件 1 行。**宛先の識別子も、宛先の URL も書かない。**
	ok, failed := 0, 0
	for _, r := range rows {
		if r.Result == ResultOK {
			ok++
		} else if r.Result != ResultSkippedDisabled {
			failed++
		}
	}
	n.logger.Print(
		oplog.Str("op", "notify"),
		oplog.Str("number", notice.Number),
		oplog.Str("trigger", ev.Trigger),
		oplog.Int("recipients", len(rcpts)),
		oplog.Int("ok", ok),
		oplog.Int("failed", failed),
	)
}

// anomalyKey は「同じ異常」の見分け。環境か顧客が違えば、別の異常として知らせる。
type anomalyKey struct{ source, tenant, environment, fingerprint string }

// roomNotice は、運営側の部屋へ知らせる案件 1 件。
type roomNotice struct {
	caseID uint64
	number string
	msg    message
}

// toOperatorRoom は新しい案件を運営側の部屋へ知らせる。部屋が設定に無いか、
// 止める設定（enabled = false）があれば送らない。
//
// **同じ異常は最初の 1 回だけ送る。**部屋へ知らせてある終わっていない案件があるときだけ省く。
// 前の知らせが届いていなければ、次の 1 件で送る（誰も知らないままにしない）。
// 送っているあいだに届いた同じ異常は、その結果が出てから、省くか送るかを決める。
func (n *Notifier) toOperatorRoom(ctx context.Context, ev Event, notice store.Notice, msg message) {
	if !n.cfg.OperatorRoom.On() {
		return
	}
	room := strings.TrimSpace(n.cfg.OperatorRoom.URL)
	batch := []roomNotice{{caseID: ev.CaseID, number: notice.Number, msg: msg}}
	if notice.Fingerprint == "" {
		n.recordRoom(batch, n.postForm(ctx, room, msg))
		return
	}

	key := anomalyKey{notice.Source, notice.TenantRef, notice.Environment, notice.Fingerprint}
	if !n.claimAnomaly(key, batch[0]) {
		return // いま送っている側が、結果を見て引き受ける
	}
	claimed := true
	defer func() {
		// 途中で落ちたときも外す。残すと、この異常を二度と知らせない。
		if claimed {
			n.anomaliesMu.Lock()
			delete(n.anomalies, key)
			n.anomaliesMu.Unlock()
		}
	}()
	known, err := n.st.RoomKnowsAnomaly(ctx, ev.CaseID)
	if err != nil {
		// 確かめられないときは送る。二重に届くほうが、届かないより軽い。
		n.logger.Print(oplog.Str("op", "notify"), oplog.Str("number", notice.Number), oplog.Str("error", "repeat_unreadable"))
	}
	for len(batch) > 0 {
		if !known {
			last := len(batch) - 1
			// 時間の上限は 1 通ごとに取り直す。待っていた分を、前の 1 通の時間切れに巻き込まない。
			sendCtx, cancel := context.WithTimeout(context.Background(), n.budget)
			r := n.postForm(sendCtx, room, batch[last].msg)
			cancel()
			n.recordRoom(batch[last:], r)
			batch, known = batch[:last], r == ResultOK
		}
		if known {
			n.recordRoom(batch, ResultSkippedRepeat)
		} else {
			n.recordRoom(batch, ResultNotAttempted)
		}
		// 結果を残し終えてから外す。先に外すと、次の 1 件が「まだ知らせていない」と読む。
		batch = n.nextAnomalies(key)
	}
	claimed = false
}

// claimAnomaly は、この異常を部屋へ送る役を取る。ほかの流れが送っている途中なら、その待ちに足して false。
func (n *Notifier) claimAnomaly(key anomalyKey, rn roomNotice) bool {
	n.anomaliesMu.Lock()
	defer n.anomaliesMu.Unlock()
	waiting, sending := n.anomalies[key]
	if sending {
		n.anomalies[key] = append(waiting, rn)
		return false
	}
	n.anomalies[key] = nil
	return true
}

// nextAnomalies は、送っているあいだに届いた同じ異常を取り出す。無ければ、送る役を降りて空を返す。
func (n *Notifier) nextAnomalies(key anomalyKey) []roomNotice {
	n.anomaliesMu.Lock()
	defer n.anomaliesMu.Unlock()
	waiting := n.anomalies[key]
	if len(waiting) == 0 {
		delete(n.anomalies, key)
		return nil
	}
	n.anomalies[key] = nil
	return waiting
}

// recordRoom は、部屋あての結果を案件ごとに 1 行残す。1 回の INSERT に入れるのは queueSize 行まで。
func (n *Notifier) recordRoom(notices []roomNotice, result string) {
	for len(notices) > 0 {
		part := notices[:min(len(notices), queueSize)]
		notices = notices[len(part):]
		rows := make([]store.Delivery, 0, len(part))
		for _, rn := range part {
			rows = append(rows, store.Delivery{CaseID: rn.caseID, Trigger: TriggerNewCase, Route: RouteOperatorRoom, Result: result})
		}
		ctx, cancel := recordContext()
		err := n.st.RecordDeliveries(ctx, rows)
		cancel()
		for _, rn := range part {
			if err != nil {
				n.logger.Print(oplog.Str("op", "notify"), oplog.Str("number", rn.number), oplog.Str("error", "deliveries_unwritable"))
			}
			n.logger.Print(
				oplog.Str("op", "notify"),
				oplog.Str("number", rn.number),
				oplog.Str("trigger", TriggerNewCase),
				oplog.Str("result", result),
			)
		}
	}
}

// sendToEndpoint は本人の登録へ送り、直近の結果を残す。
//
// **送る前に、いまの設定でもう 1 度検査する。**登録した後に許すホストが変わったら、
// 古い登録へは送らない。
func (n *Notifier) sendToEndpoint(ctx context.Context, tenant, person string, ep store.Endpoint, msg message) string {
	result := ResultNotAllowed
	if raw, err := n.cfg.Open(ep.Ciphertext, ep.KeyID, tenant, person); err == nil {
		if u, ok := n.cfg.CheckEndpoint(raw); ok {
			result = n.postForm(ctx, u, msg)
		}
	}
	recCtx, cancel := recordContext()
	defer cancel()
	if err := n.st.SetEndpointStatus(recCtx, tenant, person, result); err != nil {
		n.logger.Print(oplog.Str("op", "notify"), oplog.Str("error", "endpoint_status_unwritable"))
	}
	return result
}

// SendTest は本人の登録へ試しに 1 通送る（受け取りの設定の「試しに 1 通」）。
// 結果は直近の結果として残す。err は台帳へ届かなかったときだけ。
func (n *Notifier) SendTest(ctx context.Context, tenant, person string) (string, error) {
	if n == nil || !n.cfg.Enabled {
		return ResultNotAllowed, nil
	}
	ep, found, err := n.st.Endpoint(ctx, tenant, person)
	if err != nil {
		return "", err
	}
	if !found {
		return ResultNoEndpoint, nil
	}
	msg := message{
		Subject: "試しの 1 通",
		Body:    "受け取りの設定から、試しに送った 1 通です。これが届いていれば、知らせはここへ届きます。",
	}
	sendCtx, cancel := context.WithTimeout(ctx, n.cfg.Timeout()+5*time.Second)
	defer cancel()
	return n.sendToEndpoint(sendCtx, tenant, person, ep, msg), nil
}

// relayRequest は中継へ送る形（取り決め 3）。
type relayRequest struct {
	Env     string   `json:"env"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
	To      []string `json:"to"`
}

type relayResponse struct {
	OK      *bool `json:"ok"`
	Results []struct {
		To     string `json:"to"`
		Status string `json:"status"`
	} `json:"results"`
}

// sendRelay は中継へまとめて 1 回送り、宛先ごとの結果を返す。
//
// 中継の語は、記録の語へ寄せる。sent → ok、no_destination → no_route（本人の登録へ回す）、
// それ以外 → http_error。中継が答えなかった宛先は bad_response。
func (n *Notifier) sendRelay(ctx context.Context, relay *Relay, msg message, to []string) map[string]string {
	all := func(result string) map[string]string {
		out := make(map[string]string, len(to))
		for _, p := range to {
			out[p] = result
		}
		return out
	}

	payload, err := json.Marshal(relayRequest{Env: relay.Env, Subject: msg.Subject, Body: msg.Body, To: to})
	if err != nil {
		return all(ResultNetwork)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, relay.URL, bytes.NewReader(payload))
	if err != nil {
		return all(ResultNetwork)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+relay.Key)

	res, err := n.client.Do(req)
	if err != nil {
		return all(classify(err))
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return all(classify(err))
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return all(ResultHTTPError)
	}
	var out relayResponse
	if err := json.Unmarshal(body, &out); err != nil || out.OK == nil {
		return all(ResultBadResponse)
	}
	if !*out.OK {
		return all(ResultHTTPError)
	}

	results := make(map[string]string, len(to))
	for _, r := range out.Results {
		switch r.Status {
		case relaySent:
			results[r.To] = ResultOK
		case relayNoDestination:
			results[r.To] = ResultNoRoute
		default:
			results[r.To] = ResultHTTPError
		}
	}
	final := make(map[string]string, len(to))
	for _, p := range to {
		if r, ok := results[p]; ok {
			final[p] = r
		} else {
			final[p] = ResultBadResponse
		}
	}
	return final
}

// postForm は受け取り先（本人の登録・運営側の部屋）へ送る。
//
// 形は application/x-www-form-urlencoded で、件名と本文の 2 つの欄（欄の名前は設定）。
// 成功は 2xx で、応答が JSON で ok を持つなら、それが true のとき。
func (n *Notifier) postForm(ctx context.Context, target string, msg message) string {
	form := url.Values{}
	form.Set(n.cfg.titleField(), msg.Subject)
	form.Set(n.cfg.textField(), msg.Body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return ResultNetwork
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	res, err := n.client.Do(req)
	if err != nil {
		return classify(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return classify(err)
	}
	// 3xx もここで失敗になる。転送は追っていない。
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return ResultHTTPError
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var fields map[string]json.RawMessage
		if json.Unmarshal(trimmed, &fields) == nil {
			if raw, has := fields["ok"]; has {
				var ok bool
				if json.Unmarshal(raw, &ok) != nil || !ok {
					return ResultBadResponse
				}
			}
		}
	}
	return ResultOK
}

// classify は送れなかった理由を、時間切れとそれ以外に分ける。
func classify(err error) string {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return ResultTimeout
	}
	return ResultNetwork
}

// Recipients は知らせを送る人を決める（設計文書 §8）。
//
// 報告した人と「同じです」を押した人。**変更した本人は除く**（自分の操作を自分に知らせない）。
// 同じ人は 1 回だけ。受け取らない設定の人を除くのは、設定を引いたあと（[Notifier.deliver]）。
func Recipients(reporter string, people []string, actor string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p == "" || p == actor || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	add(reporter)
	for _, p := range people {
		add(p)
	}
	return out
}

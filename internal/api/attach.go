// 添付の口。
//
//	POST   /v1/cases/{number}/attachments        添付を足す
//	GET    /v1/cases/{number}/attachments/{id}   実体を返す（報告した本人と operate だけ）
//	DELETE /v1/cases/{number}/attachments/{id}   実体を消す。**行は残る**
//
// **添付は台帳へ送る**（設計文書 §3）。アプリが置き場へ直接置く形にしない。
// 台帳が受け取ったバイト列から sha256 を計算するので、保管したものが送られたものと
// 同じであることを台帳自身が言える。送り主が計算した値を信じる形だと、誰も検証できない。
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ishizakahiroshi/doorpost/oplog"
	"github.com/ishizakahiroshi/doorpost/respond"

	"github.com/ishizakahiroshi/issuepost/internal/blobs"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 添付の口だけのエラーの語。
const (
	// errAttachmentsOff は置き場が設定されていない。
	// **案件そのものは受け付ける**（設計文書 §6）。添付が付かないだけ。
	errAttachmentsOff respond.Code = "attachments_not_configured"

	// errStoreFull は置き場の上限に当たった。
	// **古いものから押し出さない。**押し出すと、まだ必要なものが消える（§6）。
	errStoreFull respond.Code = "attachment_store_full"

	// errFileTooLarge は 1 件が大きすぎる。切らずに拒否する（題名と同じ扱い）。
	errFileTooLarge respond.Code = "file_too_large"

	// errTooManyFiles は、ブラウザから付けられる枚数をもう使い切っている。
	errTooManyFiles respond.Code = "too_many_files"

	// errUnsupportedFile は、ブラウザから付けられる種類（png・jpeg・webp）ではない。
	errUnsupportedFile respond.Code = "unsupported_file_type"
)

// browserImageTypes はブラウザから付けられる種類。部品の窓と同じ一覧。
// **名乗った種類ではなく、中身の先頭から判じた種類で見る。**名乗りは送り手が変えられる。
var browserImageTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
}

// 添付の部の名前。multipart の中でこの名前の部だけを見る。
const filePartName = "file"

// blobNameBytes は置き場に付ける名前の長さの上限。
//
// 置き場の側にも名前の長さの制限があるので、こちらで先に収める。**文字数ではなくバイト数で見る。**
// 多くのファイルシステムの上限は 255 バイトで、日本語の名前は 1 文字が 3 バイトになる。
const blobNameBytes = 200

// Files は添付の実体の置き場。テストで差し替えられるように口だけを取る。
type Files interface {
	Put(ctx context.Context, name string, data []byte) (ref string, err error)
	Get(ctx context.Context, ref string, max int64) ([]byte, error)
	Remove(ctx context.Context, ref string) error
}

const (
	// errAttachmentGone は、添付の行はあるが実体がもう無い（消した・期限・置き場に無い）。
	errAttachmentGone respond.Code = "attachment_gone"

	// errAttachmentMismatch は、置き場から読んだものが、受け取ったときの sha256 と合わない。
	// **すり替わった中身を返さない。**
	errAttachmentMismatch respond.Code = "attachment_mismatch"

	// errAttachmentBusy は、添付を返している数が上限に当たっている。
	errAttachmentBusy respond.Code = "attachment_busy"

	// errAttachmentNotRemoved は、置き場から実体を消せなかった（届かない・断られた）。
	// **消えた扱いにはしていない**ので、あとでもう一度消せる。
	errAttachmentNotRemoved respond.Code = "attachment_not_removed"
)

// maxConcurrentAttachmentGets は、添付を同時に返す数の上限。
//
// 1 件ぶんを丸ごとメモリに置く（sha256 を確かめてから返すため）ので、
// 同時の数を絞って、置く量の上限を「1 件の上限 × この数」に収める。
const maxConcurrentAttachmentGets = 4

// defaultAttachmentGetWait は、上の数に空きができるのを待つ時間。
//
// 詳細の画面は、付いている画像（既定で 5 枚まで）の縮小表示を一度に読む。待たせずに断ると、
// ふつうに開いただけで 1 枚が割れた絵になる。
const defaultAttachmentGetWait = 5 * time.Second

// servedExt は、その場で開く種類ごとに、ファイル名に許す拡張子。先頭が付け直すときの形。
var servedExt = map[string][]string{
	"image/png":  {".png"},
	"image/jpeg": {".jpg", ".jpeg"},
	"image/webp": {".webp"},
}

// handleAttachments は /v1/cases/{number}/attachments... を振り分ける。
func (s *Server) handleAttachments(w http.ResponseWriter, r *http.Request, number, id string) {
	switch {
	case id == "" && r.Method == http.MethodPost:
		s.handleAddAttachment(w, r, number)
	case id != "" && r.Method == http.MethodGet:
		s.handleGetAttachment(w, r, number, id)
	case id != "" && r.Method == http.MethodDelete:
		s.handleRemoveAttachment(w, r, number, id)
	default:
		respond.Error(w, http.StatusMethodNotAllowed, respond.InvalidRequest)
	}
}

// attachmentResponse は足したときに返すもの。
//
// id は文字列で返す。数として返すと、桁が増えたときに読む側の言語によって
// 丸められることがある（JSON の数は倍精度で読まれる）。
type attachmentResponse struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	Mime     string `json:"mime"`
	Size     uint64 `json:"size_bytes"`
	SHA256   string `json:"sha256"`
}

// handleAddAttachment は添付を 1 件足す。
func (s *Server) handleAddAttachment(w http.ResponseWriter, r *http.Request, number string) {
	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	app := c.app
	if s.files == nil || !s.cfg.Attachments.Configured() {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errAttachmentsOff))
		respond.Error(w, http.StatusServiceUnavailable, errAttachmentsOff)
		return
	}

	// **置き場へ書く前に、範囲の中の案件かを見る。**書いてから確かめると、範囲の外の番号でも
	// 実体が一度置かれ、消しに失敗すれば孤児が残る。
	target, found, err := s.ledger.GetCase(r.Context(), c.filter(), number)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if !found {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	// ブラウザから来た添付（身元がある）は、報告した本人か operate の役割を持つ人だけ。
	// 部品の窓は、報告を送った直後に、その人が選んだ画像だけを付ける。
	// 本人でもないのに付けられると、他人の案件へ何でも足せ、置き場の上限を使い切って
	// 全員の添付を止められる。
	limited := c.id.present && !c.id.has(RoleOperate)
	if limited {
		if !c.isReporter(target) {
			s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errRoleRequired), oplog.Str("role", RoleOperate))
			respond.Error(w, http.StatusForbidden, errRoleRequired)
			return
		}
		n, err := s.ledger.LiveAttachments(r.Context(), target.ID)
		if err != nil {
			s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
			respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
			return
		}
		if n >= s.cfg.Attachments.maxFilesPerReport() {
			s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errTooManyFiles))
			respond.Error(w, http.StatusConflict, errTooManyFiles)
			return
		}
	}

	data, filename, mimeType, code := s.readFilePart(r)
	if code != "" {
		status := http.StatusBadRequest
		if code == errFileTooLarge {
			status = http.StatusRequestEntityTooLarge
		}
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", code))
		respond.Error(w, status, code)
		return
	}
	if limited {
		// 名乗った種類ではなく、中身から判じた種類で見て、その種類で残す。
		sniffed := http.DetectContentType(data)
		if !browserImageTypes[sniffed] {
			s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errUnsupportedFile))
			respond.Error(w, http.StatusUnsupportedMediaType, errUnsupportedFile)
			return
		}
		mimeType = sniffed
	}

	// 枚数と置き場の上限に当たっていないかを、置く前に見て、この 1 件ぶんの席を取る。
	seat, status, code := s.takeSeat(r.Context(), target.ID, limited, uint64(len(data)))
	if code != "" {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", code))
		respond.Error(w, status, code)
		return
	}
	defer seat.leave()

	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])

	// **置いてから行を入れる。**先に行を入れると、置くのに失敗したときに
	// 実体の無い参照が残る。逆の順なら、失敗したぶんは置き場の孤児で済み、
	// こちらから消しに行ける。
	name := blobName(number, digest, filename)
	ref, err := s.files.Put(r.Context(), name, data)
	if err != nil {
		// 置けたのに返事だけが届かなかったこともある（時間切れ・相手が切れた）ので、消しに行く。
		s.discardBlob(app.Name, name)
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errAttachmentsOff))
		respond.Error(w, http.StatusServiceUnavailable, errAttachmentsOff)
		return
	}

	// **ここからは、相手が切れても続ける。**置いた実体に行が付かないまま止まると、期限の片づけにも
	// 容量の計算にも入らない実体が残る。
	saveCtx, cancel := afterPut(r.Context())
	defer cancel()
	id, found, err := seat.add(saveCtx, c.filter(), number, store.NewAttachment{
		Ref:       ref,
		Filename:  filename,
		Mime:      mimeType,
		SizeBytes: uint64(len(data)),
		SHA256:    digest,
	})
	if err != nil || !found {
		// 行が入らなかったので、置いたものを引き取る。
		s.discardBlob(app.Name, ref)
		if err != nil {
			respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
			return
		}
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	// **ファイル名を書かない。**人が付けた名前で、運用ログに残す理由が無い。
	s.logger.Print(
		oplog.Str("app", app.Name),
		oplog.Str("op", "attach"),
		oplog.Str("number", number),
		oplog.Int("bytes", len(data)),
	)
	respond.JSON(w, http.StatusCreated, attachmentResponse{
		ID:       strconv.FormatUint(id, 10),
		Filename: filename,
		Mime:     mimeType,
		Size:     uint64(len(data)),
		SHA256:   digest,
	})
}

// attachSeats は、受け取っている途中（まだ台帳に行が無い）の添付の数と大きさ。
//
// 台帳の行だけを数えると、同時に来た要求がどれも「まだ空きがある」と読み、全部が上限を越えて通る。
// 台帳は 1 つのプロセスで動くので、途中のぶんはここで数えれば足りる。
type attachSeats struct {
	mu    sync.Mutex
	files map[uint64]int // 案件ごとの枚数
	bytes uint64
}

// attachSeat は、受け取っている途中の添付 1 件ぶん。
type attachSeat struct {
	s      *Server
	caseID uint64
	size   uint64
	left   bool
}

// takeSeat は、台帳の行と受け取っている途中のぶんを合わせて上限を見て、席を取る。
// code が空なら成功。limited は、1 件に付けられる枚数の上限が掛かる人か。
func (s *Server) takeSeat(ctx context.Context, caseID uint64, limited bool, size uint64) (*attachSeat, int, respond.Code) {
	ctx, cancel := context.WithTimeout(ctx, afterPutTimeout)
	defer cancel()
	s.seats.mu.Lock()
	defer s.seats.mu.Unlock()

	if limited {
		n, err := s.ledger.LiveAttachments(ctx, caseID)
		if err != nil {
			return nil, http.StatusServiceUnavailable, errLedgerUnavailable
		}
		if n+s.seats.files[caseID] >= s.cfg.Attachments.maxFilesPerReport() {
			return nil, http.StatusConflict, errTooManyFiles
		}
	}
	used, err := s.ledger.UsedBytes(ctx)
	if err != nil {
		return nil, http.StatusServiceUnavailable, errLedgerUnavailable
	}
	if used+s.seats.bytes+size > uint64(s.cfg.Attachments.TotalLimitBytes) {
		return nil, http.StatusInsufficientStorage, errStoreFull
	}
	s.seats.files[caseID]++
	s.seats.bytes += size
	return &attachSeat{s: s, caseID: caseID, size: size}, 0, ""
}

// add は台帳に行を足し、席を空ける。**間に数えさせない**（行と席の両方で 2 回数えると、
// 空きがあるのに断る）。
func (a *attachSeat) add(ctx context.Context, f store.Filter, number string, n store.NewAttachment) (uint64, bool, error) {
	a.s.seats.mu.Lock()
	defer a.s.seats.mu.Unlock()
	defer a.leaveLocked()
	return a.s.ledger.AddAttachment(ctx, f, number, n)
}

// leave は席を空ける。何回呼んでも 1 回ぶん。
func (a *attachSeat) leave() {
	a.s.seats.mu.Lock()
	defer a.s.seats.mu.Unlock()
	a.leaveLocked()
}

func (a *attachSeat) leaveLocked() {
	if a.left {
		return
	}
	a.left = true
	a.s.seats.bytes -= a.size
	if a.s.seats.files[a.caseID]--; a.s.seats.files[a.caseID] == 0 {
		delete(a.s.seats.files, a.caseID)
	}
}

// afterPutTimeout は、置いたあとの保存と引き取りにかける時間の上限。
const afterPutTimeout = 10 * time.Second

// afterPut は、要求の相手が切れても止まらない、時間の上限だけを持つ context を返す。
func afterPut(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), afterPutTimeout)
}

// discardBlob は、行の付かなかった実体を置き場から引き取る。
//
// 消せなくても、記録に無い実体が 1 つ残るだけで、参照は生まれない。運用ログに参照を残す。
func (s *Server) discardBlob(app, ref string) {
	ctx, cancel := afterPut(context.Background())
	defer cancel()
	if err := s.files.Remove(ctx, ref); err != nil && !errors.Is(err, blobs.ErrNotFound) {
		s.logger.Print(
			oplog.Str("app", app),
			oplog.Str("op", "attach"),
			oplog.Str("error", "orphan_blob"),
			oplog.Str("ref", ref),
		)
	}
}

// readFilePart は multipart の中から 1 つぶんのファイルを読む。
//
// **全体をメモリに置く。**sha256 を自分で計算すると決めた以上、バイト列は
// どこかで全部通る。1 件の上限は設定で決まっていて、それを超えたところで切る。
func (s *Server) readFilePart(r *http.Request) (data []byte, filename, mimeType string, code respond.Code) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, "", "", respond.InvalidRequest
	}
	max := s.cfg.Attachments.MaxFileBytes
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, "", "", respond.InvalidRequest
		}
		if err != nil {
			return nil, "", "", respond.InvalidRequest
		}
		if part.FormName() != filePartName || part.FileName() == "" {
			_ = part.Close()
			continue
		}

		// 上限より 1 バイト多く読む。ちょうど上限で切ると、超えていることと
		// ちょうどであることが区別できない。
		buf, err := io.ReadAll(io.LimitReader(part, max+1))
		_ = part.Close()
		if err != nil {
			return nil, "", "", respond.InvalidRequest
		}
		if int64(len(buf)) > max {
			return nil, "", "", errFileTooLarge
		}
		if len(buf) == 0 {
			return nil, "", "", respond.InvalidRequest
		}

		name := safeFilename(part.FileName())
		if name == "" {
			return nil, "", "", respond.InvalidRequest
		}
		return buf, name, partMime(part.Header.Get("Content-Type")), ""
	}
}

// handleGetAttachment は添付の実体を返す（GET /v1/cases/{number}/attachments/{id}）。
//
// 見てよいのは、詳細の添付の欄と同じ人（報告した本人・operate・身元の無い呼び出し）だけ。
// **見てはいけない人には「無い」と答える**（添付があることも漏らさない）。
//
// 返すものはアプリの画面と同じ起点から出るので、**画面として動かない形で返す**。
// 画像（png・jpeg・webp）だけを inline にし、それ以外は保存させる。どちらも
// nosniff と sandbox を付ける。
func (s *Server) handleGetAttachment(w http.ResponseWriter, r *http.Request, number, rawID string) {
	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	app := c.app
	if s.files == nil || !s.cfg.Attachments.Configured() {
		respond.Error(w, http.StatusServiceUnavailable, errAttachmentsOff)
		return
	}
	id, err := strconv.ParseUint(rawID, 10, 64)
	if err != nil || id == 0 {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	target, found, err := s.ledger.GetCase(r.Context(), c.readFilter(), number)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if !found || !c.canSeeAttachments(target) {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	a, found, err := s.ledger.FindAttachment(r.Context(), c.readFilter(), number, id)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if !found {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}
	if a.Deleted {
		respond.Error(w, http.StatusGone, errAttachmentGone)
		return
	}

	// 同時に返す数を絞る。空くまで少しだけ待ち、空かなければ断る（遅い読み手が塞いでいる）。
	// 待っているあいだは中身を持たないので、メモリに置く量の上限は変わらない。
	if !s.waitAttachGet(r.Context()) {
		w.Header().Set("Retry-After", "1")
		respond.Error(w, http.StatusServiceUnavailable, errAttachmentBusy)
		return
	}
	defer func() { <-s.attachGets }()

	data, err := s.files.Get(r.Context(), a.Ref, s.cfg.Attachments.MaxFileBytes)
	switch {
	case errors.Is(err, blobs.ErrNotFound):
		respond.Error(w, http.StatusGone, errAttachmentGone)
		return
	case err != nil:
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("op", "attach_get"), oplog.Str("error", "store_unreachable"))
		respond.Error(w, http.StatusServiceUnavailable, errAttachmentsOff)
		return
	}
	// 受け取ったときの sha256 と比べる。置き場の中身が替わっていたら返さない。
	if sum := sha256.Sum256(data); a.SHA256 == "" || hex.EncodeToString(sum[:]) != a.SHA256 {
		s.logger.Print(
			oplog.Str("app", app.Name),
			oplog.Str("op", "attach_get"),
			oplog.Str("number", number),
			oplog.Str("error", string(errAttachmentMismatch)),
		)
		respond.Error(w, http.StatusBadGateway, errAttachmentMismatch)
		return
	}

	contentType, disposition := "application/octet-stream", "attachment"
	if browserImageTypes[a.Mime] && http.DetectContentType(data) == a.Mime {
		contentType, disposition = a.Mime, "inline"
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	cd := mime.FormatMediaType(disposition, map[string]string{"filename": servedFilename(a.Filename, contentType)})
	if cd == "" {
		cd = disposition // 名前が使えない文字を含むときは、名前を付けない
	}
	h.Set("Content-Disposition", cd)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; frame-ancestors 'none'; sandbox")
	// よそのサイトの <img> から読ませない（見えるかどうか・大きさを探られない）。
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)

	// **ファイル名を書かない。**
	s.logger.Print(
		oplog.Str("app", app.Name),
		oplog.Str("op", "attach_get"),
		oplog.Str("number", number),
		oplog.Int("bytes", len(data)),
	)
}

// waitAttachGet は、返す数に空きができるのを attachGetWait まで待つ。空けば true（呼ぶ側が空きを戻す）。
func (s *Server) waitAttachGet(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, s.attachGetWait)
	defer cancel()
	select {
	case s.attachGets <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// answerMargin は、置き場を待ったあとに台帳へ書いて答えるまでの時間。
const answerMargin = 10 * time.Second

// handleRemoveAttachment は実体を消す。**行は残す**（設計文書 §6）。
func (s *Server) handleRemoveAttachment(w http.ResponseWriter, r *http.Request, number, rawID string) {
	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	app := c.app
	// 実体を消すのは書き換え。身元があるなら operate の役割が要る。
	if !s.require(w, c, RoleOperate) {
		return
	}
	id, err := strconv.ParseUint(rawID, 10, 64)
	if err != nil || id == 0 {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}

	a, found, err := s.ledger.FindAttachment(r.Context(), c.filter(), number, id)
	if err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}
	if !found {
		respond.Error(w, http.StatusNotFound, errNotFound)
		return
	}
	if a.Deleted {
		// 既に消えている。同じ要求を 2 回受けても同じ答えを返す。
		respond.JSON(w, http.StatusOK, map[string]any{"deleted": true, "reason": a.Reason})
		return
	}
	if s.files == nil || !s.cfg.Attachments.Configured() {
		respond.Error(w, http.StatusServiceUnavailable, errAttachmentsOff)
		return
	}

	// **消せなかったら、消したと答えない**（設計文書 §6）。印も付けないので、あとでもう一度消せる。
	// 置き場に無かったのなら、消せたのと同じに扱い、理由だけを missing_at_store に分ける。
	//
	// 応答の期限を、置き場を待つ時間より後ろへ延ばす。延ばさないと、置き場が応えないときに
	// サーバーの WriteTimeout が先に切れ、消せなかったことが相手に届かない（接続が切れるだけになる）。
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.cfg.Attachments.Timeout() + answerMargin))
	reason := store.DeletedByUser
	switch err := s.files.Remove(r.Context(), a.Ref); {
	case err == nil:
	case errors.Is(err, blobs.ErrNotFound):
		reason = store.DeletedMissing
	default:
		s.logger.Print(
			oplog.Str("app", app.Name),
			oplog.Str("op", "detach"),
			oplog.Str("error", "store_unreachable"),
			oplog.Str("ref", a.Ref),
		)
		respond.Error(w, http.StatusServiceUnavailable, errAttachmentNotRemoved)
		return
	}

	if err := s.ledger.MarkAttachmentDeleted(r.Context(), id, reason); err != nil {
		s.logger.Print(oplog.Str("app", app.Name), oplog.Str("error", errLedgerUnavailable))
		respond.Error(w, http.StatusServiceUnavailable, errLedgerUnavailable)
		return
	}

	s.logger.Print(
		oplog.Str("app", app.Name),
		oplog.Str("op", "detach"),
		oplog.Str("number", number),
		oplog.Str("reason", reason),
	)
	respond.JSON(w, http.StatusOK, map[string]any{"deleted": true, "reason": reason})
}

// partMime は部が名乗った種類を整える。名乗らないもの・読めないものは既定に倒す。
func partMime(v string) string {
	t, _, err := mime.ParseMediaType(v)
	if err != nil || t == "" {
		return "application/octet-stream"
	}
	if utf8.RuneCountInString(t) > maxMimeRunes {
		return "application/octet-stream"
	}
	return t
}

// safeFilename は置き場と台帳に置ける形へ整える。
//
// **道の区切りと制御文字・書式文字を落とす。**送られてきた名前をそのまま置き場の
// 名前にすると、`../` を含む名前で格納フォルダの外を指せる。書式文字（右から左への
// 切り替えなど）は、拡張子を偽って見せられる。
func safeFilename(v string) string {
	v = strings.ReplaceAll(v, "\\", "/")
	v = filepath.Base(v)
	if v == "." || v == "/" || v == ".." {
		return ""
	}
	v = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || unicode.Is(unicode.Cf, r) || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, v)
	v = strings.TrimSpace(v)
	if n := utf8.RuneCountInString(v); n > maxFileRunes {
		v = string([]rune(v)[:maxFileRunes])
	}
	return v
}

// servedFilename は、返すときに付けるファイル名。
//
// **拡張子を、返す種類に合わせる。**中身は画像なのに `.html` の名前で保存されると、
// 開いたときに画面として動く。画像として返すなら画像の拡張子、保存させるなら `.bin`。
// 前に受け取った名前にも効くよう、ここでも safeFilename を通す。
func servedFilename(name, contentType string) string {
	name = safeFilename(name)
	exts, ok := servedExt[contentType]
	if !ok {
		exts = []string{".bin"}
	}
	ext := strings.ToLower(filepath.Ext(name))
	for _, e := range exts {
		if ext == e {
			return name
		}
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	if stem == "" {
		stem = "attachment"
	}
	return stem + exts[0]
}

// blobName は置き場に付ける名前。
//
// 案件の番号と内容のハッシュを先頭に置く。置き場を人が見たときに、
// どの案件のものかが分かる。
//
// **続けて、添付ごとの乱数を入れる。**番号と中身と名前だけで決めると、同じファイルを
// 2 回付けたときに実体が 1 つに重なり、片方を消しただけでもう片方も開けなくなる。
func blobName(number, digest, filename string) string {
	stem := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
			return r
		case r == '.', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, filename)
	var unique [8]byte
	_, _ = rand.Read(unique[:]) // crypto/rand は失敗を返さない（読めなければ止まる）
	name := number + "-" + digest[:16] + "-" + hex.EncodeToString(unique[:]) + "-" + stem
	for len(name) > blobNameBytes {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

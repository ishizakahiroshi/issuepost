package api

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ishizakahiroshi/doorpost/oplog"

	"github.com/ishizakahiroshi/issuepost/internal/blobs"
	"github.com/ishizakahiroshi/issuepost/internal/store"
)

const attachPath = "/v1/cases/app_one-41/attachments"

// memFiles は中身を持つ置き場。同じ名前で置けば上書きになり、消せば無くなる（WebDAV と同じ）。
type memFiles struct {
	mu    sync.Mutex
	blobs map[string][]byte
	// afterPut は、置き終わったところで呼ぶ。エラーを返すと、置けたのに失敗と答えた形になる。
	afterPut func() error
}

func (m *memFiles) Put(ctx context.Context, name string, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.blobs[name] = data
	if m.afterPut != nil {
		if err := m.afterPut(); err != nil {
			return "", err
		}
	}
	return name, nil
}

func (m *memFiles) Get(_ context.Context, ref string, _ int64) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.blobs[ref]
	if !ok {
		return nil, blobs.ErrNotFound
	}
	return b, nil
}

func (m *memFiles) Remove(ctx context.Context, ref string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.blobs[ref]; !ok {
		return blobs.ErrNotFound
	}
	delete(m.blobs, ref)
	return nil
}

func (m *memFiles) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.blobs)
}

// rowLedger は、足した添付の行を覚える台帳。
type rowLedger struct {
	*fakeLedger
	rowsMu sync.Mutex
	rows   []store.NewAttachment
	fail   bool
}

func (l *rowLedger) AddAttachment(ctx context.Context, _ store.Filter, _ string, a store.NewAttachment) (uint64, bool, error) {
	l.rowsMu.Lock()
	defer l.rowsMu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if l.fail {
		return 0, true, errors.New("synthetic")
	}
	l.rows = append(l.rows, a)
	return uint64(len(l.rows)), true, nil
}

func (l *rowLedger) FindAttachment(_ context.Context, _ store.Filter, _ string, id uint64) (store.Attachment, bool, error) {
	l.rowsMu.Lock()
	defer l.rowsMu.Unlock()
	if id == 0 || id > uint64(len(l.rows)) {
		return store.Attachment{}, false, nil
	}
	a := l.rows[id-1]
	return store.Attachment{ID: id, Ref: a.Ref, Filename: a.Filename, Mime: a.Mime, SizeBytes: a.SizeBytes, SHA256: a.SHA256}, true, nil
}

func newStoreHarness(t *testing.T) (*harness, *rowLedger, *memFiles) {
	t.Helper()
	h := newAttachHarness(t)
	h.ledger.itemFound = true
	h.ledger.item = store.Case{ID: 41, Number: "app_one-41", ReporterRef: "u-1001", TenantRef: "tenant_a"}
	l := &rowLedger{fakeLedger: h.ledger}
	f := &memFiles{blobs: map[string][]byte{}}
	h.srv = New(h.cfg, l, f, oplog.New(h.logs))
	h.handler = h.srv.Handler()
	return h, l, f
}

// 同じファイルを 2 回付けても、実体は別。片方を消しても、2 回目の保存に失敗しても、残りは開ける。
func TestSameFileTwiceKeepsSeparateBlobs(t *testing.T) {
	h, l, f := newStoreHarness(t)
	for i := 0; i < 2; i++ {
		if w := h.upload(keyAppOne, attachPath, "a.bin", "", []byte("same")); w.Code != http.StatusCreated {
			t.Fatalf("付けられない: %d (%s)", w.Code, w.Body.String())
		}
	}
	if f.count() != 2 {
		t.Errorf("実体が %d つ（2 つのはず）", f.count())
	}
	if w := h.send(http.MethodDelete, attachPath+"/1", keyAppOne, ""); w.Code != http.StatusOK {
		t.Fatalf("消せない: %d (%s)", w.Code, w.Body.String())
	}
	if w := h.get(keyAppOne, attachPath+"/2"); w.Code != http.StatusOK {
		t.Errorf("片方を消したら、もう片方も開けない: %d (%s)", w.Code, w.Body.String())
	}

	l.fail = true
	if w := h.upload(keyAppOne, attachPath, "a.bin", "", []byte("same")); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("保存できないのに %d", w.Code)
	}
	if w := h.get(keyAppOne, attachPath+"/2"); w.Code != http.StatusOK {
		t.Errorf("送り直しに失敗したら、保存済みの添付が開けない: %d (%s)", w.Code, w.Body.String())
	}
}

// 置き場に付ける名前は、日本語の長い名前でも、ファイルシステムの上限（255 バイト）に収まる。
func TestBlobNameFitsFilesystem(t *testing.T) {
	name := blobName("app_one-41", strings.Repeat("a", 64), strings.Repeat("画", 100)+".png")
	if len(name) > 255 || !bytes.ContainsRune([]byte(name), '画') || strings.ContainsRune(name, '�') {
		t.Errorf("置き場の名前が使えない形: %d バイト %q", len(name), name)
	}
}

// uploadRequest は 1 件ぶんの multipart の要求。要求の context を差し替えるときに使う。
func uploadRequest(t *testing.T, ctx context.Context, data []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", "a.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, attachPath, &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+keyAppOne)
	return r
}

// 送っている途中で相手が切れても、台帳に行の無い実体を置き場に残さない。
func TestClientGoneLeavesNoOrphan(t *testing.T) {
	for _, c := range []struct {
		name      string
		rowFails  bool // 行を足せない
		putFails  bool // 置けたのに、置き場から返事が来ない
		wantBlobs int
	}{
		{"置いたあとで切れた", false, false, 1},
		{"置いたあとで切れて、行も足せない", true, false, 0},
		{"置けたかどうか分からない", false, true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, l, f := newStoreHarness(t)
			l.fail = c.rowFails
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.afterPut = func() error {
				cancel()
				if c.putFails {
					return errors.New("synthetic")
				}
				return nil
			}
			h.handler.ServeHTTP(httptest.NewRecorder(), uploadRequest(t, ctx, []byte("x")))
			if f.count() != c.wantBlobs || len(l.rows) != c.wantBlobs {
				t.Errorf("実体 %d・行 %d（どちらも %d のはず）: %s", f.count(), len(l.rows), c.wantBlobs, h.logs.String())
			}
		})
	}
}

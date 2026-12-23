// 言葉の口。
//
//	GET /v1/vocab?lang=ja   種別・状態・承認状態の識別子と、画面に出す言葉
//
// **保存するのは識別子で、画面に出す言葉はその見せ方**（設計文書 §2）。部品は
// 識別子を送り、ここで引いた言葉を出す。言葉は設定の [labels.<lang>] にあり、
// 設定に無い言語・識別子は、識別子をそのまま返す（黙って別の言語へ倒さない）。
package api

import (
	"net/http"

	"github.com/ishizakahiroshi/doorpost/respond"
)

type vocabKind struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	RequiresApproval bool   `json:"requires_approval"`
}

type vocabStatus struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Open     bool   `json:"open"`
	Terminal bool   `json:"terminal"`
	// Waiting は誰待ちか（設定の statuses.waiting）。設定に無ければ出さない。
	// 一覧の「誰待ち」の欄に使う。
	Waiting      string `json:"waiting,omitempty"`
	WaitingLabel string `json:"waiting_label,omitempty"`
}

type vocabItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// vocabAttachments は窓が画像を受け付ける数と大きさ（設定の [attachments]）。
// **置き場が設定に無い台帳では、どちらも 0**（添付を受け付けない。窓は画像の欄を出さない）。
type vocabAttachments struct {
	MaxFiles     int   `json:"max_files"`
	MaxFileBytes int64 `json:"max_file_bytes"`
}

type vocabResponse struct {
	Lang string `json:"lang"`
	// Kinds は、このアプリで選べる種別。
	Kinds []vocabKind `json:"kinds"`
	// OtherKinds は、このアプリでは選べないが台帳にある種別。設定から外す前に入った案件を、
	// 言葉で見せて承認もできるように返す。無ければ出さない。
	OtherKinds     []vocabKind      `json:"other_kinds,omitempty"`
	Statuses       []vocabStatus    `json:"statuses"`
	ApprovalStates []vocabItem      `json:"approval_states"`
	Attachments    vocabAttachments `json:"attachments"`
	// IntakeKind は、窓が種別と区分を聞かずに受けるときの種別。聞くアプリでは空。
	IntakeKind string `json:"intake_kind,omitempty"`
	// Environments は一覧で見分ける環境。設定の show_environment が無ければ空（部品は欄を出さない）。
	Environments []vocabItem `json:"environments"`
	// Categories はこのアプリの区分。設定に無ければ空（部品は欄を出さない）。
	Categories []vocabItem `json:"categories"`
}

// handleVocab は GET /v1/vocab。合言葉は要る。種別・環境・区分は、その合言葉のアプリのもの。
func (s *Server) handleVocab(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respond.Error(w, http.StatusMethodNotAllowed, respond.InvalidRequest)
		return
	}
	c := s.authorizeCaller(w, r)
	if c == nil {
		return
	}
	q := r.URL.Query()
	for key := range q {
		if key != "lang" {
			respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
			return
		}
	}
	lang := q.Get("lang")
	if lang != "" && !isLangTag(lang) {
		respond.Error(w, http.StatusBadRequest, respond.InvalidRequest)
		return
	}
	out := s.vocab(lang)
	kinds := make([]vocabKind, 0, len(out.Kinds))
	for _, k := range out.Kinds {
		if c.scope.HasKind(s.cfg.Kinds, k.ID) {
			kinds = append(kinds, k)
		} else {
			out.OtherKinds = append(out.OtherKinds, k)
		}
	}
	out.Kinds = kinds
	out.IntakeKind = c.scope.IntakeKind
	if c.scope.ShowEnvironment {
		for _, v := range c.app.Envs {
			out.Environments = append(out.Environments, vocabItem{ID: v, Label: s.cfg.Label(lang, v)})
		}
	}
	for _, v := range c.scope.Categories {
		out.Categories = append(out.Categories, vocabItem{ID: v, Label: s.cfg.Label(lang, v)})
	}
	respond.JSON(w, http.StatusOK, out)
}

func (s *Server) vocab(lang string) vocabResponse {
	cfg := s.cfg
	out := vocabResponse{
		Lang:           lang,
		Kinds:          make([]vocabKind, 0, len(cfg.Kinds.Values)),
		Statuses:       make([]vocabStatus, 0, len(cfg.Statuses.Values)),
		ApprovalStates: make([]vocabItem, 0, len(cfg.Approvals.Values)),
		Environments:   []vocabItem{},
		Categories:     []vocabItem{},
	}
	for _, k := range cfg.Kinds.Values {
		out.Kinds = append(out.Kinds, vocabKind{
			ID: k, Label: cfg.Label(lang, k), RequiresApproval: cfg.Kinds.NeedsApproval(k),
		})
	}
	for _, st := range cfg.Statuses.Values {
		v := vocabStatus{
			ID: st, Label: cfg.Label(lang, st),
			Open:     contains(cfg.Statuses.Open, st),
			Terminal: cfg.Statuses.IsTerminal(st),
		}
		if wv := cfg.Statuses.Waiting[st]; wv != "" {
			v.Waiting = wv
			v.WaitingLabel = cfg.Label(lang, wv)
		}
		out.Statuses = append(out.Statuses, v)
	}
	for _, a := range cfg.Approvals.Values {
		out.ApprovalStates = append(out.ApprovalStates, vocabItem{ID: a, Label: cfg.Label(lang, a)})
	}
	if cfg.Attachments.Configured() && s.files != nil {
		out.Attachments = vocabAttachments{
			MaxFiles:     cfg.Attachments.maxFilesPerReport(),
			MaxFileBytes: cfg.Attachments.MaxFileBytes,
		}
	}
	return out
}

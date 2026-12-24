package notify

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ishizakahiroshi/issuepost/internal/store"
)

// 中身の長さ（取り決め 3）。長いものは切って載せる。
const (
	maxTitleRunes = 60
	maxTextRunes  = 300
)

// message は送る中身。件名と本文。
type message struct {
	Subject string
	Body    string
}

// compose は知らせの中身を組み立てる。
//
// 載せるのは、番号・何が変わったか・件名・返事か理由・開く先だけ。
// 新しい案件のときは、起きた場所（環境・画面）と種別を足す。
// **本文・添付・ほかの人の識別子は載せない**（設計文書 §8「送る中身は最小限」）。
// チャットのほうが、台帳より見える人が広いことがある。担当が変わったときも、
// 誰に変わったかは書かない（担当の識別子は、受け取る人以外の人を指す）。
func compose(n store.Notice, ev Event, label func(string) string, link string) message {
	subject := "[" + n.Number + "] " + headline(n, ev)
	if ev.Resend {
		subject += "（再送）"
	}

	lines := []string{"件名: " + cut(oneLine(n.Title), maxTitleRunes)}
	// どこで起きたか（通知の形: どこの・何が起きた・何をすればいい・開く先）。
	if p := place(n, label); p != "" {
		lines = append(lines, "場所: "+p)
	}
	if (ev.Trigger == TriggerNewCase || ev.Trigger == TriggerApprovalRequest) && n.Kind != "" {
		lines = append(lines, "種別: "+label(n.Kind))
	}
	for _, c := range ev.Changes {
		switch c.What {
		case TriggerStatus:
			lines = append(lines, "変わったこと: 状態 "+label(c.From)+" → "+label(c.To))
		case TriggerApproval:
			lines = append(lines, "変わったこと: 承認 "+label(c.From)+" → "+label(c.To))
		case TriggerAssignee:
			lines = append(lines, "変わったこと: 担当が変わりました")
		}
	}
	if ev.Resend && n.Status != "" {
		lines = append(lines, "いまの状態: "+label(n.Status))
	}
	if ev.Text != "" {
		if ev.Trigger == TriggerReply {
			lines = append(lines, "返事: "+cut(ev.Text, maxTextRunes))
		} else {
			lines = append(lines, "理由: "+cut(ev.Text, maxTextRunes))
		}
	}
	if link != "" {
		lines = append(lines, "開く: "+link)
	}
	return message{Subject: subject, Body: strings.Join(lines, "\n")}
}

// forRoom は運営の部屋あての中身にする。アプリの呼び名を番号の前に置き、
// 部屋の形があれば「開く先」をそれにする。どちらも無ければ人あてと同じ。
func forRoom(n store.Notice, ev Event, label func(string) string, link string, src RoomSource) message {
	if src.OpenTemplate != "" {
		link = strings.ReplaceAll(src.OpenTemplate, numberPlaceholder, url.PathEscape(n.Number))
	}
	msg := compose(n, ev, label, link)
	if src.Name != "" {
		msg.Subject = "[" + src.Name + " " + strings.TrimPrefix(msg.Subject, "[")
	}
	return msg
}

// place は「環境 <名前>・画面 <ID>」。どちらも無ければ空。環境は設定の言葉で出す。
func place(n store.Notice, label func(string) string) string {
	var parts []string
	if n.Environment != "" {
		parts = append(parts, "環境 "+cut(label(n.Environment), maxTitleRunes))
	}
	if n.ScreenID != "" {
		parts = append(parts, "画面 "+cut(n.ScreenID, maxTitleRunes))
	}
	return strings.Join(parts, "・")
}

func headline(n store.Notice, ev Event) string {
	if ev.Trigger == TriggerNewCase && n.Origin == "detected" {
		return "異常を検知しました"
	}
	what := ev.Trigger
	// 返事と一緒に状態も変わったときは、返事のほうを見出しにする（変わったことは本文に並ぶ）。
	if len(ev.Changes) > 0 && ev.Trigger != TriggerReply {
		what = ev.Changes[0].What
	}
	switch what {
	case TriggerStatus:
		return "状態が変わりました"
	case TriggerApproval:
		return "承認が変わりました"
	case TriggerAssignee:
		return "担当が変わりました"
	case TriggerReply:
		return "返事が届きました"
	case TriggerNewCase:
		return "新しい報告が届きました"
	case TriggerApprovalRequest:
		return "承認をお願いします"
	default:
		return "案件が変わりました"
	}
}

// oneLine は、改行と目に見えない文字を空白に置き換えて 1 行にする。
//
// 題名は利用者が書いた文で、改行を含められる。そのまま載せると、本物の「開く:」の上に、
// 偽の「開く:」の行を差し込める。保存してある題名は変えない。
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		// U+200D は絵文字をつなぐ文字。行も並びも変えないので残す。
		if unicode.IsGraphic(r) || r == '\u200d' {
			return r
		}
		return ' '
	}, s)
}

// cut は n 文字を超えたぶんを切り、切ったことが分かる印を付ける。
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

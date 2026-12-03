package i18n

import (
	"fmt"
	"strings"
)

// Lang represents a supported UI language tag.
type Lang string

const (
	LangEN Lang = "en"
	LangKO Lang = "ko"
	LangJA Lang = "ja"
)

// Messages holds all localized strings for the manual duplex confirmation dialog.
type Messages struct {
	Lang              Lang
	WindowTitle       string // fmt: printer
	YesButton         string
	NoButton          string
	HeaderFrontSent   string // fmt: oddCount, printer
	LabelDocument     string
	LabelBinding      string
	BindingLongEdge   string
	BindingShortEdge  string
	AutoRotateBadge   string
	OrderReverseLabel string
	OrderNormalLabel  string
	GuideTitle        string
	Step1Reverse      string
	Step1Normal       string
	Step2Flip         string
	Step3Continue     string
	BlankPaddingNote  string
	CancelSafeNote    string
	AsciiFrontLabel   string
	AsciiFlipLabel    string
	AsciiBackLabel    string
	AsciiTrayLabel    string
	AsciiTopMarker    string
}

var catalogs = map[Lang]Messages{
	LangEN: {
		Lang:              LangEN,
		WindowTitle:       "Manual Duplex — %s",
		YesButton:         "Print Back Pages",
		NoButton:          "Cancel",
		HeaderFrontSent:   "%[2]s: %[1]d front page(s) sent",
		LabelDocument:     "Document",
		LabelBinding:      "Binding",
		BindingLongEdge:   "Long-Edge",
		BindingShortEdge:  "Short-Edge",
		AutoRotateBadge:   "180° rotated",
		OrderReverseLabel: "reverse",
		OrderNormalLabel:  "normal",
		GuideTitle:        "Reload paper",
		Step1Reverse:      "1. Wait for front pages to finish, then take the stack without shuffling (last sheet on top).",
		Step1Normal:       "1. Wait for front pages to finish, then take the stack in order (page 1 feeds first).",
		Step2Flip:         "2. Flip the stack left-to-right keeping the red top edge in the same direction, blank side ready to print.",
		Step3Continue:     "3. Insert the stack into the tray and click \"Print Back Pages\".",
		BlankPaddingNote:  "Note: Odd page count — 1 blank page added for alignment.",
		CancelSafeNote:    "Cancel stops the back pass without pausing the print queue.",
		AsciiFrontLabel:   "FRONT",
		AsciiFlipLabel:    "FLIP <->",
		AsciiBackLabel:    "BLANK",
		AsciiTrayLabel:    "TRAY",
		AsciiTopMarker:    "^ TOP",
	},
	LangKO: {
		Lang:              LangKO,
		WindowTitle:       "수동 양면 인쇄 — %s",
		YesButton:         "뒷면 인쇄",
		NoButton:          "취소",
		HeaderFrontSent:   "%[2]s: 앞면 %[1]d쪽 출력 완료",
		LabelDocument:     "문서",
		LabelBinding:      "제본",
		BindingLongEdge:   "긴 쪽 제본",
		BindingShortEdge:  "짧은 쪽 제본",
		AutoRotateBadge:   "180° 회전",
		OrderReverseLabel: "역순",
		OrderNormalLabel:  "정순",
		GuideTitle:        "용지 재급지 방법",
		Step1Reverse:      "1. 앞면 출력이 끝나면 용지 묶음을 섞지 말고 그대로 꺼냅니다. (마지막 장이 위)",
		Step1Normal:       "1. 앞면 출력이 끝나면 용지 묶음을 순서대로 꺼냅니다. (1쪽이 먼저 급지)",
		Step2Flip:         "2. 빨간 선(위쪽) 방향을 유지한 채 좌우로 뒤집어 빈 면이 인쇄되도록 급지함에 넣습니다.",
		Step3Continue:     "3. 준비되면 [뒷면 인쇄]를 누릅니다.",
		BlankPaddingNote:  "※ 홀수 페이지 문서로, 용지 정렬용 빈 페이지 1쪽이 포함됩니다.",
		CancelSafeNote:    "취소 시 뒷면 인쇄만 중단되며 대기열은 유지됩니다.",
		AsciiFrontLabel:   "앞면",
		AsciiFlipLabel:    "좌우 뒤집기",
		AsciiBackLabel:    "빈 뒷면",
		AsciiTrayLabel:    "급지함",
		AsciiTopMarker:    "↑ 위쪽",
	},
	LangJA: {
		Lang:              LangJA,
		WindowTitle:       "手動両面印刷 — %s",
		YesButton:         "裏面を印刷",
		NoButton:          "キャンセル",
		HeaderFrontSent:   "%[2]s: 表面 %[1]d ページ送信完了",
		LabelDocument:     "文書",
		LabelBinding:      "とじ方",
		BindingLongEdge:   "長辺とじ",
		BindingShortEdge:  "短辺とじ",
		AutoRotateBadge:   "180°回転",
		OrderReverseLabel: "逆順",
		OrderNormalLabel:  "正順",
		GuideTitle:        "用紙の再セット",
		Step1Reverse:      "1. 表面の印刷終了後、用紙束の順番を変えずに取り出します（最終ページが上）。",
		Step1Normal:       "1. 表面の印刷終了後、1ページ目が先に給紙される向きで取り出します。",
		Step2Flip:         "2. 赤い線（上端）の向きを保ったまま左右に裏返し、白紙側が印刷される向きでセットします。",
		Step3Continue:     "3. セット後、「裏面を印刷」をクリックします。",
		BlankPaddingNote:  "※ 奇数ページのため、調整用の白紙1ページを含みます。",
		CancelSafeNote:    "キャンセルすると裏面のみ中止し、キューは停止しません。",
		AsciiFrontLabel:   "表面",
		AsciiFlipLabel:    "左右反転",
		AsciiBackLabel:    "白紙裏面",
		AsciiTrayLabel:    "給紙トレイ",
		AsciiTopMarker:    "↑ 上",
	},
}

// DetectLang selects the best supported Lang from standard POSIX locale env values
// (checked in POSIX priority: LANGUAGE, LC_ALL, LC_MESSAGES, LANG).
func DetectLang(language, lcAll, lcMessages, lang string) Lang {
	if language != "" {
		for _, part := range strings.Split(language, ":") {
			if l, ok := parseLocaleTag(part); ok {
				return l
			}
		}
	}
	for _, raw := range []string{lcAll, lcMessages, lang} {
		if l, ok := parseLocaleTag(raw); ok {
			return l
		}
	}
	return LangEN
}

// ParseLang normalizes an explicit language flag (e.g. "ko", "ko_KR.UTF-8", "en-US").
func ParseLang(raw string) (Lang, error) {
	if l, ok := parseLocaleTag(raw); ok {
		return l, nil
	}
	return LangEN, fmt.Errorf("unsupported language %q (supported: en, ko, ja)", raw)
}

func parseLocaleTag(raw string) (Lang, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "C" || s == "POSIX" || strings.HasPrefix(s, "C.") {
		return "", false
	}
	if i := strings.IndexAny(s, ".@"); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexAny(s, "_-"); i >= 0 {
		s = s[:i]
	}
	switch strings.ToLower(s) {
	case "ko":
		return LangKO, true
	case "ja":
		return LangJA, true
	case "en":
		return LangEN, true
	default:
		return "", false
	}
}

// Lookup returns the message catalog for lang, falling back to English.
func Lookup(lang Lang) Messages {
	if m, ok := catalogs[lang]; ok {
		return m
	}
	return catalogs[LangEN]
}

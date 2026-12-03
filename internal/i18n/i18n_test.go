package i18n

import (
	"fmt"
	"strings"
	"testing"
)

func TestDetectLang(t *testing.T) {
	tests := []struct {
		name                             string
		language, lcAll, lcMessages, raw string
		want                             Lang
	}{
		{"Korean LANG", "", "", "", "ko_KR.UTF-8", LangKO},
		{"Japanese LC_MESSAGES overrides English LANG", "", "", "ja_JP.UTF-8", "en_US.UTF-8", LangJA},
		{"LC_ALL overrides LC_MESSAGES", "", "ko_KR.UTF-8", "en_US.UTF-8", "ja_JP.UTF-8", LangKO},
		{"LANGUAGE list picks first supported", "fr_FR:ko_KR:en_US", "", "", "en_US.UTF-8", LangKO},
		{"C.UTF-8 falls back to English", "", "", "", "C.UTF-8", LangEN},
		{"Empty falls back to English", "", "", "", "", LangEN},
		{"Unsupported locale falls back to English", "", "", "", "de_DE.UTF-8", LangEN},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := DetectLang(tc.language, tc.lcAll, tc.lcMessages, tc.raw)
			if got != tc.want {
				t.Errorf("DetectLang() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLookupCatalogsComplete(t *testing.T) {
	for _, lang := range []Lang{LangEN, LangKO, LangJA} {
		m := Lookup(lang)
		if m.WindowTitle == "" || m.YesButton == "" || m.NoButton == "" ||
			m.Step1Reverse == "" || m.Step1Normal == "" || m.Step2Flip == "" || m.Step3Continue == "" {
			t.Errorf("incomplete catalog for %q: %+v", lang, m)
		}
		header := fmt.Sprintf(m.HeaderFrontSent, 3, "Example_Printer")
		if strings.Contains(header, "%!") || !strings.Contains(header, "Example_Printer") || !strings.Contains(header, "3") {
			t.Errorf("broken HeaderFrontSent format for %q: %q", lang, header)
		}
		title := fmt.Sprintf(m.WindowTitle, "Example_Printer")
		if strings.Contains(title, "%!") || !strings.Contains(title, "Example_Printer") {
			t.Errorf("broken WindowTitle format for %q: %q", lang, title)
		}
	}
}

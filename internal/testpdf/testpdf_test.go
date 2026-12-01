package testpdf

import (
	"bytes"
	"strings"
	"testing"
)

func TestGenerateBlank(t *testing.T) {
	data := GenerateBlank(0, 0)
	if !bytes.HasPrefix(data, []byte("%PDF-1.4\n")) {
		t.Fatalf("missing PDF 1.4 header")
	}
	if !bytes.Contains(data, []byte("/Count 1")) {
		t.Fatalf("expected /Count 1 in blank PDF")
	}
	if !bytes.Contains(data, []byte("xref\n")) || !bytes.Contains(data, []byte("%%EOF\n")) {
		t.Fatalf("missing xref or EOF marker")
	}
}

func TestGenerateCalibration(t *testing.T) {
	for _, pages := range []int{3, 4} {
		data, err := GenerateCalibration(pages)
		if err != nil {
			t.Fatalf("GenerateCalibration(%d) failed: %v", pages, err)
		}
		s := string(data)
		if !strings.HasPrefix(s, "%PDF-1.4\n") {
			t.Errorf("missing PDF header for %d pages", pages)
		}
		if !strings.Contains(s, "TOP") || !strings.Contains(s, "LONG-EDGE BINDING") || !strings.Contains(s, "SHORT-EDGE BINDING") {
			t.Errorf("missing expected calibration annotations for %d pages", pages)
		}
		if pages == 3 && !strings.Contains(s, "Expected opposite side: BLANK") {
			t.Errorf("expected odd-page blank notice on 3-page test PDF")
		}
	}

	if _, err := GenerateCalibration(0); err == nil {
		t.Errorf("expected error for 0 pages")
	}
	if _, err := GenerateCalibration(21); err == nil {
		t.Errorf("expected error for 21 pages")
	}
}

package pdf

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/copecone/flipside/internal/config"
	"github.com/copecone/flipside/internal/testpdf"
)

func TestBuildPlan(t *testing.T) {
	tests := []struct {
		name           string
		total          int
		order          string
		rotate         int
		wantSingle     bool
		wantOdd        []int
		wantEven       []PageEntry
		wantNeedsBlank bool
	}{
		{
			name:       "1 page exception",
			total:      1,
			order:      config.EvenOrderReverse,
			rotate:     0,
			wantSingle: true,
			wantOdd:    []int{1},
		},
		{
			name:     "2 pages normal",
			total:    2,
			order:    config.EvenOrderNormal,
			rotate:   0,
			wantOdd:  []int{1},
			wantEven: []PageEntry{{Page: 2}},
		},
		{
			name:     "4 pages normal",
			total:    4,
			order:    config.EvenOrderNormal,
			rotate:   0,
			wantOdd:  []int{1, 3},
			wantEven: []PageEntry{{Page: 2}, {Page: 4}},
		},
		{
			name:     "4 pages reverse with 180 rotation",
			total:    4,
			order:    config.EvenOrderReverse,
			rotate:   180,
			wantOdd:  []int{1, 3},
			wantEven: []PageEntry{{Page: 4}, {Page: 2}},
		},
		{
			name:           "3 pages normal pads trailing blank",
			total:          3,
			order:          config.EvenOrderNormal,
			rotate:         0,
			wantOdd:        []int{1, 3},
			wantEven:       []PageEntry{{Page: 2}, {Blank: true}},
			wantNeedsBlank: true,
		},
		{
			name:           "3 pages reverse pads leading blank",
			total:          3,
			order:          config.EvenOrderReverse,
			rotate:         180,
			wantOdd:        []int{1, 3},
			wantEven:       []PageEntry{{Blank: true}, {Page: 2}},
			wantNeedsBlank: true,
		},
		{
			name:           "5 pages reverse pads leading blank then 4,2",
			total:          5,
			order:          config.EvenOrderReverse,
			rotate:         0,
			wantOdd:        []int{1, 3, 5},
			wantEven:       []PageEntry{{Blank: true}, {Page: 4}, {Page: 2}},
			wantNeedsBlank: true,
		},
		{
			name:           "5 pages normal keeps 2,4 then trailing blank",
			total:          5,
			order:          config.EvenOrderNormal,
			rotate:         180,
			wantOdd:        []int{1, 3, 5},
			wantEven:       []PageEntry{{Page: 2}, {Page: 4}, {Blank: true}},
			wantNeedsBlank: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := BuildPlan(tc.total, tc.order, tc.rotate)
			if err != nil {
				t.Fatalf("BuildPlan failed: %v", err)
			}
			if plan.SinglePage != tc.wantSingle {
				t.Errorf("SinglePage = %v, want %v", plan.SinglePage, tc.wantSingle)
			}
			if plan.NeedsBlank != tc.wantNeedsBlank {
				t.Errorf("NeedsBlank = %v, want %v", plan.NeedsBlank, tc.wantNeedsBlank)
			}
			if !reflect.DeepEqual(plan.OddPages, tc.wantOdd) {
				t.Errorf("OddPages = %v, want %v", plan.OddPages, tc.wantOdd)
			}
			if !reflect.DeepEqual(plan.EvenEntries, tc.wantEven) {
				t.Errorf("EvenEntries = %+v, want %+v", plan.EvenEntries, tc.wantEven)
			}
		})
	}
}

func TestBuildQPDFArgs(t *testing.T) {
	// 5 pages, reverse, rotate 180 -> odd: 1,3,5; even: blank 1, input 4,2 --rotate=+180
	plan, err := BuildPlan(5, config.EvenOrderReverse, 180)
	if err != nil {
		t.Fatalf("BuildPlan failed: %v", err)
	}
	gotOdd := BuildQPDFOddArgs("/tmp/in.pdf", "/tmp/odd.pdf", plan)
	wantOdd := []string{"--empty", "--pages", "/tmp/in.pdf", "1,3,5", "--", "/tmp/odd.pdf"}
	if !reflect.DeepEqual(gotOdd, wantOdd) {
		t.Fatalf("odd args = %v, want %v", gotOdd, wantOdd)
	}

	gotEven := BuildQPDFEvenArgs("/tmp/in.pdf", "/tmp/blank.pdf", "/tmp/even.pdf", plan)
	wantEven := []string{"--empty", "--pages", "/tmp/blank.pdf", "1", "/tmp/in.pdf", "4,2", "--", "--rotate=+180", "/tmp/even.pdf"}
	if !reflect.DeepEqual(gotEven, wantEven) {
		t.Fatalf("even args = %v, want %v", gotEven, wantEven)
	}

	// 3 pages, normal, rotate 0 -> even: input 2, blank 1 (no --rotate)
	planNormal, err := BuildPlan(3, config.EvenOrderNormal, 0)
	if err != nil {
		t.Fatalf("BuildPlan failed: %v", err)
	}
	gotEvenNormal := BuildQPDFEvenArgs("/tmp/in.pdf", "/tmp/blank.pdf", "/tmp/even.pdf", planNormal)
	wantEvenNormal := []string{"--empty", "--pages", "/tmp/in.pdf", "2", "/tmp/blank.pdf", "1", "--", "/tmp/even.pdf"}
	if !reflect.DeepEqual(gotEvenNormal, wantEvenNormal) {
		t.Fatalf("even normal args = %v, want %v", gotEvenNormal, wantEvenNormal)
	}
}

type fakeRunner struct {
	calls [][]string
	fn    func(name string, args ...string) (CommandResult, error)
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (CommandResult, error) {
	call := append([]string{name}, args...)
	f.calls = append(f.calls, call)
	return f.fn(name, args...)
}

func TestSplitterSinglePageSkipsSplit(t *testing.T) {
	workDir := t.TempDir()
	fr := &fakeRunner{
		fn: func(_ string, args ...string) (CommandResult, error) {
			if len(args) > 0 && args[0] == "--show-npages" {
				return CommandResult{Stdout: "1\n"}, nil
			}
			t.Fatalf("unexpected qpdf invocation for single-page document: %v", args)
			return CommandResult{}, nil
		},
	}

	s := &Splitter{QPDFBin: "qpdf", Runner: fr}
	res, err := s.Split(context.Background(), "/tmp/one.pdf", workDir, config.EvenOrderReverse, 0)
	if err != nil {
		t.Fatalf("Split failed: %v", err)
	}
	if !res.Plan.SinglePage {
		t.Fatalf("expected SinglePage=true")
	}
	if len(fr.calls) != 1 {
		t.Fatalf("expected 1 qpdf call (--show-npages), got %d", len(fr.calls))
	}
}

func TestSplitterOddPagesAndExitCode3Warning(t *testing.T) {
	workDir := t.TempDir()
	var warnings int

	fr := &fakeRunner{
		fn: func(_ string, args ...string) (CommandResult, error) {
			if len(args) > 0 && args[0] == "--show-npages" {
				return CommandResult{Stdout: "3\n"}, nil
			}
			// Write output file at last argument and simulate qpdf warning exit code 3 on even.pdf.
			outPath := args[len(args)-1]
			if err := os.WriteFile(outPath, []byte("%PDF-1.4\n%%EOF\n"), 0o600); err != nil {
				t.Fatalf("write fake output: %v", err)
			}
			if filepath.Base(outPath) == "even.pdf" {
				return CommandResult{Stderr: "WARNING: minor xref quirk", ExitCode: 3}, errors.New("exit status 3")
			}
			return CommandResult{}, nil
		},
	}

	s := &Splitter{
		QPDFBin: "qpdf",
		Runner:  fr,
		WarnLog: func(string, ...any) { warnings++ },
	}
	res, err := s.Split(context.Background(), "/tmp/three.pdf", workDir, config.EvenOrderReverse, 180)
	if err != nil {
		t.Fatalf("Split failed: %v", err)
	}
	if res.Plan.TotalPages != 3 || !res.Plan.NeedsBlank {
		t.Fatalf("unexpected plan: %+v", res.Plan)
	}
	if warnings != 1 {
		t.Fatalf("expected 1 warning logged for exit code 3, got %d", warnings)
	}
	// Verify blank.pdf was generated inside workDir.
	blankInfo, err := os.Stat(filepath.Join(workDir, "blank.pdf"))
	if err != nil || blankInfo.Size() == 0 {
		t.Fatalf("expected non-empty blank.pdf in workDir, err=%v", err)
	}
	if len(fr.calls) != 3 {
		t.Fatalf("expected 3 qpdf calls (npages, odd, even), got %d", len(fr.calls))
	}
}

func TestSplitterRealQPDFIntegration(t *testing.T) {
	if _, err := exec.LookPath("qpdf"); err != nil {
		t.Skip("qpdf not installed in PATH; skipping real qpdf integration test")
	}

	workDir := t.TempDir()
	inPath := filepath.Join(workDir, "input.pdf")
	pdfBytes, err := testpdf.GenerateCalibration(3)
	if err != nil {
		t.Fatalf("GenerateCalibration failed: %v", err)
	}
	if err := os.WriteFile(inPath, pdfBytes, 0o600); err != nil {
		t.Fatalf("write input pdf: %v", err)
	}

	s := NewSplitter()
	res, err := s.Split(context.Background(), inPath, workDir, config.EvenOrderReverse, 180)
	if err != nil {
		t.Fatalf("real qpdf Split failed: %v", err)
	}

	oddCount, err := s.PageCount(context.Background(), res.OddPath)
	if err != nil || oddCount != 2 {
		t.Fatalf("odd.pdf page count = (%d, %v), want (2, nil)", oddCount, err)
	}
	evenCount, err := s.PageCount(context.Background(), res.EvenPath)
	if err != nil || evenCount != 2 {
		t.Fatalf("even.pdf page count = (%d, %v), want (2, nil)", evenCount, err)
	}
}

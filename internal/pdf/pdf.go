package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/copecone/flipside/internal/config"
	"github.com/copecone/flipside/internal/testpdf"
)

// PageEntry represents one page in the planned even-pass sequence.
type PageEntry struct {
	Page  int
	Blank bool
}

// Plan describes the exact page ordering, blank padding, and rotation for a duplex job.
//
// Policy for odd total page counts (e.g., 3 pages: fronts = [1, 3]):
//   - Logical sheet backs paired with fronts [1, 3] are [2, BLANK].
//   - even_order=normal  -> [2, BLANK] so sheet 1 gets page 2 and sheet 2 passes through blank.
//   - even_order=reverse -> [BLANK, 2] so sheet 2 (top of face-up stack) gets BLANK first
//     and sheet 1 gets page 2 second, preventing a 1-sheet shift.
type Plan struct {
	TotalPages  int
	SinglePage  bool
	OddPages    []int
	EvenEntries []PageEntry
	EvenOrder   string
	Rotate      int
	NeedsBlank  bool
}

// SplitResult contains the generated front (odd) and back (even) PDF paths.
type SplitResult struct {
	Plan     Plan
	OddPath  string
	EvenPath string
}

// CommandResult captures stdout, stderr, and exit code from an external tool invocation.
type CommandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner abstracts external command execution for testing without requiring qpdf installed.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (CommandResult, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) (CommandResult, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return CommandResult{}, err
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				}
			}
		case <-done:
		}
	}()

	err := cmd.Wait()
	close(done)

	res := CommandResult{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		return res, err
	}
	return res, nil
}

// BuildPlan computes the exact odd/even page sequences and blank padding for a document.
func BuildPlan(totalPages int, evenOrder string, rotate int) (Plan, error) {
	if totalPages < 1 {
		return Plan{}, fmt.Errorf("invalid page count %d: must be >= 1", totalPages)
	}
	if err := config.ValidateEvenOrder(evenOrder); err != nil {
		return Plan{}, err
	}
	if err := config.ValidateRotation(rotate); err != nil {
		return Plan{}, err
	}

	if totalPages == 1 {
		return Plan{
			TotalPages: 1,
			SinglePage: true,
			OddPages:   []int{1},
			EvenOrder:  evenOrder,
			Rotate:     rotate,
		}, nil
	}

	var odd []int
	var even []PageEntry
	for p := 1; p <= totalPages; p++ {
		if p%2 == 1 {
			odd = append(odd, p)
		} else {
			even = append(even, PageEntry{Page: p})
		}
	}

	needsBlank := totalPages%2 == 1
	if needsBlank {
		even = append(even, PageEntry{Blank: true})
	}

	if evenOrder == config.EvenOrderReverse {
		for i, j := 0, len(even)-1; i < j; i, j = i+1, j-1 {
			even[i], even[j] = even[j], even[i]
		}
	}

	return Plan{
		TotalPages:  totalPages,
		SinglePage:  false,
		OddPages:    odd,
		EvenEntries: even,
		EvenOrder:   evenOrder,
		Rotate:      rotate,
		NeedsBlank:  needsBlank,
	}, nil
}

// BuildQPDFOddArgs constructs the qpdf argument slice for extracting odd pages.
func BuildQPDFOddArgs(inputPath, outputPath string, plan Plan) []string {
	pageList := formatPageList(plan.OddPages)
	return []string{"--empty", "--pages", inputPath, pageList, "--", outputPath}
}

// BuildQPDFEvenArgs constructs the qpdf argument slice for extracting even pages,
// inserting blank padding at the exact position required by even_order, and rotating if needed.
func BuildQPDFEvenArgs(inputPath, blankPath, outputPath string, plan Plan) []string {
	args := []string{"--empty", "--pages"}

	var realPages []int
	for _, entry := range plan.EvenEntries {
		if !entry.Blank {
			realPages = append(realPages, entry.Page)
		}
	}
	realList := formatPageList(realPages)

	switch {
	case plan.NeedsBlank && plan.EvenOrder == config.EvenOrderReverse:
		// Reverse + odd total pages: [BLANK, N-1, ..., 4, 2]
		args = append(args, blankPath, "1")
		if realList != "" {
			args = append(args, inputPath, realList)
		}
	case plan.NeedsBlank && plan.EvenOrder == config.EvenOrderNormal:
		// Normal + odd total pages: [2, 4, ..., N-1, BLANK]
		if realList != "" {
			args = append(args, inputPath, realList)
		}
		args = append(args, blankPath, "1")
	default:
		args = append(args, inputPath, realList)
	}

	args = append(args, "--")
	if plan.Rotate == 180 {
		args = append(args, "--rotate=+180")
	}
	args = append(args, outputPath)
	return args
}

func formatPageList(pages []int) string {
	if len(pages) == 0 {
		return ""
	}
	parts := make([]string, len(pages))
	for i, p := range pages {
		parts[i] = strconv.Itoa(p)
	}
	return strings.Join(parts, ",")
}

// Splitter splits PDFs into odd and even passes using qpdf.
type Splitter struct {
	QPDFBin string
	Runner  Runner
	WarnLog func(format string, args ...any)
}

// NewSplitter returns a Splitter backed by the system qpdf binary.
func NewSplitter() *Splitter {
	return &Splitter{
		QPDFBin: "qpdf",
		Runner:  execRunner{},
	}
}

func (s *Splitter) bin() string {
	if s.QPDFBin != "" {
		return s.QPDFBin
	}
	return "qpdf"
}

func (s *Splitter) runner() Runner {
	if s.Runner != nil {
		return s.Runner
	}
	return execRunner{}
}

// PageCount returns the number of pages in inputPath using `qpdf --show-npages`.
func (s *Splitter) PageCount(ctx context.Context, inputPath string) (int, error) {
	res, err := s.runner().Run(ctx, s.bin(), "--show-npages", inputPath)
	if err != nil {
		// qpdf exit code 3 indicates success with non-fatal warnings.
		if res.ExitCode != 3 || strings.TrimSpace(res.Stdout) == "" {
			return 0, fmt.Errorf("qpdf --show-npages failed (exit %d): %w (%s)", res.ExitCode, err, strings.TrimSpace(res.Stderr))
		}
		if s.WarnLog != nil && strings.TrimSpace(res.Stderr) != "" {
			s.WarnLog("qpdf warning: %s", strings.TrimSpace(res.Stderr))
		}
	}

	n, convErr := strconv.Atoi(strings.TrimSpace(res.Stdout))
	if convErr != nil || n < 1 {
		return 0, fmt.Errorf("unexpected qpdf --show-npages output %q", strings.TrimSpace(res.Stdout))
	}
	return n, nil
}

// Split inspects inputPath and produces odd.pdf and even.pdf inside workDir.
// If the input has only 1 page, Split returns SinglePage=true without invoking qpdf split.
func (s *Splitter) Split(ctx context.Context, inputPath, workDir, evenOrder string, rotate int) (SplitResult, error) {
	totalPages, err := s.PageCount(ctx, inputPath)
	if err != nil {
		return SplitResult{}, err
	}

	plan, err := BuildPlan(totalPages, evenOrder, rotate)
	if err != nil {
		return SplitResult{}, err
	}
	if plan.SinglePage {
		return SplitResult{Plan: plan}, nil
	}

	oddPath := filepath.Join(workDir, "odd.pdf")
	evenPath := filepath.Join(workDir, "even.pdf")

	oddArgs := BuildQPDFOddArgs(inputPath, oddPath, plan)
	if err := s.runQPDFOutput(ctx, oddPath, oddArgs); err != nil {
		return SplitResult{}, fmt.Errorf("build odd pages PDF: %w", err)
	}

	var blankPath string
	if plan.NeedsBlank {
		blankPath = filepath.Join(workDir, "blank.pdf")
		blankBytes := testpdf.GenerateBlank(0, 0)
		if err := os.WriteFile(blankPath, blankBytes, 0o600); err != nil {
			return SplitResult{}, fmt.Errorf("write blank padding PDF: %w", err)
		}
	}

	evenArgs := BuildQPDFEvenArgs(inputPath, blankPath, evenPath, plan)
	if err := s.runQPDFOutput(ctx, evenPath, evenArgs); err != nil {
		return SplitResult{}, fmt.Errorf("build even pages PDF: %w", err)
	}

	return SplitResult{
		Plan:     plan,
		OddPath:  oddPath,
		EvenPath: evenPath,
	}, nil
}

func (s *Splitter) runQPDFOutput(ctx context.Context, outPath string, args []string) error {
	res, err := s.runner().Run(ctx, s.bin(), args...)
	if err != nil {
		// qpdf exit code 3 means the operation succeeded with non-fatal PDF warnings.
		if res.ExitCode == 3 {
			if info, statErr := os.Stat(outPath); statErr == nil && info.Size() > 0 {
				if s.WarnLog != nil && strings.TrimSpace(res.Stderr) != "" {
					s.WarnLog("qpdf warning: %s", strings.TrimSpace(res.Stderr))
				}
				return nil
			}
		}
		return fmt.Errorf("qpdf failed (exit %d): %w (%s)", res.ExitCode, err, strings.TrimSpace(res.Stderr))
	}
	return nil
}

package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/copecone/flipside/internal/config"
	"github.com/copecone/flipside/internal/pdf"
	"github.com/copecone/flipside/internal/prompt"
)

const (
	ExitOK     = 0
	ExitFailed = 1

	// DiscoveryLine is emitted when CUPS runs the backend with zero arguments.
	DiscoveryLine = `direct flipside "Unknown" "Flipside Manual Duplex Wrapper"`
)

// Job holds the standard CUPS backend invocation arguments.
type Job struct {
	JobID    string
	User     string
	Title    string
	Copies   string
	Options  string
	FilePath string
}

// ConfirmPrompter abstracts interactive user confirmation for unit tests.
type ConfirmPrompter interface {
	Confirm(ctx context.Context, req prompt.DialogRequest) (bool, error)
}

// Runner implements the CUPS backend workflow.
type Runner struct {
	Store          *config.Store
	Splitter       *pdf.Splitter
	Prompter       ConfirmPrompter
	CupsFilterBin  string
	CupsBackendDir string
	Stdin          io.Reader
	Stdout         io.Writer
	Stderr         io.Writer
	EnvFunc        func(string) string
}

// NewRunner returns a Runner configured for production CUPS execution.
func NewRunner() *Runner {
	r := &Runner{
		Store:          config.NewStore(config.DefaultConfigDir),
		Splitter:       pdf.NewSplitter(),
		Prompter:       prompt.NewPrompter(),
		CupsFilterBin:  "cupsfilter",
		CupsBackendDir: config.DefaultCupsBackendDir,
		Stdin:          os.Stdin,
		Stdout:         os.Stdout,
		Stderr:         os.Stderr,
		EnvFunc:        os.Getenv,
	}
	r.Splitter.WarnLog = func(format string, args ...any) {
		r.logf("WARNING: flipside: "+format, args...)
	}
	return r
}

func (r *Runner) getenv(k string) string {
	if r.EnvFunc != nil {
		return r.EnvFunc(k)
	}
	return os.Getenv(k)
}

func (r *Runner) logf(format string, args ...any) {
	w := r.Stderr
	if w == nil {
		w = os.Stderr
	}
	msg := fmt.Sprintf(format, args...)
	if !strings.HasSuffix(msg, "\n") {
		msg += "\n"
	}
	_, _ = io.WriteString(w, msg)
}

// Run executes the CUPS backend protocol and returns a CUPS backend exit code.
func (r *Runner) Run(ctx context.Context, args []string) int {
	// 1. CUPS device discovery mode (zero arguments beyond argv[0]).
	if len(args) == 1 {
		out := r.Stdout
		if out == nil {
			out = os.Stdout
		}
		_, _ = fmt.Fprintln(out, DiscoveryLine)
		return ExitOK
	}

	// 2. Validate standard CUPS argument count: argv[0] job-id user title copies options [file].
	if len(args) != 6 && len(args) != 7 {
		r.logf("ERROR: flipside: usage: %s job-id user title copies options [file]", args[0])
		return ExitFailed
	}

	job := Job{
		JobID:   args[1],
		User:    args[2],
		Title:   args[3],
		Copies:  args[4],
		Options: args[5],
	}
	if len(args) == 7 {
		job.FilePath = args[6]
	}

	if err := config.ValidateUsername(job.User); err != nil {
		r.logf("ERROR: flipside: %v", err)
		return ExitFailed
	}

	deviceURI := r.getenv("DEVICE_URI")
	if deviceURI == "" && strings.HasPrefix(args[0], config.Scheme+"://") {
		deviceURI = args[0]
	}
	parsedURI, err := config.ParseDeviceURI(deviceURI)
	if err != nil {
		r.logf("ERROR: flipside: parse DEVICE_URI: %v", err)
		return ExitFailed
	}

	store := r.Store
	if store == nil {
		store = config.NewStore(config.DefaultConfigDir)
	}
	cfg, err := store.Load(parsedURI.Printer)
	if err != nil {
		r.logf("ERROR: flipside: load config for %q: %v", parsedURI.Printer, err)
		return ExitFailed
	}

	// Query parameters in DEVICE_URI override stored defaults when present.
	if parsedURI.HasEvenOrder {
		cfg.EvenOrder = parsedURI.EvenOrder
	}
	if parsedURI.HasLongRotate {
		cfg.LongRotate = parsedURI.LongRotate
	}
	if parsedURI.HasShortRotate {
		cfg.ShortRotate = parsedURI.ShortRotate
	}

	// Create private 0700 working directory and ensure cleanup on exit or signal.
	tmpDir, err := os.MkdirTemp("", "flipside-job-*")
	if err != nil {
		r.logf("ERROR: flipside: create temp dir: %v", err)
		return ExitFailed
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		r.logf("ERROR: flipside: chmod temp dir: %v", err)
		return ExitFailed
	}

	inputPath := job.FilePath
	if inputPath == "" {
		inputPath = filepath.Join(tmpDir, "stdin.pdf")
		if err := r.copyStdinToFile(inputPath); err != nil {
			r.logf("ERROR: flipside: read stdin: %v", err)
			return ExitFailed
		}
	}

	duplexMode, cleanedOptions := ParseAndCleanOptions(job.Options)

	// Single-sided job: forward directly without prompting.
	if duplexMode == DuplexNone {
		return r.forwardPDF(ctx, cfg, job, inputPath, cleanedOptions, tmpDir, "simplex", job.Copies)
	}

	// Manual duplex job.
	rotate := cfg.LongRotate
	if duplexMode == DuplexShortEdge {
		rotate = cfg.ShortRotate
	}

	splitter := r.Splitter
	if splitter == nil {
		splitter = pdf.NewSplitter()
	}
	splitRes, err := splitter.Split(ctx, inputPath, tmpDir, cfg.EvenOrder, rotate)
	if err != nil {
		r.logf("ERROR: flipside: split PDF: %v", err)
		return ExitFailed
	}

	// 1-page document: print directly as single-sided without popping up a dialog.
	if splitRes.Plan.SinglePage {
		r.logf("INFO: flipside: single-page document detected; printing directly")
		return r.forwardPDF(ctx, cfg, job, inputPath, cleanedOptions, tmpDir, "single", "1")
	}

	// Pass 1: send odd (front) pages and wait for completion.
	r.logf("INFO: flipside: printing front pages (%d page(s))...", len(splitRes.Plan.OddPages))
	if code := r.forwardPDF(ctx, cfg, job, splitRes.OddPath, cleanedOptions, tmpDir, "odd", "1"); code != ExitOK {
		return code
	}

	if ctx.Err() != nil {
		r.logf("INFO: flipside: job interrupted before back-side prompt")
		return ExitOK
	}

	// Prompt printing user in their active graphical session.
	prompter := r.Prompter
	if prompter == nil {
		prompter = prompt.NewPrompter()
	}
	proceed, err := prompter.Confirm(ctx, prompt.DialogRequest{
		Username:        job.User,
		Printer:         cfg.Printer,
		JobTitle:        job.Title,
		Binding:         duplexMode.String(),
		OddCount:        len(splitRes.Plan.OddPages),
		EvenCount:       len(splitRes.Plan.EvenEntries),
		HasBlankPadding: splitRes.Plan.NeedsBlank,
		EvenOrder:       cfg.EvenOrder,
		Rotate:          rotate,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			r.logf("INFO: flipside: cancelled during user prompt")
			return ExitOK
		}
		r.logf("ERROR: flipside: user confirmation dialog failed: %v", err)
		return ExitFailed
	}
	if !proceed {
		// Exit 0 so CUPS does not stop or pause the printer queue.
		r.logf("INFO: flipside: user cancelled back-side printing; exiting cleanly")
		return ExitOK
	}

	// Pass 2: send even (back) pages.
	r.logf("INFO: flipside: printing back pages (%d page(s), order=%s, rotate=%d)...",
		len(splitRes.Plan.EvenEntries), cfg.EvenOrder, rotate)
	return r.forwardPDF(ctx, cfg, job, splitRes.EvenPath, cleanedOptions, tmpDir, "even", "1")
}

func (r *Runner) copyStdinToFile(dst string) error {
	in := r.Stdin
	if in == nil {
		in = os.Stdin
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err := io.Copy(f, in); err != nil {
		return err
	}
	return f.Close()
}

func (r *Runner) forwardPDF(
	ctx context.Context,
	cfg config.PrinterConfig,
	job Job,
	pdfPath string,
	cleanedOptions string,
	tmpDir string,
	tag string,
	copies string,
) int {
	scheme, err := config.ExtractScheme(cfg.OriginalURI)
	if err != nil {
		r.logf("ERROR: flipside: invalid original_uri scheme: %v", err)
		return ExitFailed
	}

	backendDir := r.CupsBackendDir
	if backendDir == "" {
		backendDir = config.DefaultCupsBackendDir
	}
	backendPath := filepath.Join(backendDir, scheme)
	if info, err := os.Stat(backendPath); err != nil || info.IsDir() {
		r.logf("ERROR: flipside: original backend %s not found", backendPath)
		return ExitFailed
	}

	if copies == "" {
		copies = "1"
	}

	passOptions := cleanedOptions
	if cfg.UsePPDFilters {
		passOptions = WithFreshJobUUID(cleanedOptions)
	}

	payloadPath := pdfPath
	if needsCupsFilter(cfg) {
		filteredPath := filepath.Join(tmpDir, tag+".filtered")
		if err := r.runCupsFilter(ctx, cfg, passOptions, pdfPath, filteredPath); err != nil {
			r.logf("ERROR: flipside: cupsfilter (%s): %v", tag, err)
			return ExitFailed
		}
		payloadPath = filteredPath
	}

	// Execute original CUPS backend directly (no shell) using the standard
	// 6-argument CUPS filter-to-backend ABI (payload on stdin) so all backends—
	// including vendor backends like Canon's cnijbe2 that expect stdin—work reliably.
	// Stderr is passed straight through to preserve marker-levels and warnings.
	payloadFile, err := os.Open(payloadPath)
	if err != nil {
		r.logf("ERROR: flipside: open payload %s: %v", payloadPath, err)
		return ExitFailed
	}
	defer func() { _ = payloadFile.Close() }()

	cmd := exec.Command(backendPath, job.JobID, job.User, job.Title, copies, passOptions)
	// Per CUPS backend ABI, argv[0] is the Device URI.
	cmd.Args[0] = cfg.OriginalURI
	cmd.Env = buildBackendEnv(os.Environ(), cfg)
	cmd.Stdin = payloadFile
	if r.Stderr != nil {
		cmd.Stderr = r.Stderr
	} else {
		cmd.Stderr = os.Stderr
	}

	exitCode, err := runWithProcessGroup(ctx, cmd)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return ExitOK
		}
		if exitCode > 0 {
			return exitCode
		}
		r.logf("ERROR: flipside: original backend %s failed: %v", scheme, err)
		return ExitFailed
	}
	return ExitOK
}

func needsCupsFilter(cfg config.PrinterConfig) bool {
	if cfg.UsePPDFilters {
		return true
	}
	switch strings.ToLower(cfg.FinalMIME) {
	case "application/pdf", "application/vnd.cups-pdf":
		return false
	default:
		return true
	}
}

func (r *Runner) runCupsFilter(
	ctx context.Context,
	cfg config.PrinterConfig,
	cleanedOptions string,
	inputPDF string,
	outputPath string,
) error {
	filterBin := r.CupsFilterBin
	if filterBin == "" {
		filterBin = "cupsfilter"
	}

	args := BuildCupsFilterArgs(cfg, cleanedOptions, inputPDF)

	outFile, err := os.OpenFile(outputPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create filtered output file: %w", err)
	}
	defer func() { _ = outFile.Close() }()

	var stderr bytes.Buffer
	cmd := exec.Command(filterBin, args...)
	cmd.Stdout = outFile
	cmd.Stderr = &stderr

	exitCode, err := runWithProcessGroup(ctx, cmd)
	if closeErr := outFile.Close(); closeErr != nil && err == nil {
		return fmt.Errorf("close filtered output file: %w", closeErr)
	}
	if err != nil {
		return fmt.Errorf("exit %d: %w (%s)", exitCode, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// BuildCupsFilterArgs constructs the cupsfilter argument array for rendering a PDF
// into the printer's native format using the backed-up original PPD.
func BuildCupsFilterArgs(cfg config.PrinterConfig, cleanedOptions, inputPDF string) []string {
	var args []string
	if cfg.UsePPDFilters {
		args = append(args,
			"-e",
			"-p", cfg.OriginalPPD,
			"-i", "application/vnd.cups-pdf",
			"-m", "printer/"+cfg.Printer,
		)
	} else {
		args = append(args,
			"-p", cfg.OriginalPPD,
			"-i", "application/vnd.cups-pdf",
			"-m", cfg.EffectiveFilterMIME(),
		)
	}
	if strings.TrimSpace(cleanedOptions) != "" {
		args = append(args, "-o", cleanedOptions)
	} else if cfg.UsePPDFilters {
		// Ensure argv[5] is non-empty for vendor PPD filters (e.g. Canon rastertocanonij)
		// that fail when cupsParseOptions returns NULL on an empty options string.
		args = append(args, "-o", "sides=one-sided")
	}
	args = append(args, "-d", cfg.Printer, inputPDF)
	return args
}

func buildBackendEnv(baseEnv []string, cfg config.PrinterConfig) []string {
	contentType := cfg.FinalMIME
	if cfg.UsePPDFilters {
		contentType = "application/octet-stream"
	}
	overrides := map[string]string{
		"DEVICE_URI":         cfg.OriginalURI,
		"PPD":                cfg.OriginalPPD,
		"CONTENT_TYPE":       contentType,
		"FINAL_CONTENT_TYPE": contentType,
	}

	result := make([]string, 0, len(baseEnv)+len(overrides))
	seen := make(map[string]bool, len(overrides))
	for _, kv := range baseEnv {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if newVal, replaced := overrides[k]; replaced {
				if !seen[k] {
					result = append(result, k+"="+newVal)
					seen[k] = true
				}
				continue
			}
		}
		result = append(result, kv)
	}
	for k, v := range overrides {
		if !seen[k] {
			result = append(result, k+"="+v)
		}
	}
	return result
}

func runWithProcessGroup(ctx context.Context, cmd *exec.Cmd) (int, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	} else {
		cmd.SysProcAttr.Setpgid = true
	}

	if err := cmd.Start(); err != nil {
		return -1, err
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

	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), err
		}
		return -1, err
	}
	return 0, nil
}

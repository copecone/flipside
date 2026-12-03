package backend

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/copecone/flipside/internal/config"
	"github.com/copecone/flipside/internal/pdf"
	"github.com/copecone/flipside/internal/prompt"
)

func TestParseAndCleanOptions(t *testing.T) {
	tests := []struct {
		name        string
		raw         string
		wantMode    DuplexMode
		wantCleaned string
	}{
		{
			name:        "sides long edge stripped while preserving other options",
			raw:         `PageSize=A4 sides=two-sided-long-edge ColorModel=Gray MediaType=Plain`,
			wantMode:    DuplexLongEdge,
			wantCleaned: `PageSize=A4 ColorModel=Gray MediaType=Plain`,
		},
		{
			name:        "sides short edge with quoted value preserved",
			raw:         `job-name="Annual Report 2026" sides=two-sided-short-edge fit-to-page`,
			wantMode:    DuplexShortEdge,
			wantCleaned: `job-name="Annual Report 2026" fit-to-page`,
		},
		{
			name:        "PPD Duplex and vendor duplex keys all removed",
			raw:         `ColorModel=RGB Duplex=DuplexNoTumble JCLDuplex=DuplexNoTumble EFDuplex=LongEdge KD03Duplex=DuplexTumble Quality=High`,
			wantMode:    DuplexShortEdge,
			wantCleaned: `ColorModel=RGB Quality=High`,
		},
		{
			name:        "sides takes precedence over legacy Duplex",
			raw:         `Duplex=DuplexTumble sides=one-sided PageSize=Letter`,
			wantMode:    DuplexNone,
			wantCleaned: `PageSize=Letter`,
		},
		{
			name:        "no duplex options present",
			raw:         `PageSize=A4 number-up=2`,
			wantMode:    DuplexNone,
			wantCleaned: `PageSize=A4 number-up=2`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mode, cleaned := ParseAndCleanOptions(tc.raw)
			if mode != tc.wantMode {
				t.Errorf("mode = %v, want %v", mode, tc.wantMode)
			}
			if cleaned != tc.wantCleaned {
				t.Errorf("cleaned = %q, want %q", cleaned, tc.wantCleaned)
			}
		})
	}
}

type mockPrompter struct {
	proceed bool
	err     error
	called  int
	lastReq prompt.DialogRequest
}

func (m *mockPrompter) Confirm(_ context.Context, req prompt.DialogRequest) (bool, error) {
	m.called++
	m.lastReq = req
	return m.proceed, m.err
}

type mockPDFRunner struct {
	pages int
}

func (m *mockPDFRunner) Run(_ context.Context, _ string, args ...string) (pdf.CommandResult, error) {
	if len(args) > 0 && args[0] == "--show-npages" {
		return pdf.CommandResult{Stdout: fmt.Sprintf("%d\n", m.pages)}, nil
	}
	outPath := args[len(args)-1]
	// Encode the qpdf args into the output file so our fake backend can assert what was printed.
	content := "%PDF-1.4\n% " + strings.Join(args, " ") + "\n%%EOF\n"
	if err := os.WriteFile(outPath, []byte(content), 0o600); err != nil {
		return pdf.CommandResult{ExitCode: 2}, err
	}
	return pdf.CommandResult{}, nil
}

func setupTestBackendEnv(t *testing.T, mime string) (store *config.Store, backendDir, filterBin, logFile string) {
	t.Helper()
	root := t.TempDir()
	store = config.NewStore(filepath.Join(root, "etc-flipside"))
	backendDir = filepath.Join(root, "backends")
	if err := os.MkdirAll(backendDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logFile = filepath.Join(root, "backend-invocations.log")

	// Create executable fake cupsfilter script that writes predictable filtered bytes to stdout.
	filterBin = filepath.Join(root, "fake-cupsfilter")
	filterScript := "#!/bin/sh\nprintf 'FILTERED:%s\\n' \"$*\"\n"
	if err := os.WriteFile(filterBin, []byte(filterScript), 0o755); err != nil {
		t.Fatal(err)
	}

	// Create executable fake original backend script ("usb") that records env, args,
	// and stdin payload, and emits a realistic CUPS marker-levels stderr line.
	usbBackend := filepath.Join(backendDir, "usb")
	usbScript := fmt.Sprintf(`#!/bin/sh
payload=$(cat)
printf 'CALL|ARGC=%%s|URI=%%s|PPD=%%s|CT=%%s|FCT=%%s|ARGS=%%s|%%s|%%s|%%s|%%s|STDIN=%%s\n' \
  "$#" "$DEVICE_URI" "$PPD" "$CONTENT_TYPE" "$FINAL_CONTENT_TYPE" "$1" "$2" "$3" "$4" "$5" "$payload" >> %q
echo "ATTR: marker-levels=85,70,60,90" >&2
exit 0
`, logFile)
	if err := os.WriteFile(usbBackend, []byte(usbScript), 0o755); err != nil {
		t.Fatal(err)
	}

	ppdPath, err := store.SaveOriginalPPD("Test_Inkjet", []byte("*PPD-Adobe: \"4.3\"\n*NickName: \"Test\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = store.Save(config.PrinterConfig{
		Printer:     "Test_Inkjet",
		OriginalURI: "usb://Example/Inkjet?serial=ABC123",
		OriginalPPD: ppdPath,
		FinalMIME:   mime,
		EvenOrder:   config.EvenOrderReverse,
		LongRotate:  0,
		ShortRotate: 180,
	})
	if err != nil {
		t.Fatal(err)
	}
	return store, backendDir, filterBin, logFile
}

func TestBackendDiscovery(t *testing.T) {
	var stdout bytes.Buffer
	r := &Runner{Stdout: &stdout}
	code := r.Run(context.Background(), []string{"/usr/lib/cups/backend/flipside"})
	if code != ExitOK {
		t.Fatalf("expected exit 0, got %d", code)
	}
	if strings.TrimSpace(stdout.String()) != DiscoveryLine {
		t.Fatalf("stdout = %q, want %q", stdout.String(), DiscoveryLine)
	}
}

func TestBackendSimplexForwardsDirectlyAndPassesStderr(t *testing.T) {
	store, backendDir, filterBin, logFile := setupTestBackendEnv(t, "image/pwg-raster")
	var stderr bytes.Buffer
	mp := &mockPrompter{proceed: true}

	r := &Runner{
		Store:          store,
		Splitter:       &pdf.Splitter{Runner: &mockPDFRunner{pages: 4}},
		Prompter:       mp,
		CupsFilterBin:  filterBin,
		CupsBackendDir: backendDir,
		Stdin:          bytes.NewBufferString("%PDF-1.4\n%%EOF\n"),
		Stderr:         &stderr,
		EnvFunc: func(k string) string {
			if k == "DEVICE_URI" {
				return "flipside://Test_Inkjet?even_order=reverse&long_rotate=0&short_rotate=180"
			}
			return ""
		},
	}

	// 5 args (no file path -> read from Stdin).
	code := r.Run(context.Background(), []string{
		"/usr/lib/cups/backend/flipside", "42", "alice", "Report", "1", "PageSize=A4 sides=one-sided",
	})
	if code != ExitOK {
		t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr.String())
	}
	if mp.called != 0 {
		t.Fatalf("simplex job must not invoke popup, got %d calls", mp.called)
	}
	if !strings.Contains(stderr.String(), "ATTR: marker-levels=85,70,60,90") {
		t.Fatalf("expected original backend stderr marker-levels passthrough, got:\n%s", stderr.String())
	}

	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read backend log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(logBytes)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 original backend call, got %d: %v", len(lines), lines)
	}
	if !strings.Contains(lines[0], "URI=usb://Example/Inkjet?serial=ABC123") ||
		!strings.Contains(lines[0], "FINAL_CONTENT_TYPE=image/pwg-raster") && !strings.Contains(lines[0], "FCT=image/pwg-raster") ||
		strings.Contains(lines[0], "sides=") {
		t.Fatalf("unexpected backend call line: %s", lines[0])
	}
}

func TestBackendDuplexContinueAndCancel(t *testing.T) {
	for _, tc := range []struct {
		name           string
		pages          int
		proceed        bool
		wantBackendCnt int
		wantPromptCnt  int
	}{
		{"3-page duplex continue", 3, true, 2, 1},
		{"3-page duplex cancel exits 0 cleanly", 3, false, 1, 1},
		{"1-page duplex skips popup and prints once", 1, true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, backendDir, filterBin, logFile := setupTestBackendEnv(t, "image/pwg-raster")
			var stderr bytes.Buffer
			mp := &mockPrompter{proceed: tc.proceed}

			inPDF := filepath.Join(t.TempDir(), "doc.pdf")
			if err := os.WriteFile(inPDF, []byte("%PDF-1.4\n%%EOF\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			r := &Runner{
				Store:          store,
				Splitter:       &pdf.Splitter{Runner: &mockPDFRunner{pages: tc.pages}},
				Prompter:       mp,
				CupsFilterBin:  filterBin,
				CupsBackendDir: backendDir,
				Stderr:         &stderr,
				EnvFunc: func(k string) string {
					if k == "DEVICE_URI" {
						return "flipside://Test_Inkjet?even_order=reverse&long_rotate=0&short_rotate=180"
					}
					return ""
				},
			}

			code := r.Run(context.Background(), []string{
				"/usr/lib/cups/backend/flipside", "99", "alice", "Slides", "1", "sides=two-sided-short-edge PageSize=A4", inPDF,
			})
			if code != ExitOK {
				t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr.String())
			}
			if mp.called != tc.wantPromptCnt {
				t.Fatalf("prompt calls = %d, want %d", mp.called, tc.wantPromptCnt)
			}
			if tc.wantPromptCnt == 1 && !mp.lastReq.HasBlankPadding {
				t.Fatalf("expected HasBlankPadding=true for 3-page job")
			}

			logBytes, err := os.ReadFile(logFile)
			if err != nil {
				t.Fatalf("read backend log: %v", err)
			}
			lines := strings.Split(strings.TrimSpace(string(logBytes)), "\n")
			if len(lines) != tc.wantBackendCnt {
				t.Fatalf("backend calls = %d, want %d\n%s", len(lines), tc.wantBackendCnt, string(logBytes))
			}
			for _, line := range lines {
				if !strings.Contains(line, "ARGC=5|") {
					t.Fatalf("expected 6-arg CUPS backend ABI (ARGC=5 after argv[0]), got: %s", line)
				}
				if !strings.Contains(line, "STDIN=FILTERED:") {
					t.Fatalf("expected filtered payload piped to backend stdin, got: %s", line)
				}
			}
		})
	}
}

func TestUsePPDFiltersDefaultsAndOctetStreamEnv(t *testing.T) {
	cfg := config.PrinterConfig{
		Printer:       "Test_Canon",
		OriginalURI:   "cnijbe2://Canon/?port=net&serial=00-11-22-33-44-55",
		OriginalPPD:   "/etc/flipside/Test_Canon/original.ppd",
		FinalMIME:     "application/vnd.cups-raster",
		FilterMIME:    "application/vnd.cups-raster",
		UsePPDFilters: true,
	}

	// Empty cleanedOptions must fall back to -o sides=one-sided so vendor filters
	// like rastertocanonij never receive a NULL cups_option_t list.
	args := BuildCupsFilterArgs(cfg, "", "/tmp/in.pdf")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-e -p /etc/flipside/Test_Canon/original.ppd -i application/vnd.cups-pdf -m printer/Test_Canon -o sides=one-sided -d Test_Canon /tmp/in.pdf") {
		t.Fatalf("unexpected BuildCupsFilterArgs output: %q", joined)
	}

	// Non-empty cleanedOptions should be passed through without adding a duplicate -o.
	argsWithOpts := BuildCupsFilterArgs(cfg, "MediaType=highres", "/tmp/in.pdf")
	joinedWithOpts := strings.Join(argsWithOpts, " ")
	if !strings.Contains(joinedWithOpts, "-o MediaType=highres") || strings.Contains(joinedWithOpts, "sides=one-sided") {
		t.Fatalf("unexpected BuildCupsFilterArgs with options: %q", joinedWithOpts)
	}

	// Backend env must report application/octet-stream once PPD vendor filters ran.
	env := buildBackendEnv(nil, cfg)
	envMap := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	if envMap["CONTENT_TYPE"] != "application/octet-stream" || envMap["FINAL_CONTENT_TYPE"] != "application/octet-stream" {
		t.Fatalf("unexpected content types for UsePPDFilters=true: CT=%q FCT=%q", envMap["CONTENT_TYPE"], envMap["FINAL_CONTENT_TYPE"])
	}
}

func TestWithFreshJobUUIDAndPassCorrelation(t *testing.T) {
	first := WithFreshJobUUID("MediaType=highres job-uuid=urn:uuid:00000000-0000-0000-0000-000000000000")
	second := WithFreshJobUUID(first)

	if strings.Contains(first, "00000000-0000-0000-0000-000000000000") {
		t.Fatalf("expected stale job-uuid to be replaced, got %q", first)
	}
	if strings.Count(first, "job-uuid=urn:uuid:") != 1 {
		t.Fatalf("expected exactly one job-uuid token, got %q", first)
	}
	if first == second {
		t.Fatalf("expected distinct UUIDs per pass, got identical %q", first)
	}
	if !strings.Contains(first, "MediaType=highres") {
		t.Fatalf("expected other options preserved, got %q", first)
	}

	// Verify end-to-end that UsePPDFilters=true passes the exact same per-pass job-uuid
	// to both cupsfilter and the original backend, with distinct UUIDs for odd vs even pass.
	store, backendDir, filterBin, logFile := setupTestBackendEnv(t, "application/vnd.cups-raster")
	cfg, err := store.Load("Test_Inkjet")
	if err != nil {
		t.Fatal(err)
	}
	cfg.UsePPDFilters = true
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}

	inPDF := filepath.Join(t.TempDir(), "doc.pdf")
	if err := os.WriteFile(inPDF, []byte("%PDF-1.4\n%%EOF\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	r := &Runner{
		Store:          store,
		Splitter:       &pdf.Splitter{Runner: &mockPDFRunner{pages: 2}},
		Prompter:       &mockPrompter{proceed: true},
		CupsFilterBin:  filterBin,
		CupsBackendDir: backendDir,
		Stderr:         &stderr,
		EnvFunc: func(k string) string {
			if k == "DEVICE_URI" {
				return "flipside://Test_Inkjet?even_order=normal&long_rotate=180&short_rotate=0"
			}
			return ""
		},
	}

	code := r.Run(context.Background(), []string{
		"/usr/lib/cups/backend/flipside", "77", "alice", "Doc", "1", "sides=two-sided-long-edge MediaType=highres", inPDF,
	})
	if code != ExitOK {
		t.Fatalf("expected exit 0, got %d; stderr:\n%s", code, stderr.String())
	}

	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(logBytes)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 backend calls, got %d: %v", len(lines), lines)
	}

	extractUUID := func(s string) string {
		idx := strings.Index(s, "job-uuid=urn:uuid:")
		if idx < 0 {
			return ""
		}
		rest := s[idx+len("job-uuid=urn:uuid:"):]
		if len(rest) < 36 {
			return ""
		}
		return rest[:36]
	}

	var passUUIDs [2]string
	for i, line := range lines {
		if !strings.Contains(line, "FCT=application/octet-stream|") {
			t.Fatalf("pass %d: expected FINAL_CONTENT_TYPE=application/octet-stream, got: %s", i+1, line)
		}
		parts := strings.SplitN(line, "|STDIN=", 2)
		if len(parts) != 2 {
			t.Fatalf("pass %d: missing STDIN payload in log: %s", i+1, line)
		}
		backendUUID := extractUUID(parts[0])
		filterUUID := extractUUID(parts[1])
		if backendUUID == "" || backendUUID != filterUUID {
			t.Fatalf("pass %d: mismatched job-uuid between cupsfilter (%q) and backend (%q)", i+1, filterUUID, backendUUID)
		}
		passUUIDs[i] = backendUUID
	}
	if passUUIDs[0] == passUUIDs[1] {
		t.Fatalf("expected distinct job-uuid for pass 1 and pass 2, both got %q", passUUIDs[0])
	}
}

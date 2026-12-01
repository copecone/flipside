package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/copecone/flipside/internal/config"
)

func TestShouldRunAsBackend(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		exePath   string
		deviceURI string
		want      bool
	}{
		{
			name:    "backend discovery from /usr/lib/cups/backend/flipside",
			args:    []string{"/usr/lib/cups/backend/flipside"},
			exePath: "/usr/lib/cups/backend/flipside",
			want:    true,
		},
		{
			name:      "backend job with flipside:// argv0",
			args:      []string{"flipside://Canon_G3910?even_order=reverse", "12", "alice", "Doc", "1", "sides=one-sided"},
			exePath:   "/usr/lib/cups/backend/flipside",
			deviceURI: "flipside://Canon_G3910?even_order=reverse",
			want:      true,
		},
		{
			name:    "CLI with no args from /usr/local/bin/flipside",
			args:    []string{"flipside"},
			exePath: "/usr/local/bin/flipside",
			want:    false,
		},
		{
			name:    "CLI wrap command with 6 args",
			args:    []string{"flipside", "wrap", "Canon_G3910", "--even-order=reverse", "--long-rotate=0", "--force"},
			exePath: "/usr/local/bin/flipside",
			want:    false,
		},
		{
			name:      "CUPS job signature from custom path with DEVICE_URI",
			args:      []string{"./flipside", "101", "alice", "Title", "1", "PageSize=A4", "/tmp/job.pdf"},
			exePath:   "/tmp/flipside",
			deviceURI: "flipside://Canon_G3910",
			want:      true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldRunAsBackend(tc.args, tc.exePath, tc.deviceURI)
			if got != tc.want {
				t.Errorf("shouldRunAsBackend() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReorderFlagsFirst(t *testing.T) {
	valFlags := map[string]bool{"even-order": true, "long-rotate": true, "short-rotate": true, "mime": true}
	in := []string{"Canon_G3910", "--even-order=normal", "--long-rotate", "180", "--force"}
	got := reorderFlagsFirst(in, valFlags)
	want := []string{"--even-order=normal", "--long-rotate", "180", "--force", "Canon_G3910"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCLIWrapListUnwrapAndUninstallFlow(t *testing.T) {
	root := t.TempDir()
	cupsPPDDir := filepath.Join(root, "etc-cups-ppd")
	if err := os.MkdirAll(cupsPPDDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origPPDContent := `*PPD-Adobe: "4.3"
*NickName: "Sample Inkjet"
*cupsFilter2: "image/pwg-raster image/pwg-raster 0 -"
*OpenUI *PageSize/Media Size: PickOne
*DefaultPageSize: A4
*PageSize A4/A4: ""
*CloseUI: *PageSize
`
	if err := os.WriteFile(filepath.Join(cupsPPDDir, "Sample_Inkjet.ppd"), []byte(origPPDContent), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	var lpadminCalls [][]string

	binPath := filepath.Join(root, "usr-local-bin-flipside")
	backendPath := filepath.Join(root, "usr-lib-cups-backend-flipside")
	_ = os.WriteFile(binPath, []byte("bin"), 0o755)
	_ = os.WriteFile(backendPath, []byte("backend"), 0o700)

	cli := &CLI{
		Store:          config.NewStore(filepath.Join(root, "etc-flipside")),
		InstallBinPath: binPath,
		BackendPath:    backendPath,
		CupsPPDDir:     cupsPPDDir,
		CupsBackendDir: filepath.Join(root, "backends"),
		Stdout:         &stdout,
		Stderr:         &stderr,
		IsRoot:         func() bool { return true },
		RunCmd: func(_ context.Context, _ []string, name string, args ...string) (string, string, error) {
			if name == "lpstat" {
				return "device for Sample_Inkjet: ipp://printer.local:631/ipp/print\n", "", nil
			}
			if name == "lpadmin" {
				lpadminCalls = append(lpadminCalls, append([]string{name}, args...))
				return "", "", nil
			}
			return "", "", nil
		},
	}

	// 1. Wrap printer (with positional arg before flags).
	if code := cli.Run(context.Background(), []string{"wrap", "Sample_Inkjet", "--even-order=reverse", "--long-rotate=0", "--short-rotate=180"}); code != 0 {
		t.Fatalf("wrap failed (code %d): %s", code, stderr.String())
	}

	// 2. Re-wrapping without --force must fail and preserve backup.
	stderr.Reset()
	if code := cli.Run(context.Background(), []string{"wrap", "Sample_Inkjet"}); code == 0 {
		t.Fatalf("expected re-wrap without --force to fail")
	}

	// 3. Re-wrapping WITH --force must update options while preserving original URI & backup.
	stdout.Reset()
	stderr.Reset()
	if code := cli.Run(context.Background(), []string{"wrap", "Sample_Inkjet", "--even-order=normal", "--force"}); code != 0 {
		t.Fatalf("wrap --force failed (code %d): %s", code, stderr.String())
	}
	cfg, err := cli.Store.Load("Sample_Inkjet")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.OriginalURI != "ipp://printer.local:631/ipp/print" || cfg.EvenOrder != "normal" {
		t.Fatalf("unexpected updated config: %+v", cfg)
	}

	// 4. List shows wrapped printer.
	stdout.Reset()
	if code := cli.Run(context.Background(), []string{"list"}); code != 0 {
		t.Fatalf("list failed")
	}
	if !strings.Contains(stdout.String(), "Sample_Inkjet") || !strings.Contains(stdout.String(), "image/pwg-raster") {
		t.Fatalf("unexpected list output:\n%s", stdout.String())
	}

	// 5. Uninstall without --unwrap-all must refuse while wrapped printers remain.
	stderr.Reset()
	if code := cli.Run(context.Background(), []string{"uninstall"}); code == 0 {
		t.Fatalf("expected uninstall without --unwrap-all to fail")
	}

	// 6. Uninstall WITH --unwrap-all must unwrap and remove binaries.
	stdout.Reset()
	stderr.Reset()
	if code := cli.Run(context.Background(), []string{"uninstall", "--unwrap-all"}); code != 0 {
		t.Fatalf("uninstall --unwrap-all failed: %s", stderr.String())
	}
	if _, err := os.Stat(backendPath); !os.IsNotExist(err) {
		t.Fatalf("expected backend binary removed")
	}
	if _, err := os.Stat(binPath); !os.IsNotExist(err) {
		t.Fatalf("expected CLI binary removed")
	}
	if len(lpadminCalls) != 3 {
		t.Fatalf("expected 3 lpadmin calls (wrap, force-wrap, unwrap), got %d", len(lpadminCalls))
	}
}

func TestCLITestPDF(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "cal.pdf")
	var stdout, stderr bytes.Buffer
	cli := &CLI{Stdout: &stdout, Stderr: &stderr}

	if code := cli.Run(context.Background(), []string{"test-pdf", outPath, "--pages=3"}); code != 0 {
		t.Fatalf("test-pdf failed (code %d): %s", code, stderr.String())
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read generated PDF: %v", err)
	}
	if !bytes.HasPrefix(data, []byte("%PDF-1.4\n")) {
		t.Fatalf("generated file is not a valid PDF")
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/copecone/flipside/internal/config"
	"github.com/copecone/flipside/internal/i18n"
	"github.com/copecone/flipside/internal/ppd"
	"github.com/copecone/flipside/internal/prompt"
	"github.com/copecone/flipside/internal/testpdf"
)

// CLI implements all flipside administrative and diagnostic subcommands.
type CLI struct {
	Store          *config.Store
	InstallBinPath string
	BackendPath    string
	CupsPPDDir     string
	CupsBackendDir string
	Stdout         io.Writer
	Stderr         io.Writer
	IsRoot         func() bool
	ExecutablePath func() (string, error)
	LookPath       func(string) (string, error)
	RunCmd         func(ctx context.Context, env []string, name string, args ...string) (string, string, error)
}

// NewCLI creates a CLI configured with standard Linux CUPS system paths.
func NewCLI() *CLI {
	return &CLI{
		Store:          config.NewStore(config.DefaultConfigDir),
		InstallBinPath: config.DefaultInstallBinPath,
		BackendPath:    config.DefaultBackendPath,
		CupsPPDDir:     config.DefaultCupsPPDDir,
		CupsBackendDir: config.DefaultCupsBackendDir,
		Stdout:         os.Stdout,
		Stderr:         os.Stderr,
		IsRoot:         func() bool { return os.Geteuid() == 0 },
		ExecutablePath: os.Executable,
		LookPath:       exec.LookPath,
		RunCmd:         defaultRunCmd,
	}
}

func defaultRunCmd(ctx context.Context, env []string, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func (c *CLI) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		c.printUsage()
		return 0
	}

	var err error
	switch args[0] {
	case "install":
		err = c.cmdInstall(args[1:])
	case "uninstall":
		err = c.cmdUninstall(ctx, args[1:])
	case "wrap":
		err = c.cmdWrap(ctx, args[1:])
	case "unwrap":
		err = c.cmdUnwrap(ctx, args[1:])
	case "list":
		err = c.cmdList(args[1:])
	case "doctor":
		return c.cmdDoctor(args[1:])
	case "test-pdf":
		err = c.cmdTestPDF(args[1:])
	case "preview-dialog":
		err = c.cmdPreviewDialog(ctx, args[1:])
	case "version", "--version":
		_, _ = fmt.Fprintf(c.Stdout, "flipside %s\n", version)
		return 0
	case "help", "-h", "--help":
		c.printUsage()
		return 0
	default:
		_, _ = fmt.Fprintf(c.Stderr, "flipside: unknown command %q\n\n", args[0])
		c.printUsage()
		return 2
	}

	if err != nil {
		_, _ = fmt.Fprintf(c.Stderr, "flipside: %v\n", err)
		return 1
	}
	return 0
}

func (c *CLI) printUsage() {
	_, _ = fmt.Fprint(c.Stdout, `flipside - In-place manual duplex CUPS backend wrapper

Usage:
  sudo flipside install
  sudo flipside uninstall [--unwrap-all]
  sudo flipside wrap <printer> [--even-order=normal|reverse] [--long-rotate=0|180] [--short-rotate=0|180] [--mime=<override>] [--force]
  sudo flipside unwrap <printer>
  flipside list
  flipside doctor
  flipside test-pdf [--pages=3|4] [output.pdf]
  flipside preview-dialog [--even-order=reverse|normal] [--binding=long|short] [--rotate=0|180] [--odd-pages] [--lang=en|ko|ja]
  flipside version

Commands:
  install        Install flipside CLI (/usr/local/bin/flipside) and CUPS backend (/usr/lib/cups/backend/flipside)
  uninstall      Remove flipside binaries (refuses if wrapped printers remain unless --unwrap-all is passed)
  wrap           Wrap an existing CUPS printer in-place for manual duplex printing
  unwrap         Restore a wrapped printer to its original Device URI and PPD
  list           Show currently wrapped printers and their duplex settings
  doctor         Verify external dependencies, permissions, and wrapped printer health
  test-pdf       Generate a 3- or 4-page duplex calibration PDF
  preview-dialog Preview the localized visual flip-guide dialog without printing
`)
}

func (c *CLI) requireRoot(cmd string) error {
	if !c.IsRoot() {
		return fmt.Errorf("%s requires root privileges (run with sudo)", cmd)
	}
	return nil
}

func (c *CLI) cmdInstall(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("install takes no arguments")
	}
	if err := c.requireRoot("install"); err != nil {
		return err
	}

	exePath, err := c.ExecutablePath()
	if err != nil {
		return fmt.Errorf("resolve current executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}

	// Install two separate regular file copies (never a symlink for the backend),
	// because CUPS requires the backend file itself to be root:root 0700 to run as root.
	if err := installFileAtomic(exePath, c.InstallBinPath, 0o755, 0, 0); err != nil {
		return fmt.Errorf("install CLI binary to %s: %w", c.InstallBinPath, err)
	}
	if err := installFileAtomic(exePath, c.BackendPath, 0o700, 0, 0); err != nil {
		return fmt.Errorf("install CUPS backend to %s: %w", c.BackendPath, err)
	}

	_, _ = fmt.Fprintf(c.Stdout, "Installed CLI:     %s (root:root 0755)\n", c.InstallBinPath)
	_, _ = fmt.Fprintf(c.Stdout, "Installed backend: %s (root:root 0700)\n", c.BackendPath)
	return nil
}

func (c *CLI) cmdUninstall(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	unwrapAll := fs.Bool("unwrap-all", false, "automatically unwrap all wrapped printers before uninstalling")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if err := c.requireRoot("uninstall"); err != nil {
		return err
	}

	wrapped, err := c.Store.List()
	if err != nil {
		return fmt.Errorf("check wrapped printers: %w", err)
	}
	if len(wrapped) > 0 {
		if !*unwrapAll {
			names := make([]string, len(wrapped))
			for i, cfg := range wrapped {
				names[i] = cfg.Printer
			}
			return fmt.Errorf("wrapped printers still exist (%s); unwrap them first or pass --unwrap-all", strings.Join(names, ", "))
		}
		for _, cfg := range wrapped {
			_, _ = fmt.Fprintf(c.Stdout, "Unwrapping %s...\n", cfg.Printer)
			if err := c.unwrapPrinter(ctx, cfg.Printer); err != nil {
				return fmt.Errorf("unwrap %s: %w", cfg.Printer, err)
			}
		}
	}

	for _, p := range []string{c.BackendPath, c.InstallBinPath} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", p, err)
		}
		_, _ = fmt.Fprintf(c.Stdout, "Removed %s\n", p)
	}

	// Best-effort removal of empty config base directory.
	_ = os.Remove(c.Store.BaseDir)
	return nil
}

func (c *CLI) cmdWrap(ctx context.Context, args []string) error {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"even-order":   true,
		"long-rotate":  true,
		"short-rotate": true,
		"mime":         true,
	})

	fs := flag.NewFlagSet("wrap", flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	evenOrder := fs.String("even-order", config.EvenOrderReverse, "order for even/back pages: normal or reverse")
	longRotate := fs.Int("long-rotate", 0, "rotation for long-edge back pages: 0 or 180")
	shortRotate := fs.Int("short-rotate", 180, "rotation for short-edge back pages: 0 or 180")
	mimeOverride := fs.String("mime", "", "override detected final output MIME type")
	force := fs.Bool("force", false, "update options on an already-wrapped printer while preserving original backup")
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: flipside wrap <printer> [--even-order=normal|reverse] [--long-rotate=0|180] [--short-rotate=0|180] [--mime=<override>] [--force]")
	}
	if err := c.requireRoot("wrap"); err != nil {
		return err
	}

	printer := fs.Arg(0)
	if err := config.ValidatePrinterName(printer); err != nil {
		return err
	}
	if err := config.ValidateEvenOrder(*evenOrder); err != nil {
		return err
	}
	if err := config.ValidateRotation(*longRotate); err != nil {
		return err
	}
	if err := config.ValidateRotation(*shortRotate); err != nil {
		return err
	}
	if *mimeOverride != "" {
		if err := config.ValidateMIME(*mimeOverride); err != nil {
			return err
		}
	}

	exists, err := c.Store.Exists(printer)
	if err != nil {
		return err
	}

	var (
		cfg        config.PrinterConfig
		origPPD    []byte
		origPPDLoc string
		isUpdate   bool
	)

	if exists {
		if !*force {
			return fmt.Errorf("printer %q is already wrapped by flipside (use --force to update duplex options without overwriting the original backup, or unwrap first)", printer)
		}
		isUpdate = true
		cfg, err = c.Store.Load(printer)
		if err != nil {
			return fmt.Errorf("load existing backup for %q: %w", printer, err)
		}
		origPPD, err = c.Store.ReadOriginalPPD(printer)
		if err != nil {
			return fmt.Errorf("read backed-up original PPD for %q: %w", printer, err)
		}
		origPPDLoc = cfg.OriginalPPD
	} else {
		origURI, err := c.queryPrinterURI(ctx, printer)
		if err != nil {
			return err
		}
		if _, err := config.ExtractScheme(origURI); err != nil {
			return fmt.Errorf("printer %q has unsupported or already-wrapped URI %q: %w", printer, origURI, err)
		}

		cupsPPDPath := filepath.Join(c.CupsPPDDir, printer+".ppd")
		origPPD, err = os.ReadFile(cupsPPDPath)
		if err != nil {
			return fmt.Errorf("read CUPS PPD %s: %w", cupsPPDPath, err)
		}

		origPPDLoc, err = c.Store.SaveOriginalPPD(printer, origPPD)
		if err != nil {
			return fmt.Errorf("back up original PPD: %w", err)
		}
		cfg = config.PrinterConfig{
			Printer:     printer,
			OriginalURI: origURI,
			OriginalPPD: origPPDLoc,
		}
	}

	if *mimeOverride != "" {
		cfg.FinalMIME = strings.ToLower(*mimeOverride)
		cfg.FilterMIME = cfg.FinalMIME
		cfg.UsePPDFilters = false
	} else {
		det, err := ppd.DetectFinalMIME(origPPD)
		if err != nil {
			if !isUpdate {
				_ = c.Store.Delete(printer)
			}
			return fmt.Errorf("detect final MIME from original PPD (pass --mime to override): %w", err)
		}
		cfg.FinalMIME = det.FinalMIME
		cfg.FilterMIME = det.FilterMIME
		cfg.UsePPDFilters = det.UsePPDFilters
	}

	cfg.EvenOrder = *evenOrder
	cfg.LongRotate = *longRotate
	cfg.ShortRotate = *shortRotate

	patchedPPD, err := ppd.Patch(origPPD)
	if err != nil {
		if !isUpdate {
			_ = c.Store.Delete(printer)
		}
		return fmt.Errorf("patch PPD: %w", err)
	}

	newURI, err := config.FormatDeviceURI(printer, cfg.EvenOrder, cfg.LongRotate, cfg.ShortRotate)
	if err != nil {
		if !isUpdate {
			_ = c.Store.Delete(printer)
		}
		return err
	}

	if err := c.Store.Save(cfg); err != nil {
		if !isUpdate {
			_ = c.Store.Delete(printer)
		}
		return fmt.Errorf("save printer config: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "flipside-wrap-*")
	if err != nil {
		if !isUpdate {
			_ = c.Store.Delete(printer)
		}
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	_ = os.Chmod(tmpDir, 0o700)

	patchedPath := filepath.Join(tmpDir, printer+".ppd")
	if err := os.WriteFile(patchedPath, patchedPPD, 0o600); err != nil {
		if !isUpdate {
			_ = c.Store.Delete(printer)
		}
		return fmt.Errorf("write patched PPD: %w", err)
	}

	if _, stderr, err := c.RunCmd(ctx, []string{"LC_ALL=C"}, "lpadmin", "-p", printer, "-v", newURI, "-P", patchedPath); err != nil {
		if !isUpdate {
			_ = c.Store.Delete(printer)
		}
		return fmt.Errorf("lpadmin failed: %w (%s)", err, strings.TrimSpace(stderr))
	}

	action := "Wrapped"
	if isUpdate {
		action = "Updated"
	}
	_, _ = fmt.Fprintf(c.Stdout, "%s printer %s\n", action, printer)
	_, _ = fmt.Fprintf(c.Stdout, "  Device URI:   %s\n", newURI)
	_, _ = fmt.Fprintf(c.Stdout, "  Original URI: %s\n", config.SanitizeURIForDisplay(cfg.OriginalURI))
	_, _ = fmt.Fprintf(c.Stdout, "  Backup PPD:   %s\n", origPPDLoc)
	_, _ = fmt.Fprintf(c.Stdout, "  Final MIME:   %s\n", cfg.FinalMIME)
	return nil
}

func (c *CLI) cmdUnwrap(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: flipside unwrap <printer>")
	}
	if err := c.requireRoot("unwrap"); err != nil {
		return err
	}
	printer := args[0]
	if err := config.ValidatePrinterName(printer); err != nil {
		return err
	}
	if err := c.unwrapPrinter(ctx, printer); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(c.Stdout, "Unwrapped printer %s and restored original URI and PPD.\n", printer)
	return nil
}

func (c *CLI) unwrapPrinter(ctx context.Context, printer string) error {
	cfg, err := c.Store.Load(printer)
	if err != nil {
		return fmt.Errorf("printer %q is not wrapped by flipside: %w", printer, err)
	}
	if _, err := os.Stat(cfg.OriginalPPD); err != nil {
		return fmt.Errorf("backed-up PPD %s not found: %w", cfg.OriginalPPD, err)
	}

	if _, stderr, err := c.RunCmd(ctx, []string{"LC_ALL=C"}, "lpadmin", "-p", printer, "-v", cfg.OriginalURI, "-P", cfg.OriginalPPD); err != nil {
		return fmt.Errorf("lpadmin restore failed: %w (%s)", err, strings.TrimSpace(stderr))
	}
	if err := c.Store.Delete(printer); err != nil {
		return fmt.Errorf("clean up metadata for %q: %w", printer, err)
	}
	return nil
}

func (c *CLI) cmdList(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("list takes no arguments")
	}
	configs, err := c.Store.List()
	if err != nil {
		return err
	}
	if len(configs) == 0 {
		_, _ = fmt.Fprintln(c.Stdout, "No printers are currently wrapped by flipside.")
		return nil
	}

	tw := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PRINTER\tEVEN-ORDER\tLONG-ROT\tSHORT-ROT\tFINAL-MIME\tORIGINAL-URI")
	for _, cfg := range configs {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\t%s\n",
			cfg.Printer,
			cfg.EvenOrder,
			cfg.LongRotate,
			cfg.ShortRotate,
			cfg.FinalMIME,
			config.SanitizeURIForDisplay(cfg.OriginalURI),
		)
	}
	return tw.Flush()
}

func (c *CLI) cmdDoctor(args []string) int {
	if len(args) > 0 {
		_, _ = fmt.Fprintln(c.Stderr, "flipside: doctor takes no arguments")
		return 2
	}

	failed := false
	ok := func(label, detail string) {
		_, _ = fmt.Fprintf(c.Stdout, "[OK]   %-32s %s\n", label, detail)
	}
	warn := func(label, detail string) {
		_, _ = fmt.Fprintf(c.Stdout, "[WARN] %-32s %s\n", label, detail)
	}
	fail := func(label, detail string) {
		failed = true
		_, _ = fmt.Fprintf(c.Stdout, "[FAIL] %-32s %s\n", label, detail)
	}

	// Required CLI tools
	for _, bin := range []string{"qpdf", "cupsfilter", "lpadmin", "lpstat"} {
		if path, err := c.LookPath(bin); err == nil {
			ok(bin, path)
		} else {
			fail(bin, "not found in PATH")
		}
	}

	// Dialog tools (at least one of kdialog or zenity required)
	kdialogPath, kErr := c.LookPath("kdialog")
	zenityPath, zErr := c.LookPath("zenity")
	switch {
	case kErr == nil && zErr == nil:
		ok("dialog (kdialog / zenity)", fmt.Sprintf("kdialog=%s, zenity=%s", kdialogPath, zenityPath))
	case kErr == nil:
		ok("dialog (kdialog)", kdialogPath)
	case zErr == nil:
		ok("dialog (zenity)", zenityPath)
	default:
		fail("dialog (kdialog / zenity)", "neither kdialog nor zenity found in PATH")
	}

	// Check CUPS backend file: must be regular file (not symlink), root:root, 0700.
	if info, err := os.Lstat(c.BackendPath); err != nil {
		fail(c.BackendPath, "not installed (run: sudo flipside install)")
	} else {
		if info.Mode()&os.ModeSymlink != 0 {
			fail(c.BackendPath, "is a symlink; CUPS requires a regular 0700 file copy")
		} else if !info.Mode().IsRegular() {
			fail(c.BackendPath, "not a regular file")
		} else {
			perm := info.Mode().Perm()
			st, hasStat := info.Sys().(*syscall.Stat_t)
			if perm != 0o700 {
				fail(c.BackendPath, fmt.Sprintf("mode is %04o (must be 0700 for CUPS root execution)", perm))
			} else if hasStat && (st.Uid != 0 || st.Gid != 0) {
				fail(c.BackendPath, fmt.Sprintf("owner is %d:%d (must be 0:0 root:root)", st.Uid, st.Gid))
			} else {
				ok(c.BackendPath, "regular file, root:root, mode 0700")
			}
		}
	}

	// Check installed CLI binary
	if info, err := os.Stat(c.InstallBinPath); err != nil {
		warn(c.InstallBinPath, "not installed (run: sudo flipside install)")
	} else {
		ok(c.InstallBinPath, fmt.Sprintf("mode %04o", info.Mode().Perm()))
	}

	// Check wrapped printers health
	configs, err := c.Store.List()
	if err != nil {
		fail("wrapped printers", err.Error())
	} else if len(configs) == 0 {
		ok("wrapped printers", "0 wrapped printers")
	} else {
		for _, cfg := range configs {
			label := "printer:" + cfg.Printer
			if _, err := os.Stat(cfg.OriginalPPD); err != nil {
				fail(label, fmt.Sprintf("missing backup PPD %s", cfg.OriginalPPD))
				continue
			}
			scheme, err := config.ExtractScheme(cfg.OriginalURI)
			if err != nil {
				fail(label, fmt.Sprintf("invalid original URI: %v", err))
				continue
			}
			origBackend := filepath.Join(c.CupsBackendDir, scheme)
			if _, err := os.Stat(origBackend); err != nil {
				fail(label, fmt.Sprintf("missing original backend %s", origBackend))
				continue
			}
			ok(label, fmt.Sprintf("backend=%s mime=%s even=%s", scheme, cfg.FinalMIME, cfg.EvenOrder))
		}
	}

	if failed {
		return 1
	}
	return 0
}

func (c *CLI) cmdTestPDF(args []string) error {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"pages": true,
	})
	fs := flag.NewFlagSet("test-pdf", flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	pages := fs.Int("pages", 4, "number of pages to generate (3 or 4 recommended)")
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("usage: flipside test-pdf [--pages=3|4] [output.pdf]")
	}

	outPath := "flipside-test.pdf"
	if fs.NArg() == 1 {
		outPath = fs.Arg(0)
	}

	data, err := testpdf.GenerateCalibration(*pages)
	if err != nil {
		return err
	}
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}

	_, _ = fmt.Fprintf(c.Stdout, "Generated %d-page calibration PDF: %s (%d bytes)\n", *pages, outPath, len(data))
	_, _ = fmt.Fprintf(c.Stdout, "Test long-edge:  lp -d <printer> -o sides=two-sided-long-edge %s\n", outPath)
	_, _ = fmt.Fprintf(c.Stdout, "Test short-edge: lp -d <printer> -o sides=two-sided-short-edge %s\n", outPath)
	return nil
}

func (c *CLI) cmdPreviewDialog(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("preview-dialog", flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	evenOrder := fs.String("even-order", config.EvenOrderReverse, "even page order: reverse or normal")
	bindingFlag := fs.String("binding", "long", "binding mode: long or short")
	rotate := fs.Int("rotate", 0, "back-side rotation: 0 or 180")
	oddPages := fs.Bool("odd-pages", false, "preview odd-page blank padding notice")
	langFlag := fs.String("lang", "", "override dialog language (en, ko, ja); defaults to session locale")
	printer := fs.String("printer", "Preview_Printer", "printer name shown in dialog")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := config.ValidateEvenOrder(*evenOrder); err != nil {
		return err
	}
	if err := config.ValidateRotation(*rotate); err != nil {
		return err
	}
	binding := "Long-Edge"
	switch strings.ToLower(*bindingFlag) {
	case "long", "long-edge":
		binding = "Long-Edge"
	case "short", "short-edge":
		binding = "Short-Edge"
	default:
		return fmt.Errorf("invalid --binding %q: must be long or short", *bindingFlag)
	}

	var langOverride i18n.Lang
	if *langFlag != "" {
		parsed, err := i18n.ParseLang(*langFlag)
		if err != nil {
			return err
		}
		langOverride = parsed
	}

	cur, err := user.Current()
	if err != nil {
		return fmt.Errorf("resolve current user: %w", err)
	}

	prompter := prompt.NewPrompter()
	proceed, err := prompter.Confirm(ctx, prompt.DialogRequest{
		Username:        cur.Username,
		Printer:         *printer,
		JobTitle:        "flipside-test.pdf",
		Binding:         binding,
		OddCount:        2,
		EvenCount:       2,
		HasBlankPadding: *oddPages,
		EvenOrder:       *evenOrder,
		Rotate:          *rotate,
		LangOverride:    langOverride,
	})
	if err != nil {
		return err
	}
	if proceed {
		_, _ = fmt.Fprintln(c.Stdout, "Dialog result: continue (print even pages)")
	} else {
		_, _ = fmt.Fprintln(c.Stdout, "Dialog result: cancel")
	}
	return nil
}

func (c *CLI) queryPrinterURI(ctx context.Context, printer string) (string, error) {
	stdout, stderr, err := c.RunCmd(ctx, []string{"LC_ALL=C"}, "lpstat", "-v", printer)
	if err != nil {
		return "", fmt.Errorf("lpstat -v %s failed: %w (%s)", printer, err, strings.TrimSpace(stderr))
	}
	return parseLpstatURI(stdout, printer)
}

func parseLpstatURI(output, printer string) (string, error) {
	prefix := fmt.Sprintf("device for %s:", printer)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			uri := strings.TrimSpace(strings.TrimPrefix(line, prefix))
			if uri != "" {
				return uri, nil
			}
		}
	}
	return "", fmt.Errorf("could not parse device URI for printer %q from lpstat output: %q", printer, strings.TrimSpace(output))
}

// installFileAtomic copies src to dst atomically via a temp file in dst's directory,
// setting permissions and ownership before rename.
func installFileAtomic(src, dst string, mode os.FileMode, uid, gid int) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = srcFile.Close() }()

	dstDir := filepath.Dir(dst)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dstDir, ".flipside-install-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, srcFile); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chown(uid, gid); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// reorderFlagsFirst moves flag arguments ahead of positional arguments so Go's
// stdlib flag.FlagSet accepts both `flipside wrap Printer --force` and `flipside wrap --force Printer`.
func reorderFlagsFirst(args []string, valueFlags map[string]bool) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flags = append(flags, arg)
			if !strings.Contains(arg, "=") {
				name := strings.TrimLeft(arg, "-")
				if valueFlags[name] && i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
			}
		} else {
			positional = append(positional, arg)
		}
	}
	return append(flags, positional...)
}

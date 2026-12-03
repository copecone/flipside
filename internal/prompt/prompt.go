package prompt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/copecone/flipside/internal/config"
	"github.com/copecone/flipside/internal/i18n"
)

// SessionEnv captures graphical desktop session environment variables for a user.
type SessionEnv struct {
	XDGRuntimeDir         string
	WaylandDisplay        string
	Display               string
	XAuthority            string
	DBusSessionBusAddress string
	XDGCurrentDesktop     string
	XDGSessionType        string
	Lang                  string
	LCAll                 string
	LCMessages            string
	Language              string
}

// HasDisplay reports whether either a Wayland or X11 display was detected.
func (s SessionEnv) HasDisplay() bool {
	return s.WaylandDisplay != "" || s.Display != ""
}

// Detector locates a Linux user's active Wayland/X11 session from /run/user and /proc.
type Detector struct {
	ProcDir        string
	RunUserDir     string
	X11SocketDir   string
	CheckOwnership bool
}

// NewDetector returns a Detector configured for standard Linux system paths.
func NewDetector() *Detector {
	return &Detector{
		ProcDir:        "/proc",
		RunUserDir:     "/run/user",
		X11SocketDir:   "/tmp/.X11-unix",
		CheckOwnership: true,
	}
}

// Detect discovers the active graphical session environment for uid.
func (d *Detector) Detect(uid uint32, homeDir string) SessionEnv {
	var env SessionEnv

	// 1. Inspect /run/user/<uid> for XDG_RUNTIME_DIR, Wayland sockets, and D-Bus bus.
	runtimeDir := filepath.Join(d.RunUserDir, strconv.FormatUint(uint64(uid), 10))
	if info, err := os.Stat(runtimeDir); err == nil && info.IsDir() {
		if !d.CheckOwnership || ownedByUID(info, uid) {
			env.XDGRuntimeDir = runtimeDir
			busPath := filepath.Join(runtimeDir, "bus")
			if _, err := os.Stat(busPath); err == nil {
				env.DBusSessionBusAddress = "unix:path=" + busPath
			}
			if wl := findWaylandSocket(runtimeDir); wl != "" {
				env.WaylandDisplay = wl
			}
		}
	}

	// 2. Scan /proc/<pid>/environ for processes owned by uid to extract graphical & locale env vars.
	if procEnv := d.scanProcEnv(uid); procEnv.HasDisplay() || procEnv.DBusSessionBusAddress != "" {
		if env.XDGRuntimeDir == "" && procEnv.XDGRuntimeDir != "" {
			env.XDGRuntimeDir = procEnv.XDGRuntimeDir
		}
		if procEnv.WaylandDisplay != "" {
			env.WaylandDisplay = procEnv.WaylandDisplay
		}
		if procEnv.Display != "" {
			env.Display = procEnv.Display
		}
		if procEnv.XAuthority != "" {
			env.XAuthority = procEnv.XAuthority
		}
		if procEnv.DBusSessionBusAddress != "" {
			env.DBusSessionBusAddress = procEnv.DBusSessionBusAddress
		}
		if procEnv.XDGCurrentDesktop != "" {
			env.XDGCurrentDesktop = procEnv.XDGCurrentDesktop
		}
		if procEnv.XDGSessionType != "" {
			env.XDGSessionType = procEnv.XDGSessionType
		}
		if procEnv.Lang != "" {
			env.Lang = procEnv.Lang
		}
		if procEnv.LCAll != "" {
			env.LCAll = procEnv.LCAll
		}
		if procEnv.LCMessages != "" {
			env.LCMessages = procEnv.LCMessages
		}
		if procEnv.Language != "" {
			env.Language = procEnv.Language
		}
	}

	// 3. Fallback for X11 if no display was detected yet.
	if !env.HasDisplay() {
		if disp := d.findX11Display(uid); disp != "" {
			env.Display = disp
		}
	}
	if env.Display != "" && env.XAuthority == "" && homeDir != "" {
		xauth := filepath.Join(homeDir, ".Xauthority")
		if _, err := os.Stat(xauth); err == nil {
			env.XAuthority = xauth
		}
	}

	return env
}

func (d *Detector) scanProcEnv(uid uint32) SessionEnv {
	entries, err := os.ReadDir(d.ProcDir)
	if err != nil {
		return SessionEnv{}
	}

	var best SessionEnv
	bestScore := -1

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		pidDir := filepath.Join(d.ProcDir, e.Name())
		if d.CheckOwnership {
			info, err := os.Stat(pidDir)
			if err != nil || !ownedByUID(info, uid) {
				continue
			}
		}

		data, err := os.ReadFile(filepath.Join(pidDir, "environ"))
		if err != nil || len(data) == 0 {
			continue
		}

		cand := parseProcEnviron(data)
		score := scoreSessionEnv(cand)
		if score > bestScore {
			bestScore = score
			best = cand
		}
	}

	if bestScore <= 0 {
		return SessionEnv{}
	}
	return best
}

func parseProcEnviron(data []byte) SessionEnv {
	var env SessionEnv
	for _, entry := range bytes.Split(data, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		k, v, ok := strings.Cut(string(entry), "=")
		if !ok || v == "" {
			continue
		}
		switch k {
		case "XDG_RUNTIME_DIR":
			env.XDGRuntimeDir = v
		case "WAYLAND_DISPLAY":
			env.WaylandDisplay = v
		case "DISPLAY":
			env.Display = v
		case "XAUTHORITY":
			env.XAuthority = v
		case "DBUS_SESSION_BUS_ADDRESS":
			env.DBusSessionBusAddress = v
		case "XDG_CURRENT_DESKTOP":
			env.XDGCurrentDesktop = v
		case "XDG_SESSION_TYPE":
			env.XDGSessionType = v
		case "LANG":
			env.Lang = v
		case "LC_ALL":
			env.LCAll = v
		case "LC_MESSAGES":
			env.LCMessages = v
		case "LANGUAGE":
			env.Language = v
		}
	}
	return env
}

func scoreSessionEnv(env SessionEnv) int {
	score := 0
	if env.WaylandDisplay != "" {
		score += 40
	}
	if env.Display != "" {
		score += 30
	}
	if score == 0 {
		if env.DBusSessionBusAddress != "" && env.XDGRuntimeDir != "" {
			return 1
		}
		return 0
	}
	if env.DBusSessionBusAddress != "" {
		score += 15
	}
	if env.XDGCurrentDesktop != "" {
		score += 10
	}
	if env.XAuthority != "" {
		score += 5
	}
	if env.XDGRuntimeDir != "" {
		score += 5
	}
	if env.Lang != "" || env.LCAll != "" || env.LCMessages != "" || env.Language != "" {
		score += 3
	}
	return score
}

func findWaylandSocket(runtimeDir string) string {
	entries, err := os.ReadDir(runtimeDir)
	if err != nil {
		return ""
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "wayland-") || strings.HasSuffix(name, ".lock") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

func (d *Detector) findX11Display(uid uint32) string {
	entries, err := os.ReadDir(d.X11SocketDir)
	if err != nil {
		return ""
	}
	var displays []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "X") || len(name) < 2 {
			continue
		}
		numStr := name[1:]
		if _, err := strconv.Atoi(numStr); err != nil {
			continue
		}
		if d.CheckOwnership {
			info, err := e.Info()
			if err != nil || !ownedByUID(info, uid) {
				continue
			}
		}
		displays = append(displays, ":"+numStr)
	}
	sort.Strings(displays)
	if len(displays) == 0 {
		return ""
	}
	return displays[0]
}

func ownedByUID(info os.FileInfo, uid uint32) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return st.Uid == uid
}

// DialogRequest describes the prompt shown between the front and back passes.
type DialogRequest struct {
	Username        string
	Printer         string
	JobTitle        string
	Binding         string // "Long-Edge" or "Short-Edge"
	OddCount        int
	EvenCount       int
	HasBlankPadding bool
	EvenOrder       string // "reverse" or "normal"
	Rotate          int    // 0 or 180
	LangOverride    i18n.Lang
}

// Prompter displays the inter-pass confirmation dialog inside the printing user's session.
type Prompter struct {
	Detector   *Detector
	LookPath   func(file string) (string, error)
	LookupUser func(username string) (*user.User, error)
}

// NewPrompter creates a Prompter using standard OS lookup functions.
func NewPrompter() *Prompter {
	return &Prompter{
		Detector:   NewDetector(),
		LookPath:   exec.LookPath,
		LookupUser: user.Lookup,
	}
}

// Confirm drops privileges to req.Username, attaches to their active Wayland/X11 session,
// and shows a localized kdialog (with visual PNG flip guide) or zenity (Pango markup guide).
// Returns (true, nil) if the user confirms printing even pages, or (false, nil) if cancelled.
func (p *Prompter) Confirm(ctx context.Context, req DialogRequest) (bool, error) {
	if err := config.ValidateUsername(req.Username); err != nil {
		return false, err
	}

	lookupUser := p.LookupUser
	if lookupUser == nil {
		lookupUser = user.Lookup
	}
	u, err := lookupUser(req.Username)
	if err != nil {
		return false, fmt.Errorf("lookup user %q: %w", req.Username, err)
	}

	uid64, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return false, fmt.Errorf("parse uid %q: %w", u.Uid, err)
	}
	gid64, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return false, fmt.Errorf("parse gid %q: %w", u.Gid, err)
	}
	uid := uint32(uid64)
	gid := uint32(gid64)

	var suppGroups []uint32
	if rawGroups, gErr := u.GroupIds(); gErr == nil {
		for _, gStr := range rawGroups {
			if gVal, pErr := strconv.ParseUint(gStr, 10, 32); pErr == nil {
				suppGroups = append(suppGroups, uint32(gVal))
			}
		}
	}

	detector := p.Detector
	if detector == nil {
		detector = NewDetector()
	}
	sess := detector.Detect(uid, u.HomeDir)
	if !sess.HasDisplay() {
		return false, fmt.Errorf("no active Wayland or X11 session found for user %q (uid=%d)", req.Username, uid)
	}

	toolBin, toolKind, err := p.resolveDialogTool()
	if err != nil {
		return false, err
	}

	lang := req.LangOverride
	if lang == "" {
		lang = i18n.DetectLang(sess.Language, sess.LCAll, sess.LCMessages, sess.Lang)
	}
	msgs := i18n.Lookup(lang)

	var guideImagePath string
	if toolKind == "kdialog" {
		if pngData := FlipGuidePNG(req.EvenOrder); len(pngData) > 0 {
			stageBase := sess.XDGRuntimeDir
			if stageBase == "" {
				// Never pass "" to os.MkdirTemp here: cupsd sets TMPDIR=/var/spool/cups/tmp
				// (owned by root:cups 0710), which is unreadable after dropping privileges.
				stageBase = "/tmp"
			}
			guidePath, cleanupDir, stageErr := stageUserReadableFile(stageBase, pngData, "flip-guide.png", uid, gid)
			if stageErr == nil {
				defer cleanupDir()
				guideImagePath = guidePath
			}
		}
	}

	title := fmt.Sprintf(msgs.WindowTitle, req.Printer)
	var message string
	if toolKind == "kdialog" {
		message = FormatKDialogHTML(req, msgs, guideImagePath)
	} else {
		message = FormatZenityMarkup(req, msgs)
	}
	args := BuildDialogArgs(toolKind, title, message, msgs)

	cmd := exec.Command(toolBin, args...)
	cmd.Env = BuildDialogEnv(u, sess)
	cmd.Dir = u.HomeDir

	sysAttr := &syscall.SysProcAttr{Setpgid: true}
	if os.Geteuid() == 0 {
		sysAttr.Credential = &syscall.Credential{
			Uid:    uid,
			Gid:    gid,
			Groups: suppGroups,
		}
	}
	cmd.SysProcAttr = sysAttr

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("start %s: %w", toolKind, err)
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

	waitErr := cmd.Wait()
	close(done)

	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if waitErr == nil {
		return true, nil
	}

	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code := exitErr.ExitCode()
		if code == 1 || (toolKind == "zenity" && code == 5) {
			return false, nil
		}
		return false, fmt.Errorf("%s failed (exit %d): %s", toolKind, code, strings.TrimSpace(stderr.String()))
	}
	return false, fmt.Errorf("%s wait failed: %w", toolKind, waitErr)
}

// stageUserReadableFile writes data into a private 0700 temp directory owned by uid:gid
// inside baseDir (typically XDG_RUNTIME_DIR or /tmp, never CUPS's restricted TMPDIR)
// so the privilege-dropped dialog process can read the embedded PNG guide securely.
func stageUserReadableFile(baseDir string, data []byte, filename string, uid, gid uint32) (string, func(), error) {
	if baseDir == "" {
		baseDir = "/tmp"
	}
	dir, err := os.MkdirTemp(baseDir, "flipside-guide-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }

	if err := os.Chmod(dir, 0o700); err != nil {
		cleanup()
		return "", nil, err
	}
	filePath := filepath.Join(dir, filename)
	if err := os.WriteFile(filePath, data, 0o600); err != nil {
		cleanup()
		return "", nil, err
	}
	if os.Geteuid() == 0 {
		if err := os.Chown(dir, int(uid), int(gid)); err != nil {
			cleanup()
			return "", nil, err
		}
		if err := os.Chown(filePath, int(uid), int(gid)); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return filePath, cleanup, nil
}

func (p *Prompter) resolveDialogTool() (bin string, kind string, err error) {
	lookPath := p.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	for _, candidate := range []string{"kdialog", "zenity"} {
		if path, err := lookPath(candidate); err == nil {
			return path, candidate, nil
		}
		stdPath := filepath.Join("/usr/bin", candidate)
		if info, err := os.Stat(stdPath); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return stdPath, candidate, nil
		}
	}
	return "", "", errors.New("neither kdialog nor zenity is installed")
}

func localizedBindingSummary(req DialogRequest, msgs i18n.Messages) string {
	bindingText := msgs.BindingLongEdge
	if strings.EqualFold(req.Binding, "Short-Edge") {
		bindingText = msgs.BindingShortEdge
	}
	orderText := msgs.OrderReverseLabel
	if req.EvenOrder == config.EvenOrderNormal {
		orderText = msgs.OrderNormalLabel
	}
	summary := fmt.Sprintf("%s · %s", bindingText, orderText)
	if req.Rotate == 180 {
		summary += " · " + msgs.AutoRotateBadge
	}
	return summary
}

func localizedStep1(req DialogRequest, msgs i18n.Messages) string {
	if req.EvenOrder == config.EvenOrderNormal {
		return msgs.Step1Normal
	}
	return msgs.Step1Reverse
}

// FormatKDialogHTML builds Qt Rich Text HTML including the inline PNG visual flip diagram.
func FormatKDialogHTML(req DialogRequest, msgs i18n.Messages, guideImagePath string) string {
	var b strings.Builder
	b.WriteString("<qt>")
	if guideImagePath != "" {
		fmt.Fprintf(&b, `<p align="center"><img src="%s" width="520" height="255"/></p>`, html.EscapeString(guideImagePath))
	}

	header := fmt.Sprintf(msgs.HeaderFrontSent, req.OddCount, req.Printer)
	fmt.Fprintf(&b, `<p><b>%s</b></p>`, html.EscapeString(header))

	b.WriteString(`<p>`)
	if req.JobTitle != "" {
		fmt.Fprintf(&b, `<b>%s:</b> %s<br/>`, html.EscapeString(msgs.LabelDocument), html.EscapeString(req.JobTitle))
	}
	fmt.Fprintf(&b, `<b>%s:</b> %s`, html.EscapeString(msgs.LabelBinding), html.EscapeString(localizedBindingSummary(req, msgs)))
	b.WriteString(`</p>`)

	fmt.Fprintf(&b, `<p><b>%s</b><br/>%s<br/>%s<br/>%s</p>`,
		html.EscapeString(msgs.GuideTitle),
		html.EscapeString(localizedStep1(req, msgs)),
		html.EscapeString(msgs.Step2Flip),
		html.EscapeString(msgs.Step3Continue),
	)

	if req.HasBlankPadding {
		fmt.Fprintf(&b, `<p><b>%s</b></p>`, html.EscapeString(msgs.BlankPaddingNote))
	}

	fmt.Fprintf(&b, `<p><small>%s</small></p>`, html.EscapeString(msgs.CancelSafeNote))
	b.WriteString("</qt>")
	return b.String()
}

// FormatZenityMarkup builds Pango markup with a localized visual box-drawing flip guide.
func FormatZenityMarkup(req DialogRequest, msgs i18n.Messages) string {
	var b strings.Builder

	header := fmt.Sprintf(msgs.HeaderFrontSent, req.OddCount, req.Printer)
	fmt.Fprintf(&b, "<b>%s</b>\n", html.EscapeString(header))
	if req.JobTitle != "" {
		fmt.Fprintf(&b, "<b>%s:</b> %s\n", html.EscapeString(msgs.LabelDocument), html.EscapeString(req.JobTitle))
	}
	fmt.Fprintf(&b, "<b>%s:</b> %s\n\n", html.EscapeString(msgs.LabelBinding), html.EscapeString(localizedBindingSummary(req, msgs)))

	// Compact visual flip diagram rendered in monospace inside Pango markup.
	diagram := fmt.Sprintf(
		"┌──────────┐    %s    ┌──────────┐        ┌──────────┐\n"+
			"│  %-6s  │  ─────────▶  │  %-6s  │  ───▶  │  %-6s  │\n"+
			"│  ━━━━━━  │              │  ┄┄┄┄┄┄  │        │    ↓     │\n"+
			"│  %-6s  │              │  %-6s  │        │  %-6s  │\n"+
			"└──────────┘              └──────────┘        └──────────┘",
		msgs.AsciiFlipLabel,
		msgs.AsciiTopMarker, msgs.AsciiTopMarker, msgs.AsciiTopMarker,
		msgs.AsciiFrontLabel, msgs.AsciiBackLabel, msgs.AsciiTrayLabel,
	)
	fmt.Fprintf(&b, "<tt>%s</tt>\n\n", html.EscapeString(diagram))

	fmt.Fprintf(&b, "<b>%s</b>\n%s\n%s\n%s",
		html.EscapeString(msgs.GuideTitle),
		html.EscapeString(localizedStep1(req, msgs)),
		html.EscapeString(msgs.Step2Flip),
		html.EscapeString(msgs.Step3Continue),
	)

	if req.HasBlankPadding {
		fmt.Fprintf(&b, "\n\n<b>%s</b>", html.EscapeString(msgs.BlankPaddingNote))
	}
	fmt.Fprintf(&b, "\n\n<small>%s</small>", html.EscapeString(msgs.CancelSafeNote))
	return b.String()
}

// BuildDialogArgs builds the exact command-line argument slice for kdialog or zenity.
func BuildDialogArgs(toolKind, title, message string, msgs i18n.Messages) []string {
	if toolKind == "kdialog" {
		return []string{
			"--title", title,
			"--yesno", message,
			"--yes-label", msgs.YesButton,
			"--no-label", msgs.NoButton,
		}
	}
	return []string{
		"--question",
		"--title=" + title,
		"--text=" + message,
		"--ok-label=" + msgs.YesButton,
		"--cancel-label=" + msgs.NoButton,
	}
}

// BuildDialogEnv produces a minimal, safe environment for the unprivileged dialog process.
func BuildDialogEnv(u *user.User, sess SessionEnv) []string {
	lang := sess.Lang
	if lang == "" {
		lang = "C.UTF-8"
	}
	env := []string{
		"HOME=" + u.HomeDir,
		"USER=" + u.Username,
		"LOGNAME=" + u.Username,
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"LANG=" + lang,
	}
	if sess.LCAll != "" {
		env = append(env, "LC_ALL="+sess.LCAll)
	}
	if sess.LCMessages != "" {
		env = append(env, "LC_MESSAGES="+sess.LCMessages)
	}
	if sess.Language != "" {
		env = append(env, "LANGUAGE="+sess.Language)
	}
	if sess.XDGRuntimeDir != "" {
		env = append(env, "XDG_RUNTIME_DIR="+sess.XDGRuntimeDir)
	}
	if sess.WaylandDisplay != "" {
		env = append(env, "WAYLAND_DISPLAY="+sess.WaylandDisplay)
	}
	if sess.Display != "" {
		env = append(env, "DISPLAY="+sess.Display)
	}
	if sess.XAuthority != "" {
		env = append(env, "XAUTHORITY="+sess.XAuthority)
	}
	if sess.DBusSessionBusAddress != "" {
		env = append(env, "DBUS_SESSION_BUS_ADDRESS="+sess.DBusSessionBusAddress)
	}
	if sess.XDGCurrentDesktop != "" {
		env = append(env, "XDG_CURRENT_DESKTOP="+sess.XDGCurrentDesktop)
	}
	if sess.XDGSessionType != "" {
		env = append(env, "XDG_SESSION_TYPE="+sess.XDGSessionType)
	}
	return env
}

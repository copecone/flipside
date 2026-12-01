package prompt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

	// 2. Scan /proc/<pid>/environ for processes owned by uid to extract graphical env vars.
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
		// Ignore non-graphical processes unless nothing else exists.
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
	Binding         string
	OddCount        int
	EvenCount       int
	HasBlankPadding bool
	EvenOrder       string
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
// and shows a kdialog (or zenity fallback) confirmation dialog.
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

	title := fmt.Sprintf("Flipside Manual Duplex — %s", req.Printer)
	message := FormatDialogMessage(req)
	args := BuildDialogArgs(toolKind, title, message)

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
		// Both kdialog and zenity exit 1 when user clicks Cancel/No or closes the dialog.
		// zenity also exits 5 on timeout.
		if code == 1 || (toolKind == "zenity" && code == 5) {
			return false, nil
		}
		return false, fmt.Errorf("%s failed (exit %d): %s", toolKind, code, strings.TrimSpace(stderr.String()))
	}
	return false, fmt.Errorf("%s wait failed: %w", toolKind, waitErr)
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

// FormatDialogMessage constructs the human-readable instructions shown in the popup.
func FormatDialogMessage(req DialogRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Front pages (%d) have been sent to %s.\n", req.OddCount, req.Printer)
	if req.JobTitle != "" {
		fmt.Fprintf(&b, "Document: %s\n", req.JobTitle)
	}
	if req.Binding != "" {
		fmt.Fprintf(&b, "Binding: %s (even order: %s)\n", req.Binding, req.EvenOrder)
	}
	b.WriteString("\nWait for the printer to finish all front pages, reinsert the stack into the paper tray for the back side, then click \"Print Even Pages\".\n")
	if req.HasBlankPadding {
		b.WriteString("\nNote: This document has an odd number of pages; a blank page is automatically included to keep sheet alignment.\n")
	}
	return b.String()
}

// BuildDialogArgs builds the exact command-line argument slice for kdialog or zenity.
func BuildDialogArgs(toolKind, title, message string) []string {
	if toolKind == "kdialog" {
		return []string{
			"--title", title,
			"--yesno", message,
			"--yes-label", "Print Even Pages",
			"--no-label", "Cancel",
		}
	}
	return []string{
		"--question",
		"--title=" + title,
		"--text=" + message,
		"--ok-label=Print Even Pages",
		"--cancel-label=Cancel",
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

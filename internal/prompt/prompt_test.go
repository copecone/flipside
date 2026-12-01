package prompt

import (
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDetectorDetectWaylandAndProc(t *testing.T) {
	root := t.TempDir()
	runUserDir := filepath.Join(root, "run", "user")
	procDir := filepath.Join(root, "proc")
	x11Dir := filepath.Join(root, "x11")

	uidDir := filepath.Join(runUserDir, "1000")
	if err := os.MkdirAll(uidDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Create wayland-0, wayland-0.lock (must be ignored), and bus.
	for _, f := range []string{"wayland-0", "wayland-0.lock", "bus"} {
		if err := os.WriteFile(filepath.Join(uidDir, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Process 101: headless daemon (no display).
	pid101 := filepath.Join(procDir, "101")
	if err := os.MkdirAll(pid101, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pid101, "environ"), []byte("HOME=/home/alice\x00USER=alice\x00"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Process 202: KDE Wayland desktop session.
	pid202 := filepath.Join(procDir, "202")
	if err := os.MkdirAll(pid202, 0o755); err != nil {
		t.Fatal(err)
	}
	env202 := strings.Join([]string{
		"XDG_RUNTIME_DIR=" + uidDir,
		"WAYLAND_DISPLAY=wayland-0",
		"DISPLAY=:0",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(uidDir, "bus"),
		"XDG_CURRENT_DESKTOP=KDE",
		"XDG_SESSION_TYPE=wayland",
		"LANG=en_US.UTF-8",
	}, "\x00") + "\x00"
	if err := os.WriteFile(filepath.Join(pid202, "environ"), []byte(env202), 0o600); err != nil {
		t.Fatal(err)
	}

	det := &Detector{
		ProcDir:        procDir,
		RunUserDir:     runUserDir,
		X11SocketDir:   x11Dir,
		CheckOwnership: false,
	}

	sess := det.Detect(1000, "/home/alice")
	if sess.XDGRuntimeDir != uidDir {
		t.Errorf("XDGRuntimeDir = %q, want %q", sess.XDGRuntimeDir, uidDir)
	}
	if sess.WaylandDisplay != "wayland-0" {
		t.Errorf("WaylandDisplay = %q, want wayland-0", sess.WaylandDisplay)
	}
	if sess.Display != ":0" {
		t.Errorf("Display = %q, want :0", sess.Display)
	}
	if sess.XDGCurrentDesktop != "KDE" {
		t.Errorf("XDGCurrentDesktop = %q, want KDE", sess.XDGCurrentDesktop)
	}
	if !sess.HasDisplay() {
		t.Errorf("expected HasDisplay() == true")
	}
}

func TestDetectorFallbackX11Socket(t *testing.T) {
	root := t.TempDir()
	x11Dir := filepath.Join(root, "x11")
	homeDir := filepath.Join(root, "home")
	if err := os.MkdirAll(x11Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(x11Dir, "X0"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	xauthPath := filepath.Join(homeDir, ".Xauthority")
	if err := os.WriteFile(xauthPath, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}

	det := &Detector{
		ProcDir:        filepath.Join(root, "proc-missing"),
		RunUserDir:     filepath.Join(root, "run-missing"),
		X11SocketDir:   x11Dir,
		CheckOwnership: false,
	}

	sess := det.Detect(1000, homeDir)
	if sess.Display != ":0" {
		t.Errorf("Display = %q, want :0", sess.Display)
	}
	if sess.XAuthority != xauthPath {
		t.Errorf("XAuthority = %q, want %q", sess.XAuthority, xauthPath)
	}
}

func TestBuildDialogArgsAndEnv(t *testing.T) {
	kdArgs := BuildDialogArgs("kdialog", "Title", "Body")
	wantKD := []string{"--title", "Title", "--yesno", "Body", "--yes-label", "Print Even Pages", "--no-label", "Cancel"}
	if !reflect.DeepEqual(kdArgs, wantKD) {
		t.Errorf("kdialog args = %v, want %v", kdArgs, wantKD)
	}

	znArgs := BuildDialogArgs("zenity", "Title", "Body")
	wantZN := []string{"--question", "--title=Title", "--text=Body", "--ok-label=Print Even Pages", "--cancel-label=Cancel"}
	if !reflect.DeepEqual(znArgs, wantZN) {
		t.Errorf("zenity args = %v, want %v", znArgs, wantZN)
	}

	u := &user.User{Username: "alice", HomeDir: "/home/alice"}
	env := BuildDialogEnv(u, SessionEnv{
		XDGRuntimeDir:         "/run/user/1000",
		WaylandDisplay:        "wayland-0",
		DBusSessionBusAddress: "unix:path=/run/user/1000/bus",
	})
	joined := strings.Join(env, "\n")
	for _, want := range []string{
		"HOME=/home/alice",
		"USER=alice",
		"XDG_RUNTIME_DIR=/run/user/1000",
		"WAYLAND_DISPLAY=wayland-0",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in dialog env:\n%s", want, joined)
		}
	}
}

package prompt

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/copecone/flipside/internal/config"
	"github.com/copecone/flipside/internal/i18n"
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
	for _, f := range []string{"wayland-0", "wayland-0.lock", "bus"} {
		if err := os.WriteFile(filepath.Join(uidDir, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	pid101 := filepath.Join(procDir, "101")
	if err := os.MkdirAll(pid101, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pid101, "environ"), []byte("HOME=/home/alice\x00USER=alice\x00"), 0o600); err != nil {
		t.Fatal(err)
	}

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
		"LANG=ko_KR.UTF-8",
		"LC_MESSAGES=ko_KR.UTF-8",
		"LANGUAGE=ko:en",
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
	if sess.Lang != "ko_KR.UTF-8" || sess.LCMessages != "ko_KR.UTF-8" || sess.Language != "ko:en" {
		t.Errorf("locale fields not captured: %+v", sess)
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

func TestFlipGuidePNG(t *testing.T) {
	var prevBounds image.Rectangle
	for _, order := range []string{config.EvenOrderReverse, config.EvenOrderNormal} {
		data := FlipGuidePNG(order)
		if len(data) == 0 {
			t.Fatalf("FlipGuidePNG(%q) returned empty bytes", order)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("invalid embedded PNG for %q: %v", order, err)
		}
		if img.Bounds().Dx() < 1000 || img.Bounds().Dy() < 400 {
			t.Errorf("expected HiDPI embedded PNG dimensions, got %v", img.Bounds())
		}
		if !prevBounds.Empty() && img.Bounds() != prevBounds {
			t.Errorf("mismatched guide dimensions: %v vs %v", img.Bounds(), prevBounds)
		}
		prevBounds = img.Bounds()
	}
	if bytes.Equal(FlipGuidePNG(config.EvenOrderReverse), FlipGuidePNG(config.EvenOrderNormal)) {
		t.Errorf("reverse and normal flip guide PNGs should differ")
	}
}

func TestFormatDialogsLocalizedAndEscaped(t *testing.T) {
	req := DialogRequest{
		Printer:         "Printer_1",
		JobTitle:        "<Annual & Report>",
		Binding:         "Short-Edge",
		OddCount:        2,
		EvenCount:       2,
		HasBlankPadding: true,
		EvenOrder:       config.EvenOrderReverse,
		Rotate:          180,
	}

	ko := i18n.Lookup(i18n.LangKO)
	htmlOut := FormatKDialogHTML(req, ko, "/tmp/flip-guide.png")
	for _, want := range []string{
		`<img src="/tmp/flip-guide.png" width="520" height="255"/>`,
		`Printer_1: 앞면 2쪽 출력 완료`,
		`&lt;Annual &amp; Report&gt;`,
		`짧은 쪽 제본`,
		`180° 회전`,
		`빨간 선(위쪽)`,
		`빈 페이지 1쪽`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("kdialog HTML missing %q:\n%s", want, htmlOut)
		}
	}
	if strings.Contains(htmlOut, "%!") {
		t.Errorf("format directive error in kdialog HTML:\n%s", htmlOut)
	}

	en := i18n.Lookup(i18n.LangEN)
	pangoOut := FormatZenityMarkup(req, en)
	for _, want := range []string{
		`<tt>`,
		`Printer_1: 2 front page(s) sent`,
		`&lt;Annual &amp; Report&gt;`,
		`Short-Edge`,
		`180° rotated`,
		`red top edge`,
		`blank page`,
	} {
		if !strings.Contains(pangoOut, want) {
			t.Errorf("zenity markup missing %q:\n%s", want, pangoOut)
		}
	}
	if strings.Contains(pangoOut, "%!") {
		t.Errorf("format directive error in zenity markup:\n%s", pangoOut)
	}
}

func TestStageUserReadableFileIgnoresCupsTMPDIR(t *testing.T) {
	runtimeDir := t.TempDir()
	t.Setenv("TMPDIR", "/var/spool/cups/tmp")
	path, cleanup, err := stageUserReadableFile(runtimeDir, []byte("pngdata"), "flip-guide.png", 1000, 1000)
	if err != nil {
		t.Fatalf("stageUserReadableFile failed: %v", err)
	}
	defer cleanup()

	if !strings.HasPrefix(path, runtimeDir) {
		t.Fatalf("staged path %q must be inside runtimeDir %q, not TMPDIR", path, runtimeDir)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "pngdata" {
		t.Fatalf("read staged file = (%q, %v), want (pngdata, nil)", string(got), err)
	}
}

func TestBuildDialogArgsAndEnv(t *testing.T) {
	ko := i18n.Lookup(i18n.LangKO)
	kdArgs := BuildDialogArgs("kdialog", "Title", "Body", ko)
	wantKD := []string{"--title", "Title", "--yesno", "Body", "--yes-label", "뒷면 인쇄", "--no-label", "취소"}
	if !reflect.DeepEqual(kdArgs, wantKD) {
		t.Errorf("kdialog args = %v, want %v", kdArgs, wantKD)
	}

	en := i18n.Lookup(i18n.LangEN)
	znArgs := BuildDialogArgs("zenity", "Title", "Body", en)
	wantZN := []string{"--question", "--title=Title", "--text=Body", "--ok-label=Print Back Pages", "--cancel-label=Cancel"}
	if !reflect.DeepEqual(znArgs, wantZN) {
		t.Errorf("zenity args = %v, want %v", znArgs, wantZN)
	}

	u := &user.User{Username: "alice", HomeDir: "/home/alice"}
	env := BuildDialogEnv(u, SessionEnv{
		XDGRuntimeDir:         "/run/user/1000",
		WaylandDisplay:        "wayland-0",
		DBusSessionBusAddress: "unix:path=/run/user/1000/bus",
		Lang:                  "ko_KR.UTF-8",
		LCMessages:            "ko_KR.UTF-8",
	})
	joined := strings.Join(env, "\n")
	for _, want := range []string{
		"HOME=/home/alice",
		"USER=alice",
		"LANG=ko_KR.UTF-8",
		"LC_MESSAGES=ko_KR.UTF-8",
		"XDG_RUNTIME_DIR=/run/user/1000",
		"WAYLAND_DISPLAY=wayland-0",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in dialog env:\n%s", want, joined)
		}
	}
}

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidatePrinterName(t *testing.T) {
	valid := []string{
		"Canon_G3910",
		"HP-LaserJet-1020",
		"Brother.HL-L2350DW",
		"OfficePrinter1",
		"A",
	}
	for _, name := range valid {
		if err := ValidatePrinterName(name); err != nil {
			t.Errorf("ValidatePrinterName(%q) unexpected error: %v", name, err)
		}
	}

	invalid := []string{
		"",
		".",
		"..",
		"../etc/passwd",
		"foo/bar",
		`foo\bar`,
		"a..b",
		"-leading-dash",
		".hidden",
		"has space",
		"semi;colon",
		"query?x=1",
		"hash#1",
		strings.Repeat("a", 128),
	}
	for _, name := range invalid {
		if err := ValidatePrinterName(name); err == nil {
			t.Errorf("ValidatePrinterName(%q) expected error, got nil", name)
		}
	}
}

func TestValidateBackendScheme(t *testing.T) {
	valid := []string{"ipp", "ipps", "usb", "dnssd", "socket", "lpd", "smb", "gutenprint53+usb", "cups-pdf"}
	for _, s := range valid {
		if err := ValidateBackendScheme(s); err != nil {
			t.Errorf("ValidateBackendScheme(%q) unexpected error: %v", s, err)
		}
	}

	invalid := []string{"", "flipside", "FLIPSIDE", "../bin/sh", "a/b", "123usb", "foo bar", "a..b"}
	for _, s := range invalid {
		if err := ValidateBackendScheme(s); err == nil {
			t.Errorf("ValidateBackendScheme(%q) expected error, got nil", s)
		}
	}
}

func TestValidateUsername(t *testing.T) {
	valid := []string{"alice", "copecone", "john.doe", "svc-print", "_lp", "User_01"}
	for _, u := range valid {
		if err := ValidateUsername(u); err != nil {
			t.Errorf("ValidateUsername(%q) unexpected error: %v", u, err)
		}
	}

	invalid := []string{"", "../root", "a/b", "bad user", "user;id", "user$(whoami)", "a..b", "-flag"}
	for _, u := range invalid {
		if err := ValidateUsername(u); err == nil {
			t.Errorf("ValidateUsername(%q) expected error, got nil", u)
		}
	}
}

func TestFormatAndParseDeviceURI(t *testing.T) {
	raw, err := FormatDeviceURI("Canon_G3910", EvenOrderReverse, 0, 180)
	if err != nil {
		t.Fatalf("FormatDeviceURI failed: %v", err)
	}

	parsed, err := ParseDeviceURI(raw)
	if err != nil {
		t.Fatalf("ParseDeviceURI(%q) failed: %v", raw, err)
	}
	if parsed.Printer != "Canon_G3910" || parsed.EvenOrder != EvenOrderReverse || parsed.LongRotate != 0 || parsed.ShortRotate != 180 {
		t.Fatalf("unexpected parsed URI: %+v", parsed)
	}
	if !parsed.HasEvenOrder || !parsed.HasLongRotate || !parsed.HasShortRotate {
		t.Fatalf("expected all Has* flags to be true: %+v", parsed)
	}

	// Omitted query params should fall back to defaults and leave Has* false.
	minimal, err := ParseDeviceURI("flipside://Brother_HL")
	if err != nil {
		t.Fatalf("ParseDeviceURI minimal failed: %v", err)
	}
	if minimal.Printer != "Brother_HL" || minimal.HasEvenOrder || minimal.HasLongRotate || minimal.HasShortRotate {
		t.Fatalf("unexpected minimal parse: %+v", minimal)
	}

	badURIs := []string{
		"",
		"ipp://Canon_G3910",
		"flipside://../etc",
		"flipside://user:pass@Canon_G3910",
		"flipside://Canon_G3910:631",
		"flipside://Canon_G3910/extra/path",
		"flipside://Canon_G3910?even_order=invalid",
		"flipside://Canon_G3910?long_rotate=90",
		"flipside://Canon_G3910?short_rotate=abc",
	}
	for _, bad := range badURIs {
		if _, err := ParseDeviceURI(bad); err == nil {
			t.Errorf("ParseDeviceURI(%q) expected error, got nil", bad)
		}
	}
}

func TestSanitizeURIForDisplay(t *testing.T) {
	got := SanitizeURIForDisplay("smb://alice:supersecret@printserver/Canon")
	if strings.Contains(got, "supersecret") {
		t.Fatalf("password leaked in sanitized URI: %s", got)
	}
	if !strings.Contains(got, "alice:") {
		t.Fatalf("expected username preserved: %s", got)
	}

	plain := "usb://Canon/G3910%20series?serial=123456"
	if SanitizeURIForDisplay(plain) != plain {
		t.Fatalf("plain URI was modified unexpectedly")
	}
}

func TestStoreCRUD(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	origPPDBytes := []byte("*PPD-Adobe: \"4.3\"\n*NickName: \"Test Printer\"\n")
	ppdPath, err := store.SaveOriginalPPD("Test_Printer", origPPDBytes)
	if err != nil {
		t.Fatalf("SaveOriginalPPD failed: %v", err)
	}
	if ppdPath != filepath.Join(dir, "Test_Printer", "original.ppd") {
		t.Fatalf("unexpected original PPD path: %s", ppdPath)
	}

	cfg := PrinterConfig{
		Printer:     "Test_Printer",
		OriginalURI: "usb://Vendor/Model?serial=123",
		OriginalPPD: ppdPath,
		FinalMIME:   "image/pwg-raster",
		EvenOrder:   EvenOrderReverse,
		LongRotate:  0,
		ShortRotate: 180,
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	exists, err := store.Exists("Test_Printer")
	if err != nil || !exists {
		t.Fatalf("Exists returned (%v, %v), want (true, nil)", exists, err)
	}

	loaded, err := store.Load("Test_Printer")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.OriginalURI != cfg.OriginalURI || loaded.FinalMIME != cfg.FinalMIME || loaded.EvenOrder != cfg.EvenOrder {
		t.Fatalf("loaded config mismatch: got %+v, want %+v", loaded, cfg)
	}

	readPPD, err := store.ReadOriginalPPD("Test_Printer")
	if err != nil || string(readPPD) != string(origPPDBytes) {
		t.Fatalf("ReadOriginalPPD mismatch: got %q, err %v", string(readPPD), err)
	}

	list, err := store.List()
	if err != nil || len(list) != 1 || list[0].Printer != "Test_Printer" {
		t.Fatalf("List returned (%+v, %v)", list, err)
	}

	if err := store.Delete("Test_Printer"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Test_Printer")); !os.IsNotExist(err) {
		t.Fatalf("expected printer dir removed, stat err=%v", err)
	}

	// Traversal must fail.
	if _, err := store.Load("../outside"); err == nil {
		t.Fatalf("expected error on path traversal Load")
	}
}

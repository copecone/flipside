package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	Scheme = "flipside"

	EvenOrderNormal  = "normal"
	EvenOrderReverse = "reverse"

	DefaultConfigDir      = "/etc/flipside"
	DefaultCupsPPDDir     = "/etc/cups/ppd"
	DefaultCupsBackendDir = "/usr/lib/cups/backend"
	DefaultInstallBinPath = "/usr/local/bin/flipside"
	DefaultBackendPath    = "/usr/lib/cups/backend/flipside"
)

var (
	// printerNameRe allows standard CUPS queue names while blocking path traversal,
	// whitespace, URL delimiters, and shell metacharacters.
	printerNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,126}$`)

	// schemeRe follows RFC 3986 URI scheme syntax (also supports e.g. gutenprint53+usb).
	schemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]{0,63}$`)

	// usernameRe follows standard POSIX / SSSD Linux usernames.
	usernameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9._-]{0,63}\$?$`)

	// mimeRe matches standard "type/subtype" MIME strings.
	mimeRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+-]{0,63}/[A-Za-z0-9][A-Za-z0-9.+-]{0,127}$`)
)

// ValidatePrinterName checks that a CUPS printer queue name is safe and valid.
func ValidatePrinterName(name string) error {
	if name == "" {
		return errors.New("printer name must not be empty")
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("invalid printer name %q: path traversal sequence not allowed", name)
	}
	if !printerNameRe.MatchString(name) {
		return fmt.Errorf("invalid printer name %q: must match %s", name, printerNameRe.String())
	}
	return nil
}

// ValidateBackendScheme validates a CUPS backend scheme name (the binary name
// inside /usr/lib/cups/backend/) and prevents recursive flipside wrapping.
func ValidateBackendScheme(scheme string) error {
	if scheme == "" {
		return errors.New("backend scheme must not be empty")
	}
	if strings.Contains(scheme, "..") {
		return fmt.Errorf("invalid backend scheme %q: path traversal not allowed", scheme)
	}
	if !schemeRe.MatchString(scheme) {
		return fmt.Errorf("invalid backend scheme %q", scheme)
	}
	if strings.EqualFold(scheme, Scheme) {
		return fmt.Errorf("invalid backend scheme %q: recursive wrapping is not allowed", scheme)
	}
	return nil
}

// ValidateUsername checks that a Linux username conforms to a strict whitelist.
func ValidateUsername(username string) error {
	if username == "" {
		return errors.New("username must not be empty")
	}
	if strings.Contains(username, "..") {
		return fmt.Errorf("invalid username %q", username)
	}
	if !usernameRe.MatchString(username) {
		return fmt.Errorf("invalid username %q", username)
	}
	return nil
}

// ValidateEvenOrder ensures even_order is either "normal" or "reverse".
func ValidateEvenOrder(order string) error {
	switch order {
	case EvenOrderNormal, EvenOrderReverse:
		return nil
	default:
		return fmt.Errorf("invalid even_order %q: must be %q or %q", order, EvenOrderNormal, EvenOrderReverse)
	}
}

// ValidateRotation ensures page rotation is either 0 or 180 degrees.
func ValidateRotation(deg int) error {
	if deg != 0 && deg != 180 {
		return fmt.Errorf("invalid rotation %d: must be 0 or 180", deg)
	}
	return nil
}

// ValidateMIME ensures a MIME type string is syntactically valid.
func ValidateMIME(mime string) error {
	if mime == "" {
		return errors.New("MIME type must not be empty")
	}
	if !mimeRe.MatchString(mime) {
		return fmt.Errorf("invalid MIME type %q", mime)
	}
	return nil
}

// ExtractScheme parses a CUPS Device URI and returns its validated lowercase scheme.
func ExtractScheme(rawURI string) (string, error) {
	if strings.TrimSpace(rawURI) == "" {
		return "", errors.New("device URI must not be empty")
	}
	u, err := url.Parse(rawURI)
	if err != nil {
		return "", fmt.Errorf("parse device URI: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if err := ValidateBackendScheme(scheme); err != nil {
		return "", err
	}
	return scheme, nil
}

// SanitizeURIForDisplay masks any password embedded in a CUPS Device URI.
func SanitizeURIForDisplay(rawURI string) string {
	u, err := url.Parse(rawURI)
	if err != nil {
		return rawURI
	}
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			u.User = url.UserPassword(u.User.Username(), "*****")
			return u.String()
		}
	}
	return rawURI
}

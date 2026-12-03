package backend

import (
	"crypto/rand"
	"fmt"
	"strings"
)

// DuplexMode represents the requested duplex binding mode parsed from CUPS job options.
type DuplexMode int

const (
	DuplexNone DuplexMode = iota
	DuplexLongEdge
	DuplexShortEdge
)

func (m DuplexMode) String() string {
	switch m {
	case DuplexLongEdge:
		return "Long-Edge"
	case DuplexShortEdge:
		return "Short-Edge"
	default:
		return "One-Sided"
	}
}

var duplexOptionKeys = map[string]bool{
	"sides":      true,
	"nosides":    true,
	"duplex":     true,
	"noduplex":   true,
	"jclduplex":  true,
	"efduplex":   true,
	"kd03duplex": true,
	"cnduplex":   true,
	"brduplex":   true,
	"arduplex":   true,
	"duplexmode": true,
}

// ParseAndCleanOptions extracts the effective DuplexMode from a CUPS options string
// and returns a cleaned options string with all duplex-related keys removed while
// preserving every other option and its quoting.
func ParseAndCleanOptions(raw string) (DuplexMode, string) {
	tokens := tokenizeOptions(raw)

	var (
		hasSides  bool
		sidesMode DuplexMode
		hasPPD    bool
		ppdMode   DuplexMode
		cleaned   []string
	)

	for _, tok := range tokens {
		key, val, hasVal := splitOptionToken(tok)
		lowerKey := strings.ToLower(key)

		if duplexOptionKeys[lowerKey] {
			if lowerKey == "sides" && hasVal {
				if mode, ok := parseSidesValue(val); ok {
					hasSides = true
					sidesMode = mode
				}
			} else if lowerKey == "nosides" || lowerKey == "noduplex" {
				hasPPD = true
				ppdMode = DuplexNone
			} else if hasVal {
				if mode, ok := parseDuplexValue(val); ok {
					hasPPD = true
					ppdMode = mode
				}
			}
			continue
		}

		cleaned = append(cleaned, tok)
	}

	mode := DuplexNone
	if hasSides {
		mode = sidesMode
	} else if hasPPD {
		mode = ppdMode
	}
	return mode, strings.Join(cleaned, " ")
}

// WithFreshJobUUID returns a CUPS options string with any existing job-uuid
// replaced by a newly generated RFC 4122 UUID v4 (job-uuid=urn:uuid:<uuid>).
// Vendor PPD filters and backends (such as Canon's rastertocanonij + cnijlgmon3)
// correlate job completion by matching this UUID between the filtered stream and
// the backend's argv[5]; generating one per pass also ensures duplex pass 1 and
// pass 2 are tracked as distinct jobs by the printer.
func WithFreshJobUUID(raw string) string {
	tokens := tokenizeOptions(raw)
	out := make([]string, 0, len(tokens)+1)
	for _, tok := range tokens {
		key, _, _ := splitOptionToken(tok)
		if strings.EqualFold(key, "job-uuid") {
			continue
		}
		out = append(out, tok)
	}
	out = append(out, "job-uuid=urn:uuid:"+newUUIDv4())
	return strings.Join(out, " ")
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func parseSidesValue(val string) (DuplexMode, bool) {
	switch strings.ToLower(unquoteOptionValue(val)) {
	case "two-sided-long-edge":
		return DuplexLongEdge, true
	case "two-sided-short-edge":
		return DuplexShortEdge, true
	case "one-sided":
		return DuplexNone, true
	default:
		return DuplexNone, false
	}
}

func parseDuplexValue(val string) (DuplexMode, bool) {
	switch strings.ToLower(unquoteOptionValue(val)) {
	case "duplexnotumble", "longedge", "vertical", "true", "two-sided-long-edge":
		return DuplexLongEdge, true
	case "duplextumble", "shortedge", "horizontal", "two-sided-short-edge":
		return DuplexShortEdge, true
	case "none", "off", "false", "simplex", "one-sided":
		return DuplexNone, true
	default:
		return DuplexNone, false
	}
}

// tokenizeOptions splits a CUPS options string on unquoted whitespace while
// preserving single quotes, double quotes, and backslash escapes intact.
func tokenizeOptions(raw string) []string {
	var tokens []string
	var cur strings.Builder
	var quote byte
	escaped := false

	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && quote != '\'' {
			cur.WriteByte(c)
			escaped = true
			continue
		}
		if quote != 0 {
			cur.WriteByte(c)
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	return tokens
}

func splitOptionToken(tok string) (key, val string, hasVal bool) {
	idx := strings.IndexByte(tok, '=')
	if idx < 0 {
		return tok, "", false
	}
	return tok[:idx], tok[idx+1:], true
}

func unquoteOptionValue(val string) string {
	if len(val) >= 2 {
		if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
			return val[1 : len(val)-1]
		}
	}
	return val
}

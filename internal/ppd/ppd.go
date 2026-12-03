package ppd

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	// PatchedFilterLine forces CUPS to stop filtering at application/vnd.cups-pdf
	// so the flipside backend receives a clean PDF after pdftopdf.
	PatchedFilterLine = `*cupsFilter2: "application/vnd.cups-pdf application/vnd.cups-pdf 0 -"`
	ManualCopiesLine  = `*cupsManualCopies: true`
	BackSideLine      = `*cupsBackSide: Normal`
	OutputOrderLine   = `*DefaultOutputOrder: Normal`
)

var duplexBlockLines = []string{
	`*OpenUI *Duplex/2-Sided Printing: PickOne`,
	`*OrderDependency: 10 AnySetup *Duplex`,
	`*DefaultDuplex: None`,
	`*Duplex None/Off: ""`,
	`*Duplex DuplexNoTumble/Long-Edge Binding: ""`,
	`*Duplex DuplexTumble/Short-Edge Binding: ""`,
	`*CloseUI: *Duplex`,
}

// FilterRule represents a parsed *cupsFilter or *cupsFilter2 entry from a PPD.
type FilterRule struct {
	IsV2       bool
	SourceMIME string
	DestMIME   string
	Cost       int
	Filter     string
}

// FilterDetection holds the detected output pipeline details for an original PPD.
type FilterDetection struct {
	// FinalMIME is the MIME type reported to the original backend (e.g. image/pwg-raster).
	FinalMIME string
	// FilterMIME is the MIME type passed to cupsfilter -m when UsePPDFilters is false.
	FilterMIME string
	// UsePPDFilters is true when the PPD defines a non-"-" driver filter executable
	// (e.g. rastertogutenprint, foomatic-rip), requiring cupsfilter -e -m printer/<name>.
	UsePPDFilters bool
}

// ParseFilterRules extracts all *cupsFilter and *cupsFilter2 directives from a PPD.
func ParseFilterRules(content []byte) []FilterRule {
	lines := splitLines(content)
	var rules []FilterRule

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "*cupsFilter2:") {
			if rule, ok := parseFilterLine(line[len("*cupsFilter2:"):], true); ok {
				rules = append(rules, rule)
			}
		} else if strings.HasPrefix(line, "*cupsFilter:") {
			if rule, ok := parseFilterLine(line[len("*cupsFilter:"):], false); ok {
				rules = append(rules, rule)
			}
		}
	}
	return rules
}

func parseFilterLine(rest string, isV2 bool) (FilterRule, bool) {
	val := strings.TrimSpace(rest)
	val = strings.Trim(val, `"`)
	fields := strings.Fields(val)
	if isV2 {
		if len(fields) < 4 {
			return FilterRule{}, false
		}
		cost, err := strconv.Atoi(fields[2])
		if err != nil {
			return FilterRule{}, false
		}
		return FilterRule{
			IsV2:       true,
			SourceMIME: strings.ToLower(fields[0]),
			DestMIME:   strings.ToLower(fields[1]),
			Cost:       cost,
			Filter:     fields[3],
		}, true
	}
	if len(fields) < 3 {
		return FilterRule{}, false
	}
	cost, err := strconv.Atoi(fields[1])
	if err != nil {
		return FilterRule{}, false
	}
	src := strings.ToLower(fields[0])
	return FilterRule{
		IsV2:       false,
		SourceMIME: src,
		DestMIME:   src,
		Cost:       cost,
		Filter:     fields[2],
	}, true
}

// DetectFinalMIME inspects *cupsFilter and *cupsFilter2 lines in an original PPD
// and determines the best final output MIME type for rendering PDF jobs.
func DetectFinalMIME(content []byte) (FilterDetection, error) {
	if len(bytes.TrimSpace(content)) == 0 {
		return FilterDetection{}, errors.New("empty PPD content")
	}

	rules := ParseFilterRules(content)
	if len(rules) == 0 {
		// Classic PostScript PPD without explicit *cupsFilter directives.
		return FilterDetection{
			FinalMIME:     "application/postscript",
			FilterMIME:    "application/vnd.cups-postscript",
			UsePPDFilters: false,
		}, nil
	}

	var candidates []FilterRule
	for _, r := range rules {
		if isIgnoredFilterMIME(r.SourceMIME) || isIgnoredFilterMIME(r.DestMIME) {
			continue
		}
		// Skip single-image passthroughs (e.g. image/jpeg, image/png) that cannot
		// be targeted from a PDF stream.
		if r.Filter == "-" && isImageOnlyPassthrough(r.SourceMIME) {
			continue
		}
		candidates = append(candidates, r)
	}

	if len(candidates) == 0 {
		return FilterDetection{}, fmt.Errorf("no PDF-compatible *cupsFilter/*cupsFilter2 entry found in PPD")
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Cost != candidates[j].Cost {
			return candidates[i].Cost < candidates[j].Cost
		}
		pi := mimePreference(candidates[i].DestMIME)
		pj := mimePreference(candidates[j].DestMIME)
		if pi != pj {
			return pi < pj
		}
		// Prefer *cupsFilter2 over legacy *cupsFilter when otherwise tied.
		if candidates[i].IsV2 != candidates[j].IsV2 {
			return candidates[i].IsV2
		}
		return false
	})

	best := candidates[0]
	if best.Filter != "-" {
		return FilterDetection{
			FinalMIME:     best.DestMIME,
			FilterMIME:    best.SourceMIME,
			UsePPDFilters: true,
		}, nil
	}

	finalMIME := best.DestMIME
	filterMIME := best.SourceMIME
	if best.SourceMIME == "application/vnd.cups-postscript" && !best.IsV2 {
		finalMIME = "application/postscript"
		filterMIME = "application/vnd.cups-postscript"
	} else if best.SourceMIME == "application/postscript" {
		// CUPS pdftops produces application/vnd.cups-postscript.
		filterMIME = "application/vnd.cups-postscript"
	}

	return FilterDetection{
		FinalMIME:     finalMIME,
		FilterMIME:    filterMIME,
		UsePPDFilters: false,
	}, nil
}

func isIgnoredFilterMIME(mime string) bool {
	switch mime {
	case "application/vnd.cups-command", "application/vnd.cups-banner":
		return true
	default:
		return false
	}
}

func isImageOnlyPassthrough(mime string) bool {
	switch mime {
	case "image/jpeg", "image/png", "image/tiff", "image/gif", "image/bmp", "text/plain":
		return true
	default:
		return false
	}
}

func mimePreference(mime string) int {
	switch mime {
	case "image/pwg-raster":
		return 1
	case "application/pdf", "application/vnd.cups-pdf":
		return 2
	case "image/urf":
		return 3
	case "application/vnd.cups-raster":
		return 4
	case "application/postscript", "application/vnd.cups-postscript":
		return 5
	case "application/pclm":
		return 6
	default:
		return 50
	}
}

// Patch modifies a CUPS PPD in-place for manual duplex wrapping while preserving
// all existing printer options (PageSize, ColorModel, MediaType, Quality, etc.).
// Patch is strictly idempotent: Patch(Patch(ppd)) == Patch(ppd).
func Patch(content []byte) ([]byte, error) {
	if len(bytes.TrimSpace(content)) == 0 {
		return nil, errors.New("cannot patch empty PPD")
	}

	lines := splitLines(content)

	var out []string
	insertedFilter := false
	insertedManualCopies := false
	insertedBackSide := false
	insertedDuplex := false
	inDuplexUI := false

	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)

		// Handle existing *OpenUI *Duplex ... *CloseUI: *Duplex block cleanly
		// so re-patching never duplicates or leaves incomplete duplex entries.
		if inDuplexUI {
			if strings.HasPrefix(trimmed, "*CloseUI:") && strings.Contains(trimmed, "*Duplex") {
				inDuplexUI = false
			}
			continue
		}
		if isOpenUIDuplex(trimmed) {
			inDuplexUI = true
			if !insertedDuplex {
				out = append(out, duplexBlockLines...)
				insertedDuplex = true
			}
			continue
		}
		// Remove any standalone Duplex default/option lines outside an OpenUI block.
		if strings.HasPrefix(trimmed, "*DefaultDuplex:") || strings.HasPrefix(trimmed, "*Duplex ") {
			continue
		}

		// Replace all *cupsFilter / *cupsFilter2 lines with our single cups-pdf rule.
		if strings.HasPrefix(trimmed, "*cupsFilter:") || strings.HasPrefix(trimmed, "*cupsFilter2:") {
			if !insertedFilter {
				out = append(out, PatchedFilterLine)
				insertedFilter = true
			}
			continue
		}

		// Replace existing *cupsManualCopies / *cupsBackSide lines to avoid duplicates.
		if strings.HasPrefix(trimmed, "*cupsManualCopies:") {
			if !insertedManualCopies {
				out = append(out, ManualCopiesLine)
				insertedManualCopies = true
			}
			continue
		}
		if strings.HasPrefix(trimmed, "*cupsBackSide:") {
			if !insertedBackSide {
				out = append(out, BackSideLine)
				insertedBackSide = true
			}
			continue
		}

		// Force normal page order before flipside receives the PDF so pdftopdf
		// does not pre-reverse pages (which breaks odd-page blank padding and even_order).
		if strings.HasPrefix(trimmed, "*DefaultOutputOrder:") {
			out = append(out, OutputOrderLine)
			continue
		}
		if strings.HasPrefix(trimmed, "*PageStackOrder ") {
			if colon := strings.IndexByte(trimmed, ':'); colon > 0 {
				out = append(out, trimmed[:colon+1]+" Normal")
				continue
			}
		}

		out = append(out, raw)
	}

	// Insert missing header directives near the top (after *PPD-Adobe / *NickName or *cupsFilter2).
	var headerExtras []string
	if !insertedFilter {
		headerExtras = append(headerExtras, PatchedFilterLine)
	}
	if !insertedManualCopies {
		headerExtras = append(headerExtras, ManualCopiesLine)
	}
	if !insertedBackSide {
		headerExtras = append(headerExtras, BackSideLine)
	}
	if len(headerExtras) > 0 {
		insertIdx := findHeaderInsertIndex(out)
		updated := make([]string, 0, len(out)+len(headerExtras))
		updated = append(updated, out[:insertIdx]...)
		updated = append(updated, headerExtras...)
		updated = append(updated, out[insertIdx:]...)
		out = updated
	}

	// Append the *OpenUI *Duplex block if it was not already present/replaced.
	if !insertedDuplex {
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "")
		}
		out = append(out, duplexBlockLines...)
	}

	result := strings.Join(out, "\n")
	if !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return []byte(result), nil
}

func isOpenUIDuplex(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "*OpenUI") {
		return false
	}
	rest := strings.TrimSpace(trimmed[len("*OpenUI"):])
	return strings.HasPrefix(rest, "*Duplex:") ||
		strings.HasPrefix(rest, "*Duplex/") ||
		strings.HasPrefix(rest, "*Duplex ")
}

func findHeaderInsertIndex(lines []string) int {
	// Prefer placing right after the patched *cupsFilter2 line if present.
	for i, raw := range lines {
		if strings.TrimSpace(raw) == PatchedFilterLine {
			return i + 1
		}
	}
	// Otherwise place right after *NickName, *ModelName, or *PPD-Adobe.
	anchorPrefixes := []string{"*NickName:", "*ShortNickName:", "*ModelName:", "*PPD-Adobe:"}
	for _, prefix := range anchorPrefixes {
		for i, raw := range lines {
			if strings.HasPrefix(strings.TrimSpace(raw), prefix) {
				return i + 1
			}
		}
	}
	return 0
}

func splitLines(content []byte) []string {
	normalized := bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
	normalized = bytes.TrimSuffix(normalized, []byte("\n"))
	if len(normalized) == 0 {
		return nil
	}
	return strings.Split(string(normalized), "\n")
}

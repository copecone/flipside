package ppd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const sampleIPPEverywherePPD = `*PPD-Adobe: "4.3"
*FormatVersion: "4.3"
*FileVersion: "1.0"
*LanguageVersion: English
*LanguageEncoding: ISOLatin1
*PCFileName: "GENERIC.PPD"
*Manufacturer: "Example"
*Product: "(Single-Sided Inkjet)"
*ModelName: "Example Inkjet"
*ShortNickName: "Example Inkjet"
*NickName: "Example Inkjet - IPP Everywhere"
*cupsVersion: 2.4
*cupsFilter2: "image/jpeg image/jpeg 0 -"
*cupsFilter2: "image/pwg-raster image/pwg-raster 10 -"
*cupsFilter2: "image/urf image/urf 100 -"
*cupsFilter2: "application/vnd.cups-command application/vnd.cups-command 0 -"
*ColorDevice: True
*OpenUI *PageSize/Media Size: PickOne
*DefaultPageSize: A4
*PageSize A4/A4: "<</PageSize[595 842]>>setpagedevice"
*PageSize Letter/US Letter: "<</PageSize[612 792]>>setpagedevice"
*CloseUI: *PageSize
*OpenUI *ColorModel/Color Mode: PickOne
*DefaultColorModel: RGB
*ColorModel RGB/Color: ""
*ColorModel Gray/Grayscale: ""
*CloseUI: *ColorModel
*OpenUI *MediaType/Media Type: PickOne
*DefaultMediaType: Stationary
*MediaType Stationary/Plain Paper: ""
*MediaType PhotographicGlossy/Glossy Photo: ""
*CloseUI: *MediaType
*OpenUI *cupsPrintQuality/Print Quality: PickOne
*DefaultcupsPrintQuality: Normal
*cupsPrintQuality Draft/Draft: ""
*cupsPrintQuality Normal/Normal: ""
*cupsPrintQuality High/High: ""
*CloseUI: *cupsPrintQuality
`

func TestDetectFinalMIME(t *testing.T) {
	tests := []struct {
		name           string
		ppd            string
		wantFinal      string
		wantFilter     string
		wantUsePPDFilt bool
		wantErr        bool
	}{
		{
			name:           "IPP Everywhere skips image/jpeg and command, chooses lowest-cost pwg-raster",
			ppd:            sampleIPPEverywherePPD,
			wantFinal:      "image/pwg-raster",
			wantFilter:     "image/pwg-raster",
			wantUsePPDFilt: false,
		},
		{
			name: "URF only",
			ppd: `*PPD-Adobe: "4.3"
*cupsFilter2: "image/urf image/urf 100 -"
`,
			wantFinal:      "image/urf",
			wantFilter:     "image/urf",
			wantUsePPDFilt: false,
		},
		{
			name: "Gutenprint raster driver filter",
			ppd: `*PPD-Adobe: "4.3"
*cupsFilter: "application/vnd.cups-command 0 commandtocanon"
*cupsFilter: "application/vnd.cups-raster 0 rastertogutenprint.5.3"
`,
			wantFinal:      "application/vnd.cups-raster",
			wantFilter:     "application/vnd.cups-raster",
			wantUsePPDFilt: true,
		},
		{
			name: "Native PDF printer with cupsFilter2 src!=dst",
			ppd: `*PPD-Adobe: "4.3"
*cupsFilter2: "application/vnd.cups-pdf application/pdf 0 -"
*cupsFilter2: "image/pwg-raster image/pwg-raster 100 -"
`,
			wantFinal:      "application/pdf",
			wantFilter:     "application/vnd.cups-pdf",
			wantUsePPDFilt: false,
		},
		{
			name: "Classic PostScript PPD with no cupsFilter lines",
			ppd: `*PPD-Adobe: "4.3"
*NickName: "Legacy PostScript Printer"
*LanguageLevel: "3"
`,
			wantFinal:      "application/postscript",
			wantFilter:     "application/vnd.cups-postscript",
			wantUsePPDFilt: false,
		},
		{
			name:    "Empty PPD fails",
			ppd:     "   \n",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DetectFinalMIME([]byte(tc.ppd))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.FinalMIME != tc.wantFinal || got.FilterMIME != tc.wantFilter || got.UsePPDFilters != tc.wantUsePPDFilt {
				t.Fatalf("got %+v, want Final=%q Filter=%q UsePPD=%v",
					got, tc.wantFinal, tc.wantFilter, tc.wantUsePPDFilt)
			}
		})
	}
}

func TestPatchPreservesOptionsInjectsDuplexAndIsIdempotent(t *testing.T) {
	patched, err := Patch([]byte(sampleIPPEverywherePPD))
	if err != nil {
		t.Fatalf("Patch failed: %v", err)
	}
	s := string(patched)

	// Must preserve all original printer options untouched.
	preserved := []string{
		"*OpenUI *PageSize/Media Size: PickOne",
		"*PageSize A4/A4:",
		"*OpenUI *ColorModel/Color Mode: PickOne",
		"*ColorModel Gray/Grayscale:",
		"*OpenUI *MediaType/Media Type: PickOne",
		"*MediaType PhotographicGlossy/Glossy Photo:",
		"*OpenUI *cupsPrintQuality/Print Quality: PickOne",
		"*cupsPrintQuality High/High:",
	}
	for _, want := range preserved {
		if !strings.Contains(s, want) {
			t.Errorf("patched PPD lost original option %q", want)
		}
	}

	// Must replace all original cupsFilter/cupsFilter2 lines with exactly one patched line.
	if got := strings.Count(s, "*cupsFilter"); got != 1 {
		t.Errorf("expected exactly 1 *cupsFilter* line, got %d\n%s", got, s)
	}
	if !strings.Contains(s, PatchedFilterLine) {
		t.Errorf("missing patched filter line %q", PatchedFilterLine)
	}
	if strings.Contains(s, "image/pwg-raster") || strings.Contains(s, "image/urf") {
		t.Errorf("original filter MIME types should have been removed")
	}

	// Must include cupsManualCopies, cupsBackSide, and full Duplex UI.
	for _, req := range []string{
		ManualCopiesLine,
		BackSideLine,
		"*OpenUI *Duplex/2-Sided Printing: PickOne",
		"*DefaultDuplex: None",
		"*Duplex None/Off:",
		"*Duplex DuplexNoTumble/Long-Edge Binding:",
		"*Duplex DuplexTumble/Short-Edge Binding:",
		"*CloseUI: *Duplex",
	} {
		if strings.Count(s, req) != 1 {
			t.Errorf("expected exactly 1 occurrence of %q, got %d", req, strings.Count(s, req))
		}
	}

	// Strict idempotency: patching an already-patched PPD must produce identical bytes.
	patchedTwice, err := Patch(patched)
	if err != nil {
		t.Fatalf("second Patch failed: %v", err)
	}
	if !bytes.Equal(patched, patchedTwice) {
		t.Fatalf("Patch is not idempotent!\n--- FIRST ---\n%s\n--- SECOND ---\n%s", patched, patchedTwice)
	}
}

func TestPatchReplacesExistingIncompleteDuplexWithoutDuplicates(t *testing.T) {
	input := `*PPD-Adobe: "4.3"
*NickName: "Vendor Printer"
*cupsManualCopies: false
*cupsBackSide: Rotated
*cupsFilter: "application/vnd.cups-raster 0 rastertovendor"
*OpenUI *Duplex/2-Sided: PickOne
*DefaultDuplex: None
*Duplex None/Off: ""
*CloseUI: *Duplex
`
	patched, err := Patch([]byte(input))
	if err != nil {
		t.Fatalf("Patch failed: %v", err)
	}
	s := string(patched)

	if strings.Count(s, "*OpenUI *Duplex") != 1 {
		t.Fatalf("expected 1 *OpenUI *Duplex block, got %d\n%s", strings.Count(s, "*OpenUI *Duplex"), s)
	}
	if strings.Count(s, "*cupsManualCopies:") != 1 || !strings.Contains(s, ManualCopiesLine) {
		t.Fatalf("expected single *cupsManualCopies: true\n%s", s)
	}
	if strings.Count(s, "*cupsBackSide:") != 1 || !strings.Contains(s, BackSideLine) {
		t.Fatalf("expected single *cupsBackSide: Normal\n%s", s)
	}
	if !strings.Contains(s, "DuplexNoTumble") || !strings.Contains(s, "DuplexTumble") {
		t.Fatalf("expected full Duplex options injected\n%s", s)
	}
}

func TestPatchNormalizesReverseOutputOrder(t *testing.T) {
	input := `*PPD-Adobe: "4.3"
*NickName: "Face-Up Inkjet"
*cupsFilter2: "image/pwg-raster image/pwg-raster 100 -"
*OpenUI *OutputBin: PickOne
*DefaultOutputBin: FaceUp
*DefaultOutputOrder: Reverse
*OutputBin FaceUp: ""
*PageStackOrder FaceUp: Reverse
*CloseUI: *OutputBin
`
	patched, err := Patch([]byte(input))
	if err != nil {
		t.Fatalf("Patch failed: %v", err)
	}
	s := string(patched)
	if strings.Contains(s, "Reverse") {
		t.Fatalf("expected all Reverse output-order directives normalized to Normal:\n%s", s)
	}
	if !strings.Contains(s, "*DefaultOutputOrder: Normal") || !strings.Contains(s, "*PageStackOrder FaceUp: Normal") {
		t.Fatalf("missing normalized Normal output-order directives:\n%s", s)
	}
	// Verify idempotency.
	patched2, err := Patch(patched)
	if err != nil {
		t.Fatalf("second Patch failed: %v", err)
	}
	if !bytes.Equal(patched, patched2) {
		t.Fatalf("Patch not idempotent with output-order normalization")
	}
}

func TestPatchPassesCupstestppd(t *testing.T) {
	if _, err := exec.LookPath("cupstestppd"); err != nil {
		t.Skip("cupstestppd not installed; skipping")
	}

	validPPD := `*PPD-Adobe: "4.3"
*FormatVersion: "4.3"
*FileVersion: "1.0"
*LanguageVersion: English
*LanguageEncoding: ISOLatin1
*PCFileName: "TEST.PPD"
*Manufacturer: "Example"
*Product: "(Test Inkjet)"
*ModelName: "Example Test Inkjet"
*ShortNickName: "Example Test Inkjet"
*NickName: "Example Test Inkjet"
*PSVersion: "(3010.000) 0"
*LanguageLevel: "3"
*ColorDevice: True
*DefaultColorSpace: RGB
*FileSystem: False
*Throughput: "1"
*LandscapeOrientation: Plus90
*TTRasterizer: Type42
*cupsVersion: 2.4
*cupsFilter2: "image/pwg-raster image/pwg-raster 0 -"
*OpenUI *PageSize/Media Size: PickOne
*OrderDependency: 10 AnySetup *PageSize
*DefaultPageSize: A4
*PageSize A4/A4: "<</PageSize[595 842]>>setpagedevice"
*CloseUI: *PageSize
*OpenUI *PageRegion/Page Region: PickOne
*OrderDependency: 10 AnySetup *PageRegion
*DefaultPageRegion: A4
*PageRegion A4/A4: "<</PageSize[595 842]>>setpagedevice"
*CloseUI: *PageRegion
*DefaultImageableArea: A4
*ImageableArea A4/A4: "0 0 595 842"
*DefaultPaperDimension: A4
*PaperDimension A4/A4: "595 842"
`
	patched, err := Patch([]byte(validPPD))
	if err != nil {
		t.Fatalf("Patch failed: %v", err)
	}
	ppdPath := filepath.Join(t.TempDir(), "patched.ppd")
	if err := os.WriteFile(ppdPath, patched, 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command("cupstestppd", ppdPath).CombinedOutput()
	if err != nil {
		t.Fatalf("cupstestppd rejected patched PPD: %v\n%s\n--- PPD ---\n%s", err, string(out), string(patched))
	}
}

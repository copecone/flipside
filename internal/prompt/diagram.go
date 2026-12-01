package prompt

import (
	_ "embed"

	"github.com/copecone/flipside/internal/config"
)

//go:embed assets/guide_reverse.png
var guideReversePNG []byte

//go:embed assets/guide_normal.png
var guideNormalPNG []byte

// FlipGuidePNG returns the embedded 3-step visual manual-duplex flip guide PNG
// tailored to the printer's even_order ("reverse" for face-up inkjets, "normal"
// for face-down laser printers).
func FlipGuidePNG(evenOrder string) []byte {
	if evenOrder == config.EvenOrderNormal {
		return guideNormalPNG
	}
	return guideReversePNG
}

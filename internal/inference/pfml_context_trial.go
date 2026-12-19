//go:build pfmlcontext

package inference

import (
	"crypto/sha256"
	"fmt"

	"github.com/sh4869221b/yakuori/internal/prompt"
)

// Only the exact GGUF and PFML template checked in the #145 experiment.
// Keep the experiment unavailable to normal builds and unrelated snapshots.
func plamoContextTrial(info ModelInfo) bool {
	return info.Template.Family == "pfml3-translation-v1" && info.Prompt == prompt.Plamo3Identity() &&
		fmt.Sprintf("%x", info.ModelSHA256) == "70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6" &&
		fmt.Sprintf("%x", sha256.Sum256([]byte(info.Template.Source))) == "ad7eb87b161c6792be070d777a9f9da50c9e57a77e1fa5cca3a24b91b6bdb9e9"
}

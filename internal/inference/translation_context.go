package inference

import "github.com/sh4869221b/yakuori/internal/prompt"

// ResolvedContextPrompt is shared by the CLI, Core and request admission.
// Extraction is a separate ChatML-only operation.
func ResolvedContextPrompt(info ModelInfo) (prompt.Identity, bool) {
	if info.RemoteModel != "" || info.Backend == "openai" {
		return prompt.Identity{}, false
	}
	if info.Template.Family == "chatml" {
		return prompt.ResolvedContextIdentity(info.Prompt)
	}
	if plamoContextTrial(info) {
		return prompt.Plamo3ContextIdentity(), true
	}
	return prompt.Identity{}, false
}

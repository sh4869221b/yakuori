package prompt

// Plamo3Identity identifies raw source text with language metadata and PFML3 glossary records.
func Plamo3Identity() Identity {
	return Identity{SchemaV1, "plamo3-translation",
		"<|plamo:bos|><|plamo:tag|>dataset<|plamo:msg|>translation",
		"<|plamo:tag|>input<|plamo:key|>lang<|plamo:val|>%s<|plamo:msg|>%s<|plamo:tag|>output<|plamo:key|>lang<|plamo:val|>%s<|plamo:msg|>",
		"plamo3-language-codes-v1", "<|plamo:tag|>glossary(<|plamo:index|>%s<|plamo:item|>%s)*"}
}

const Plamo3ContextMarker = "<|plamo:tag|>context<|plamo:msg|>"

// Plamo3ContextIdentity versions the literal reference renderer separately
// from both ordinary PFML translation and ChatML context extraction.
func Plamo3ContextIdentity() Identity {
	id := Plamo3Identity()
	id.Variant = "plamo3-translation-resolved-context-v1"
	id.SystemTemplate += Plamo3ContextMarker + "%s"
	return id
}

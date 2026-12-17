package protocol

import "slices"

type ModelCatalog []ModelInfo

func (c ModelCatalog) Clone() ModelCatalog {
	out := slices.Clone(c)
	for i := range out {
		out[i].SupportedReasoningEffort = slices.Clone(out[i].SupportedReasoningEffort)
	}
	return out
}

func (c ModelCatalog) IDs() []string {
	ids := make([]string, len(c))
	for i, m := range c {
		ids[i] = m.ID
	}
	return ids
}

func (c ModelCatalog) DefaultID() string {
	var first string
	for _, m := range c {
		if m.ID == "" {
			continue
		}
		if m.IsDefault {
			return m.ID
		}
		if first == "" {
			first = m.ID
		}
	}
	return first
}

// Claude's ACP adapter advertises a static catalog.
func ClaudeModels() ModelCatalog {
	const sonnet, opus = "claude-sonnet-4.6", "claude-opus-4.6"
	return ModelCatalog{
		{ID: sonnet, DisplayName: sonnet, IsDefault: true},
		{ID: opus, DisplayName: opus},
	}
}

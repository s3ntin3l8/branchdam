package smartsearch

// Model describes a CLIP model the settings offer by name. Any other name
// the service knows works too ("custom"); these are the ones verified
// against the pinned immich-machine-learning image (see
// internal/immichml/testdata/README.md).
//
// web/src/components/settings/SmartSearchModelField.tsx mirrors this list
// by hand; keep the two in step.
type Model struct {
	Name string
	// Languages is what a query may be written in, as shown to people and
	// assistants.
	Languages string
	// Dimensions is the length of the model's vectors.
	Dimensions int
}

// DefaultModel is config's default smartSearch.model. It stays the
// English-only model so an upgrade never re-indexes a library on its own.
const DefaultModel = "ViT-B-32__openai"

// Models are the curated choices, default first.
var Models = []Model{
	{Name: DefaultModel, Languages: "English only", Dimensions: 512},
	{Name: "XLM-Roberta-Large-Vit-B-16Plus", Languages: "multilingual: German, English and many more", Dimensions: 640},
}

// Languages returns what queries for model may be written in, or "" for a
// model outside the curated list.
func Languages(model string) string {
	for _, m := range Models {
		if m.Name == model {
			return m.Languages
		}
	}
	return ""
}

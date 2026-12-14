package sup3

import "slices"

// These are verified unified contracts, not every model discovered in upstream
// documentation. Floating aliases such as latest cannot promise a fixed quote.
// Sources: docs.meshy.ai/en/api/pricing and /en/api/multi-image-to-3d;
// developers.tripo3d.ai/en/docs/models-and-versions.md (checked 2026-12-14).
type modelProfile struct {
	id                string
	operations        []string
	generationCredits float64
	ultraGeometry     bool
	maxFaces          int
}

var generationOperations = []string{"text_to_3d", "image_to_3d", "multi_image_to_3d"}

var providerModels = map[string][]modelProfile{
	"meshy": {
		{id: "meshy-7", operations: []string{"retexture"}},
		{id: "meshy-7.5", operations: generationOperations, generationCredits: 20, ultraGeometry: true},
		{id: "meshy-7.1", operations: generationOperations, generationCredits: 20, ultraGeometry: true},
		{id: "meshy-6", operations: []string{"text_to_3d", "image_to_3d", "multi_image_to_3d", "retexture"}, generationCredits: 20},
		{id: "meshy-6-lite", operations: []string{"text_to_3d", "image_to_3d", "multi_image_to_3d", "retexture"}, generationCredits: 5},
		{id: "meshy-t2", operations: []string{"text_to_3d", "image_to_3d"}, generationCredits: 5},
	},
	"tripo": {
		{id: "v3.1-20260211", operations: generationOperations, maxFaces: 1500000},
		{id: "v3.0-20250812", operations: generationOperations, maxFaces: 1000000},
		{id: "v3.5-20260815", operations: []string{"retexture"}},
		{id: "v1.0-20240301", operations: []string{"rig"}},
		{id: "v2.5-20260210", operations: []string{"rig"}},
	},
}

func findModel(provider, operation, id string) (modelProfile, bool) {
	for _, model := range providerModels[provider] {
		if model.id == id && slices.Contains(model.operations, operation) {
			return model, true
		}
	}
	return modelProfile{}, false
}

func modelsForOperation(provider, operation string) []string {
	models := []string{}
	for _, model := range providerModels[provider] {
		if slices.Contains(model.operations, operation) {
			models = append(models, model.id)
		}
	}
	return models
}

func modelsByOperation(provider string) map[string][]string {
	models := map[string][]string{}
	for _, operation := range []string{"text_to_3d", "image_to_3d", "multi_image_to_3d", "retexture", "rig", "animate"} {
		models[operation] = modelsForOperation(provider, operation)
	}
	return models
}

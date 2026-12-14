package sup3

import (
	"slices"
	"testing"
)

func TestAdvertisedGenerationModelsHaveExecutableQuotes(t *testing.T) {
	for _, provider := range []string{"meshy", "tripo"} {
		p := NewProvider(provider, "test")
		capability := p.Capability()
		if slices.Contains(capability.Models, "v2.5-20250123") || slices.Contains(capability.Models, "latest") {
			t.Fatalf("unverified generation version advertised: %+v", capability.Models)
		}
		for _, operation := range generationOperations {
			for _, model := range capability.ModelsByOperation[operation] {
				t.Run(provider+"/"+operation+"/"+model, func(t *testing.T) {
					r := Request{Operation: operation, Model: model, Inputs: Inputs{Prompt: "crate"}}
					if operation != "text_to_3d" {
						r.Inputs = Inputs{Images: []string{"https://example.com/front.png"}}
						if operation == "multi_image_to_3d" {
							r.Inputs.Images = append(r.Inputs.Images, "https://example.com/left.png")
							if provider == "tripo" {
								r.Inputs.Images = append(r.Inputs.Images, "", "")
							}
						}
					}
					q, err := p.Prepare(&r)
					if err != nil || q.Credits <= 0 {
						t.Fatalf("advertised model cannot quote a normal request: %+v, %v", q, err)
					}
				})
			}
		}
	}
}

func TestRetiredTripoModelRejectedForEveryNewGeneration(t *testing.T) {
	for _, operation := range generationOperations {
		r := Request{Operation: operation, Model: "v2.5-20250123", Inputs: Inputs{Prompt: "crate"}}
		if operation != "text_to_3d" {
			r.Inputs = Inputs{Images: []string{"https://example.com/front.png"}}
			if operation == "multi_image_to_3d" {
				r.Inputs.Images = append(r.Inputs.Images, "https://example.com/left.png", "", "")
			}
		}
		if _, err := NewProvider("tripo", "test").Prepare(&r); err == nil {
			t.Fatalf("retired model accepted for %s", operation)
		}
	}
}

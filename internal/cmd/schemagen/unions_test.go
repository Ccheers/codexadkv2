package main

import "testing"

// Wire tags that differ only by punctuation can collapse to the same Go
// identifier; the generator must keep constants, fields, and payloads distinct.
func TestUniqueVariantGoNamesSplitsCollisions(t *testing.T) {
	variants := []unionVariant{
		{Tag: "openai/form", GoName: "OpenaiForm", Inline: true, Payload: "Old"},
		{Tag: "openaiForm", GoName: "OpenaiForm", Inline: true, Payload: "Old"},
	}
	uniqueVariantGoNames("Elicitation", variants)

	if variants[0].GoName != "OpenaiForm" || variants[0].Payload != "ElicitationOpenaiFormPayload" {
		t.Fatalf("first variant = %+v", variants[0])
	}
	if variants[1].GoName != "OpenaiForm2" || variants[1].Payload != "ElicitationOpenaiForm2Payload" {
		t.Fatalf("second variant = %+v", variants[1])
	}
}

// An internally tagged variant can carry an untagged union of alternatives.
// The image input shape is {type, anyOf: [{url}, {fileId}], detail}; flattening
// is required or the generated payload loses the image reference entirely.
func TestMergeVariantAlternativesFlattensProperties(t *testing.T) {
	v := &Schema{
		Properties: map[string]*Schema{
			"type":   {Type: []byte(`"string"`)},
			"detail": {Type: []byte(`"string"`)},
		},
		AnyOf: []*Schema{
			{Properties: map[string]*Schema{"url": {Type: []byte(`"string"`)}}},
			{Properties: map[string]*Schema{"fileId": {Type: []byte(`"string"`)}}},
		},
	}
	merged := mergeVariantAlternatives(v)
	if len(merged.AnyOf) != 0 {
		t.Fatalf("AnyOf not cleared: %+v", merged.AnyOf)
	}
	for _, name := range []string{"type", "detail", "url", "fileId"} {
		if merged.Properties[name] == nil {
			t.Fatalf("merged properties missing %q: %+v", name, merged.Properties)
		}
	}
	if v.Properties["url"] != nil {
		t.Fatal("merge mutated the input schema")
	}
}

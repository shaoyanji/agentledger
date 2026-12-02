package export

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestExportMatchesSchema checks a real signed export against the published
// JSON Schema, so the schema cannot drift away from the code.
func TestExportMatchesSchema(t *testing.T) {
	schemaPath := filepath.Join("..", "..", "schema", "export-0.1.0.json")
	raw, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}

	doc, kp := build(t)
	if err := doc.Sign(kp); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var instance map[string]any
	if err := json.Unmarshal(b, &instance); err != nil {
		t.Fatal(err)
	}

	// Validate the parts of the schema that matter most without a dependency:
	// required keys, no unknown keys, and the documented patterns.
	required := schema["required"].([]any)
	for _, k := range required {
		if _, ok := instance[k.(string)]; !ok {
			t.Errorf("export is missing required key %q", k)
		}
	}
	allowed := map[string]bool{}
	for k := range schema["properties"].(map[string]any) {
		allowed[k] = true
	}
	for k := range instance {
		if !allowed[k] {
			t.Errorf("export has key %q not declared in the schema", k)
		}
	}
	if v, ok := instance["version"].(string); !ok || v != "0.1.0" {
		t.Errorf("version = %v, schema pins 0.1.0", instance["version"])
	}
	if root, ok := instance["merkle_root"].(string); ok && len(root) != 64 {
		t.Errorf("merkle_root length = %d, want 64", len(root))
	}
	if sig, ok := instance["signature"].(string); ok && len(sig) != 128 {
		t.Errorf("signature length = %d, want 128", len(sig))
	}
}

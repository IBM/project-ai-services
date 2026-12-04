package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func TestArchitectureAboutOrderPreservation(t *testing.T) {
	// Sample YAML with ordered about field
	yamlData := `
id: test-arch
name: Test Architecture
description: Test
version: 1.0.0
type: architecture
certified_by: IBM
runtimes:
  - podman
services:
  - id: test-service
about:
  - title: "First Section"
    sections:
      - title: "First Item"
        value: "Value 1"
      - title: "Second Item"
        value: "Value 2"
  - title: "Second Section"
    sections:
      - title: "Third Item"
        value: "Value 3"
`

	var arch Architecture
	err := yaml.Unmarshal([]byte(yamlData), &arch)
	if err != nil {
		t.Fatalf("Failed to unmarshal YAML: %v", err)
	}

	// Marshal to JSON
	jsonData, err := json.Marshal(arch)
	if err != nil {
		t.Fatalf("Failed to marshal to JSON: %v", err)
	}

	jsonStr := string(jsonData)
	t.Logf("JSON output: %s", jsonStr)

	// Verify that "First Section" appears before "Second Section"
	firstSectionPos := findSubstring(jsonStr, "First Section")
	secondSectionPos := findSubstring(jsonStr, "Second Section")

	if firstSectionPos == -1 || secondSectionPos == -1 {
		t.Fatal("Expected sections not found in JSON output")
	}

	if firstSectionPos >= secondSectionPos {
		t.Errorf("Order not preserved: 'First Section' at position %d, 'Second Section' at position %d",
			firstSectionPos, secondSectionPos)
	}

	// Verify that "First Item" appears before "Second Item"
	firstItemPos := findSubstring(jsonStr, "First Item")
	secondItemPos := findSubstring(jsonStr, "Second Item")

	if firstItemPos == -1 || secondItemPos == -1 {
		t.Fatal("Expected items not found in JSON output")
	}

	if firstItemPos >= secondItemPos {
		t.Errorf("Order not preserved: 'First Item' at position %d, 'Second Item' at position %d",
			firstItemPos, secondItemPos)
	}
}

func TestServiceAboutOrderPreservation(t *testing.T) {
	// Sample YAML with ordered about field
	yamlData := `
id: test-service
name: Test Service
description: Test
type: service
certified_by: IBM
architectures:
  - test-arch
about:
  - title: "Service details"
    sections:
      - title: "Version"
        value: "1.0.0"
      - title: "Model"
        value: "test-model"
  - title: "Inputs and outputs"
    sections:
      - title: "Inputs"
        values:
          - "Input 1"
          - "Input 2"
`

	var svc Service
	err := yaml.Unmarshal([]byte(yamlData), &svc)
	if err != nil {
		t.Fatalf("Failed to unmarshal YAML: %v", err)
	}

	// Marshal to JSON
	jsonData, err := json.Marshal(svc)
	if err != nil {
		t.Fatalf("Failed to marshal to JSON: %v", err)
	}

	jsonStr := string(jsonData)
	t.Logf("JSON output: %s", jsonStr)

	// Verify that "Service details" appears before "Inputs and outputs"
	serviceDetailsPos := findSubstring(jsonStr, "Service details")
	inputsOutputsPos := findSubstring(jsonStr, "Inputs and outputs")

	if serviceDetailsPos == -1 || inputsOutputsPos == -1 {
		t.Fatal("Expected sections not found in JSON output")
	}

	if serviceDetailsPos >= inputsOutputsPos {
		t.Errorf("Order not preserved: 'Service details' at position %d, 'Inputs and outputs' at position %d",
			serviceDetailsPos, inputsOutputsPos)
	}

	// Verify that "Version" appears before "Model"
	versionPos := findSubstring(jsonStr, "Version")
	modelPos := findSubstring(jsonStr, "Model")

	if versionPos == -1 || modelPos == -1 {
		t.Fatal("Expected items not found in JSON output")
	}

	if versionPos >= modelPos {
		t.Errorf("Order not preserved: 'Version' at position %d, 'Model' at position %d",
			versionPos, modelPos)
	}
}

func TestServiceDatasourceSettings(t *testing.T) {
	yamlWithDatasource := `
id: digitize
name: Digitize Service
type: service
datasource:
  required: true
  supported_providers:
    - object_storage
    - file_system
`
	var svc Service
	err := yaml.Unmarshal([]byte(yamlWithDatasource), &svc)
	if err != nil {
		t.Fatalf("Failed to unmarshal YAML with datasource: %v", err)
	}

	if !svc.AcceptsDatasource {
		t.Errorf("Expected AcceptsDatasource to be true")
	}
	if svc.Datasource == nil {
		t.Fatalf("Expected Datasource to be non-nil")
	}
	if !svc.Datasource.Required {
		t.Errorf("Expected Required to be true")
	}
	if len(svc.Datasource.SupportedProviders) != 2 ||
		svc.Datasource.SupportedProviders[0] != "object_storage" ||
		svc.Datasource.SupportedProviders[1] != "file_system" {
		t.Errorf("Unexpected SupportedProviders: %v", svc.Datasource.SupportedProviders)
	}
	if svc.Datasource.IncludeServiceSettings {
		t.Errorf("Expected IncludeServiceSettings to default to false")
	}

	yamlWithServiceSettings := `
id: forecast
name: Forecast
type: service
datasource:
  required: true
  include_service_settings: true
`
	var forecastSvc Service
	if err := yaml.Unmarshal([]byte(yamlWithServiceSettings), &forecastSvc); err != nil {
		t.Fatalf("Failed to unmarshal YAML with include_service_settings: %v", err)
	}

	if forecastSvc.Datasource == nil || !forecastSvc.Datasource.IncludeServiceSettings {
		t.Errorf("Expected IncludeServiceSettings to be true")
	}
	if forecastSvc.Datasource.UI != nil {
		t.Errorf("Expected UI to default to nil")
	}

	yamlWithUI := `
id: forecast
name: Forecast
type: service
datasource:
  ui:
    texts:
      source_card_title: "Train model"
      details_tab_label: "Forecast model"
    columns:
      - key: status
        label: "Status"
      - key: service_details.table
        label: "Table"
`
	var uiSvc Service
	if err := yaml.Unmarshal([]byte(yamlWithUI), &uiSvc); err != nil {
		t.Fatalf("Failed to unmarshal YAML with datasource ui: %v", err)
	}

	ui := uiSvc.Datasource.UI
	if ui == nil || len(ui.Texts) != 2 || ui.Texts["source_card_title"] != "Train model" || ui.Texts["details_tab_label"] != "Forecast model" {
		t.Errorf("Unexpected datasource ui texts: %+v", ui)
	}
	if len(ui.Columns) != 2 || ui.Columns[0] != (DatasourceUIColumn{Key: "status", Label: "Status"}) ||
		ui.Columns[1] != (DatasourceUIColumn{Key: "service_details.table", Label: "Table"}) {
		t.Errorf("Unexpected datasource ui columns: %+v", ui.Columns)
	}
	if got := uiSvc.Datasource.ResolveDefaults().UI; got == nil || len(got.Texts) != 2 || len(got.Columns) != 2 {
		t.Errorf("Expected ResolveDefaults to preserve UI, got %+v", got)
	}

	yamlWithoutDatasource := `
id: chat
name: Chat Service
type: service
`
	var chatSvc Service
	err = yaml.Unmarshal([]byte(yamlWithoutDatasource), &chatSvc)
	if err != nil {
		t.Fatalf("Failed to unmarshal YAML without datasource: %v", err)
	}

	if chatSvc.AcceptsDatasource {
		t.Errorf("Expected AcceptsDatasource to be false")
	}
	if chatSvc.Datasource != nil {
		t.Errorf("Expected Datasource to be nil")
	}
}

func TestComponentTypeUnmarshalYAML(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    ComponentType
		wantErr bool
	}{
		{"scalar id", `llm`, ComponentType{ID: "llm"}, false},
		{"block form", "id: llm\nname: Large Language Model\nshort_name: LLM\n", ComponentType{ID: "llm", Name: "Large Language Model", ShortName: "LLM"}, false},
		{"block with only id", "id: embedding\n", ComponentType{ID: "embedding"}, false},
		{"invalid node kind", "- a\n- b\n", ComponentType{}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got ComponentType
			err := yaml.Unmarshal([]byte(tt.in), &got)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestComponentUnmarshalYAML(t *testing.T) {
	t.Run("block component_type populates id, name and short name", func(t *testing.T) {
		in := `
id: vllm-cpu
name: vLLM CPU
description: d
type: component
default: true
category: models
component_type:
  id: llm
  name: "Large language model (LLM)"
  short_name: "LLM"
litellm:
  provider: hosted_vllm
  model_mode: chat
  api_base_path: /v1
`
		var c Component
		if err := yaml.Unmarshal([]byte(in), &c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if c.ID != "vllm-cpu" || c.Name != "vLLM CPU" || c.Type != "component" || !c.Default || c.Category != "models" {
			t.Errorf("plain fields not decoded: %+v", c)
		}
		if c.ComponentType != (ComponentType{ID: "llm", Name: "Large language model (LLM)", ShortName: "LLM"}) {
			t.Errorf("component type fields wrong: %+v", c)
		}
		if c.LiteLLM == nil || c.LiteLLM.Provider != "hosted_vllm" || c.LiteLLM.ModelMode != "chat" {
			t.Errorf("litellm not decoded: %+v", c.LiteLLM)
		}
	})

	t.Run("scalar component_type (bundle form) sets only the id", func(t *testing.T) {
		var c Component
		if err := yaml.Unmarshal([]byte("id: x\ncomponent_type: llm\n"), &c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if c.ID != "x" || c.ComponentType != (ComponentType{ID: "llm"}) {
			t.Errorf("got %+v", c)
		}
	})

	t.Run("missing component_type leaves fields empty", func(t *testing.T) {
		var c Component
		if err := yaml.Unmarshal([]byte("id: x\n"), &c); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if c.ComponentType != (ComponentType{}) {
			t.Errorf("got %+v", c)
		}
	})
}

// Helper function to find substring position
func findSubstring(s, substr string) int {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

// Made with Bob

func TestService_RecommendedProfile(t *testing.T) {
	var svc Service

	require.NoError(t, yaml.Unmarshal([]byte(`
id: extract
models:
  - componentType: llm
    providers:
      - id: vllm-spyre
        recommendations:
          - model: ibm/primary
            profile: compact-4k
          - model: ibm/other
            profile: balanced
      - id: watsonx
        recommendations:
          - model: ibm/remote
`), &svc))

	tests := []struct {
		name                           string
		componentType, provider, model string
		want                           string
	}{
		{"primary entry", "llm", "vllm-spyre", "ibm/primary", "compact-4k"},
		{"per-model override", "llm", "vllm-spyre", "ibm/other", "balanced"},
		{"model without a recommendation", "llm", "vllm-spyre", "ibm/unlisted", ""},
		{"other provider", "llm", "vllm-cpu", "ibm/primary", ""},
		{"other component type", "embedding", "vllm-spyre", "ibm/primary", ""},
		{"remote entry has no profile", "llm", "watsonx", "ibm/remote", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, svc.RecommendedProfile(tt.componentType, tt.provider, tt.model))
		})
	}

	t.Run("a service without models recommends nothing", func(t *testing.T) {
		assert.Empty(t, (&Service{}).RecommendedProfile("llm", "vllm-spyre", "ibm/primary"))
	})
}

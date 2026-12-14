package appcreate

import (
	"context"
	"testing"

	catalogTypes "github.com/project-ai-services/ai-services/internal/pkg/catalog/types"
)

func TestExtractProviderParams_FalseSkipsProvider(t *testing.T) {
	allParams := map[string]string{
		"llm.vllm-cpu": "false",
	}
	providerParams := make(map[string]map[string]string)

	extractProviderParams("llm.", allParams, providerParams, make(map[string]bool))

	if _, exists := providerParams["vllm-cpu"]; exists {
		t.Error("expected vllm-cpu to be skipped when value is 'false'")
	}
}

func TestExtractProviderParams_TrueSelectsProvider(t *testing.T) {
	allParams := map[string]string{
		"llm.vllm-cpu": "true",
	}
	providerParams := make(map[string]map[string]string)

	extractProviderParams("llm.", allParams, providerParams, make(map[string]bool))

	if _, exists := providerParams["vllm-cpu"]; !exists {
		t.Error("expected vllm-cpu to be selected when value is 'true'")
	}
}

func TestExtractProviderParams_FalseCaseInsensitive(t *testing.T) {
	allParams := map[string]string{
		"llm.vllm-cpu": "False",
	}
	providerParams := make(map[string]map[string]string)

	extractProviderParams("llm.", allParams, providerParams, make(map[string]bool))

	if _, exists := providerParams["vllm-cpu"]; exists {
		t.Error("expected vllm-cpu to be skipped when value is 'False' (case insensitive)")
	}
}

func TestExtractProviderParams_TrueCaseInsensitive(t *testing.T) {
	allParams := map[string]string{
		"llm.vllm-cpu": "True",
	}
	providerParams := make(map[string]map[string]string)

	extractProviderParams("llm.", allParams, providerParams, make(map[string]bool))

	if _, exists := providerParams["vllm-cpu"]; !exists {
		t.Error("expected vllm-cpu to be selected when value is 'True' (case insensitive)")
	}
}

func TestExtractProviderParams_InvalidValueTreatedAsFalse(t *testing.T) {
	testCases := []struct {
		name  string
		value string
	}{
		{"empty string", ""},
		{"arbitrary string", "yes"},
		{"numeric", "1"},
		{"typo", "tru"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			allParams := map[string]string{
				"llm.vllm-cpu": tc.value,
			}
			providerParams := make(map[string]map[string]string)

			extractProviderParams("llm.", allParams, providerParams, make(map[string]bool))

			if _, exists := providerParams["vllm-cpu"]; exists {
				t.Errorf("expected vllm-cpu to be skipped for invalid value '%s' (treated as false)", tc.value)
			}
		})
	}
}

func TestExtractProviderParams_NestedParamNotAffectedByFalse(t *testing.T) {
	// A nested param like llm.vllm-cpu.model=false should still be treated as a param value.
	allParams := map[string]string{
		"llm.vllm-cpu.model": "false",
	}
	providerParams := make(map[string]map[string]string)

	extractProviderParams("llm.", allParams, providerParams, make(map[string]bool))

	if _, exists := providerParams["vllm-cpu"]; !exists {
		t.Fatal("expected vllm-cpu to exist with nested param")
	}

	if providerParams["vllm-cpu"]["model"] != "false" {
		t.Errorf("expected model param to be 'false', got '%s'", providerParams["vllm-cpu"]["model"])
	}
}

func TestExtractProviderParams_AllFalseResultsInEmpty(t *testing.T) {
	allParams := map[string]string{
		"llm.vllm-cpu":   "false",
		"llm.vllm-spyre": "false",
	}
	providerParams := make(map[string]map[string]string)

	extractProviderParams("llm.", allParams, providerParams, make(map[string]bool))

	if len(providerParams) != 0 {
		t.Errorf("expected empty providerParams when all providers are false, got %v", providerParams)
	}
}

func TestExtractComponentParamsForService_OneTrueOneFalse(t *testing.T) {
	// vllm-spyre=false alongside vllm-cpu=true — no warning, vllm-cpu selected.
	allParams := map[string]string{
		"llm.vllm-spyre": "false",
		"llm.vllm-cpu":   "true",
	}

	providerParams := extractComponentParamsForService("chat", "llm", allParams)

	if _, exists := providerParams["vllm-spyre"]; exists {
		t.Error("expected vllm-spyre to be skipped")
	}

	if _, exists := providerParams["vllm-cpu"]; !exists {
		t.Error("expected vllm-cpu to be selected")
	}
}

func TestExtractComponentParamsForService_OnlyFalse_DefaultApplies(t *testing.T) {
	// vllm-spyre=false with no other provider selected — warning logged, providerParams empty so default kicks in.
	allParams := map[string]string{
		"llm.vllm-spyre": "false",
	}

	providerParams := extractComponentParamsForService("chat", "llm", allParams)

	if len(providerParams) != 0 {
		t.Errorf("expected empty providerParams so default is used, got %v", providerParams)
	}
}

func TestSelectProviderFromDeployOptions_UserSelection(t *testing.T) {
	compDeployOpt := catalogTypes.DeployOptionsComponent{
		Type: "llm",
		Providers: []catalogTypes.DeployOptionsProvider{
			{ID: "vllm-cpu"},
			{ID: "vllm-spyre"},
		},
	}
	providerParams := map[string]map[string]string{
		"vllm-cpu": {},
	}

	providerID, params, err := selectProviderFromDeployOptions(compDeployOpt, providerParams)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if providerID != "vllm-cpu" {
		t.Errorf("expected 'vllm-cpu', got '%s'", providerID)
	}

	if params == nil {
		t.Error("expected non-nil params")
	}
}

func TestSelectProviderFromDeployOptions_MultipleSelections_ReturnsError(t *testing.T) {
	compDeployOpt := catalogTypes.DeployOptionsComponent{
		Type: "llm",
		Providers: []catalogTypes.DeployOptionsProvider{
			{ID: "vllm-cpu"},
			{ID: "vllm-spyre"},
		},
	}
	providerParams := map[string]map[string]string{
		"vllm-cpu":   {},
		"vllm-spyre": {},
	}

	_, _, err := selectProviderFromDeployOptions(compDeployOpt, providerParams)
	if err == nil {
		t.Fatal("expected error when multiple providers selected, got nil")
	}
}

func TestSelectProviderFromDeployOptions_NoUserSelection_FallsBackToDefault(t *testing.T) {
	compDeployOpt := catalogTypes.DeployOptionsComponent{
		Type: "embedding",
		Providers: []catalogTypes.DeployOptionsProvider{
			{ID: "vllm-cpu"},
			{ID: "tei", Default: true},
		},
	}
	// No user selection — should pick the default-marked provider.
	providerParams := map[string]map[string]string{}

	providerID, _, err := selectProviderFromDeployOptions(compDeployOpt, providerParams)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if providerID != "tei" {
		t.Errorf("expected 'tei' as default provider, got '%s'", providerID)
	}
}

func TestSelectProviderFromDeployOptions_NoUserSelectionNoDefault_PrefersSpyre(t *testing.T) {
	compDeployOpt := catalogTypes.DeployOptionsComponent{
		Type: "llm",
		Providers: []catalogTypes.DeployOptionsProvider{
			{ID: "vllm-cpu"},
			{ID: "vllm-spyre"},
		},
	}
	providerParams := map[string]map[string]string{}

	providerID, _, err := selectProviderFromDeployOptions(compDeployOpt, providerParams)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if providerID != "vllm-spyre" {
		t.Errorf("expected 'vllm-spyre' to be preferred, got '%s'", providerID)
	}
}

func TestSelectProviderFromDeployOptions_NoUserSelectionNoDefaultNoSpyre_FallsBackToFirst(t *testing.T) {
	compDeployOpt := catalogTypes.DeployOptionsComponent{
		Type: "embedding",
		Providers: []catalogTypes.DeployOptionsProvider{
			{ID: "tei"},
			{ID: "bge"},
		},
	}
	providerParams := map[string]map[string]string{}

	providerID, _, err := selectProviderFromDeployOptions(compDeployOpt, providerParams)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if providerID != "tei" {
		t.Errorf("expected 'tei' as first provider, got '%s'", providerID)
	}
}

func TestSelectProviderFromDeployOptions_UnknownProviderFallsBackToDefault(t *testing.T) {
	compDeployOpt := catalogTypes.DeployOptionsComponent{
		Type: "llm",
		Providers: []catalogTypes.DeployOptionsProvider{
			{ID: "vllm-cpu"},
			{ID: "tei", Default: true},
		},
	}
	// User specified a provider not in deploy options — should fall back to default.
	providerParams := map[string]map[string]string{
		"watsonx": {"model": "ibm/granite"},
	}

	providerID, _, err := selectProviderFromDeployOptions(compDeployOpt, providerParams)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if providerID != "tei" {
		t.Errorf("expected 'tei' as default provider for unknown selection, got '%s'", providerID)
	}
}

func TestCoerceParamsBySchema(t *testing.T) {
	schema := map[string]any{
		"properties": map[string]any{
			"port":  map[string]any{"type": "integer"},
			"ratio": map[string]any{"type": "number"},
			"name":  map[string]any{"type": "string"},
			"license": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"acceptTerms": map[string]any{"type": "boolean"},
				},
			},
		},
	}
	params := map[string]any{
		"port":    "8443",
		"ratio":   "0.5",
		"name":    "true",
		"unknown": "7",
		"license": map[string]any{"acceptTerms": "True"},
	}

	coerceParamsBySchema(params, schema)

	if got, want := params["port"], int64(8443); got != want {
		t.Errorf("port = %#v, want %#v", got, want)
	}

	if got, want := params["ratio"], 0.5; got != want {
		t.Errorf("ratio = %#v, want %#v", got, want)
	}

	if got, want := params["name"], "true"; got != want {
		t.Errorf("a string property must stay a string: name = %#v, want %#v", got, want)
	}

	if got, want := params["unknown"], "7"; got != want {
		t.Errorf("a key outside the schema must stay as given: unknown = %#v, want %#v", got, want)
	}

	if got, want := params["license"].(map[string]any)["acceptTerms"], true; got != want {
		t.Errorf("license.acceptTerms = %#v, want %#v", got, want)
	}
}

func TestCoerceParamsBySchema_UnparsableStaysString(t *testing.T) {
	schema := map[string]any{
		"properties": map[string]any{
			"port": map[string]any{"type": "integer"},
			"flag": map[string]any{"type": "boolean"},
		},
	}
	params := map[string]any{"port": "eighty", "flag": "yes please"}

	coerceParamsBySchema(params, schema)

	if params["port"] != "eighty" || params["flag"] != "yes please" {
		t.Errorf("unparsable values must be left for the server to report, got %#v", params)
	}
}

// schemaFetcher serves one component provider schema; the other fetches are not used by withSchemaDefaults.
type schemaFetcher struct {
	DeployOptionsFetcher
	schema map[string]any
}

func (f schemaFetcher) GetComponentProviderParams(_ context.Context, _, _, _ string) (map[string]any, error) {
	return f.schema, nil
}

func TestWithSchemaDefaults_TypesUserParams(t *testing.T) {
	b := NewBuilder(schemaFetcher{schema: map[string]any{
		"properties": map[string]any{
			"replicas": map[string]any{"type": "integer", "default": float64(1)},
			"tls":      map[string]any{"type": "boolean", "default": false},
		},
	}}, nil, Options{})

	got, err := b.withSchemaDefaults(context.Background(), "vector_store", "opensearch", map[string]string{"replicas": "3", "tls": "true"})
	if err != nil {
		t.Fatalf("withSchemaDefaults() error = %v", err)
	}

	if want := int64(3); got["replicas"] != want {
		t.Errorf("replicas = %#v, want %#v", got["replicas"], want)
	}

	if want := true; got["tls"] != want {
		t.Errorf("tls = %#v, want %#v", got["tls"], want)
	}
}

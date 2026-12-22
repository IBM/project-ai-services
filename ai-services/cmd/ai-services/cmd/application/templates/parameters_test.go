package templates

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCleanDescription(t *testing.T) {
	tests := []struct {
		name  string
		input any
		want  string
	}{
		{
			name:  "nil input",
			input: nil,
			want:  "",
		},
		{
			name:  "empty string",
			input: "",
			want:  "",
		},
		{
			name:  "plain description unchanged",
			input: "API key for accessing watsonx",
			want:  "API key for accessing watsonx",
		},
		{
			name:  "newlines collapsed to spaces",
			input: "First line\n\nSecond line",
			want:  "First line Second line",
		},
		{
			name:  "markdown bold stripped",
			input: "**Model strengths**: Improved instruction following",
			want:  "Model strengths: Improved instruction following",
		},
		{
			name:  "markdown inline link kept as-is",
			input: "Find your ID on the site\n\n[Open project](https://dataplatform.cloud.ibm.com/projects/?context=wx)",
			want:  "Find your ID on the site [Open project](https://dataplatform.cloud.ibm.com/projects/?context=wx)",
		},
		{
			name: "real watsonxProjectId description",
			input: "Find your ID on the watsonx cloud site when you create a project.\n\n" +
				"[Open project](https://dataplatform.cloud.ibm.com/projects/?context=wx)",
			want: "Find your ID on the watsonx cloud site when you create a project. [Open project](https://dataplatform.cloud.ibm.com/projects/?context=wx)",
		},
		{
			name: "real vllm model description",
			input: "An 8b-parameter instruction-tuned LLM used for natural language understanding and generation tasks.\n\n" +
				"**Model strengths**: Reliable instruction-following, natural conversation, strong reasoning.\n\n" +
				"**Supported Languages**: English (primary), Spanish, French.",
			want: "An 8b-parameter instruction-tuned LLM used for natural language understanding and generation tasks. " +
				"Model strengths: Reliable instruction-following, natural conversation, strong reasoning. " +
				"Supported Languages: English (primary), Spanish, French.",
		},
		{
			name:  "non-string input returns empty",
			input: 42,
			want:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cleanDescription(tt.input)
			if got != tt.want {
				t.Errorf("cleanDescription(%q)\n got:  %q\n want: %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestDisplaySchemaParameters(t *testing.T) {
	t.Run("nil schema returns 0", func(t *testing.T) {
		assert.Equal(t, 0, displaySchemaParameters(nil, "test"))
	})

	t.Run("empty properties returns 0", func(t *testing.T) {
		schema := map[string]any{"properties": map[string]any{}}
		assert.Equal(t, 0, displaySchemaParameters(schema, "test"))
	})

	t.Run("schema with properties returns count", func(t *testing.T) {
		schema := map[string]any{
			"properties": map[string]any{
				"timeout": map[string]any{
					"type":        "integer",
					"description": "Request timeout in seconds",
					"default":     30,
				},
				"apiKey": map[string]any{
					"type":        "string",
					"description": "API key",
				},
			},
		}
		assert.Equal(t, 2, displaySchemaParameters(schema, "test"))
	})

	t.Run("ui-only properties are skipped from count", func(t *testing.T) {
		schema := map[string]any{
			"properties": map[string]any{
				"uiField": map[string]any{
					"type":        "string",
					"x-ui-only":   true,
					"description": "UI only field",
				},
			},
		}
		assert.Equal(t, 0, displaySchemaParameters(schema, "test"))
	})
}

package utils

import (
	"bytes"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8syaml "sigs.k8s.io/yaml"
)

func TestQuote_ValueReadsBackUnchanged(t *testing.T) {
	tmpl := template.Must(template.New("t").Funcs(TemplateFuncs()).Parse("value: {{ .V | quote }}\nnext: kept\n"))

	for name, in := range map[string]string{
		"plain":               "hello world",
		"double quote":        `say "hi"`,
		"newline":             "line one\nline two",
		"key value":           "a: b",
		"comment":             "x # y",
		"leading dash":        "- item",
		"backslash":           `C:\path\n`,
		"quote and list item": "hello world\"\n        - name: EXTRA\n          value: \"yes",
		"html chars":          "<a href=\"x\">&</a>",
		"unicode":             "häll\u00f6 \u65e5\u672c",
		"empty":               "",
		"only whitespace":     "  ",
		"flow collection":     "{ a: [1, 2] }",
		"tab and CRLF":        "a\tb\r\nc",
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tmpl.Execute(&buf, map[string]any{"V": in}))

			var doc map[string]string
			require.NoError(t, k8syaml.Unmarshal(buf.Bytes(), &doc), buf.String())

			assert.Equal(t, in, doc["value"])
			assert.Equal(t, "kept", doc["next"])
			assert.Len(t, doc, 2, "the document should hold only the two declared keys")
		})
	}
}

func TestQuote_NonStringValues(t *testing.T) {
	got, err := quote(nil)
	require.NoError(t, err)
	assert.Equal(t, `""`, got)

	got, err = quote(8080)
	require.NoError(t, err)
	assert.Equal(t, `"8080"`, got)
}

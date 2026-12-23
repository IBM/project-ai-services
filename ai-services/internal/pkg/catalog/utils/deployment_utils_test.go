package utils

import "testing"

func TestServiceEndpointURL(t *testing.T) {
	if got := ServiceEndpointURL("mcp", "https://a.example.com"); got != "https://a.example.com/mcp" {
		t.Errorf("mcp: got %q", got)
	}

	for _, typ := range []string{"api", "ui", "internal"} {
		if got := ServiceEndpointURL(typ, "https://a.example.com"); got != "https://a.example.com" {
			t.Errorf("%s: got %q", typ, got)
		}
	}
}

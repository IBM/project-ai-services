package utils

import (
	"fmt"
	"strings"
	"testing"
)

// The table must print every row, not just the bubbles default viewport of 20 lines.
func TestPrinterRenderPrintsAllRows(t *testing.T) {
	const rows = 50

	p := NewTableWriter()
	p.SetHeaders("APPLICATION NAME", "POD NAME")

	for i := range rows {
		p.AppendRow(fmt.Sprintf("app-%d", i), fmt.Sprintf("pod-%d", i))
	}

	out := p.render()

	for i := range rows {
		if !strings.Contains(out, fmt.Sprintf("pod-%d ", i)) {
			t.Fatalf("row pod-%d missing from output:\n%s", i, out)
		}
	}
}

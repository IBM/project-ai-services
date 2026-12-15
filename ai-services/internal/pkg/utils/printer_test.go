package utils

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The table must print every row, not just the bubbles default viewport of 20 lines.
func TestPrinterRender_PrintsAllRows(t *testing.T) {
	for _, rows := range []int{0, 3, 20, 50} {
		t.Run(fmt.Sprintf("%d rows", rows), func(t *testing.T) {
			p := NewTableWriter()
			p.SetHeaders("APPLICATION NAME", "POD NAME")

			for i := range rows {
				p.AppendRow(fmt.Sprintf("app-%d", i), fmt.Sprintf("pod-%d", i))
			}

			out := p.render()

			assert.Contains(t, out, "POD NAME")

			for i := range rows {
				assert.Contains(t, out, fmt.Sprintf("pod-%d ", i))
			}

			assert.Equal(t, rows, strings.Count(out, "pod-"))
		})
	}
}

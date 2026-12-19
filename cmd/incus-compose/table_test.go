package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderTable(t *testing.T) {
	t.Parallel()

	header := []string{"KIND", "NAME"}
	data := [][]string{
		{"container", "web-1"},
		{"container", "web-2"},
		{"network", "app-default"},
	}

	render := func(t *testing.T, format string, noColor bool) string {
		t.Helper()

		var buf bytes.Buffer
		err := renderTable(&buf, format, header, data, noColor)
		require.NoError(t, err)

		return buf.String()
	}

	t.Run("table merges a run of equal leading cells", func(t *testing.T) {
		t.Parallel()

		out := render(t, "table", true)
		assert.Equal(t, 1, strings.Count(out, "container"), "the kind prints once per group")
		assert.Equal(t, 1, strings.Count(out, "network"))
		assert.Contains(t, out, "KIND")
		assert.Contains(t, out, "web-1")
		assert.Contains(t, out, "web-2")
	})

	t.Run("noheader drops the header and with it the merging", func(t *testing.T) {
		t.Parallel()

		out := render(t, "table,noheader", true)
		assert.NotContains(t, out, "KIND")
		assert.Equal(t, 2, strings.Count(out, "container"), "merging keys off the header length, as in incus")
	})

	t.Run("compact draws no frame and does not merge", func(t *testing.T) {
		t.Parallel()

		out := render(t, "compact", true)
		assert.NotContains(t, out, "+")
		assert.Equal(t, 2, strings.Count(out, "container"))
		assert.Contains(t, out, "KIND")
		assert.Contains(t, out, "web-1")
	})

	t.Run("noColor selects the symbols", func(t *testing.T) {
		t.Parallel()

		ascii := render(t, "table", true)
		assert.Equal(t, -1, strings.IndexFunc(ascii, func(r rune) bool { return r > 127 }), "noColor must emit pure ASCII")

		box := render(t, "table", false)
		assert.NotEqual(t, -1, strings.IndexFunc(box, func(r rune) bool { return r > 127 }), "color mode draws box glyphs")
	})

	t.Run("empty data renders the header frame only", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		err := renderTable(&buf, "table", header, nil, true)
		require.NoError(t, err)

		lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
		require.Len(t, lines, 3)
		assert.Contains(t, lines[1], "KIND")
		assert.Contains(t, lines[1], "NAME")
	})

	t.Run("an unknown format is an error", func(t *testing.T) {
		t.Parallel()

		err := renderTable(&bytes.Buffer{}, "yaml", header, data, true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid format")
	})
}

func TestValidateListFormat(t *testing.T) {
	t.Parallel()

	allowed := []string{"table", "compact", "json"}

	for _, value := range []string{"table", "compact", "json", "table,noheader", "compact,header", "table,"} {
		assert.NoError(t, validateListFormat(value, allowed...), "value %q", value)
	}

	for _, value := range []string{"yaml", "csv", "table,bogus", "json,noheader,raw"} {
		assert.Error(t, validateListFormat(value, allowed...), "value %q", value)
	}
}

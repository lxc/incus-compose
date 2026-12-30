package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFitTableWidth(t *testing.T) {
	t.Parallel()

	header := []string{"NAME", "IMAGE"}
	data := [][]string{
		{"web-1", "docker.io/library/alpine:edge"},
		{"db-1", "postgres:16"},
	}

	renderedWidth := func(t *testing.T, format string, rows [][]string, noColor bool) int {
		t.Helper()

		var buf bytes.Buffer
		require.NoError(t, renderTable(&buf, format, header, rows, noColor))

		width := 0
		for _, line := range strings.Split(buf.String(), "\n") {
			if n := runewidth.StringWidth(line); n > width {
				width = n
			}
		}
		return width
	}

	t.Run("data that fits is returned unchanged", func(t *testing.T) {
		t.Parallel()

		out := fitTableWidth(200, "table", header, data, true)
		assert.Equal(t, data, out)
	})

	t.Run("the widest column shrinks first and cells ellipsize", func(t *testing.T) {
		t.Parallel()

		out := fitTableWidth(30, "table", header, data, true)
		require.Len(t, out, 2)

		// NAME keeps its natural width, IMAGE gives way. The tail counts
		// against the column width: 15 content cells plus "...".
		assert.Equal(t, "web-1", out[0][0])
		assert.Equal(t, "db-1", out[1][0])
		assert.Equal(t, "docker.io/libra...", out[0][1])
		assert.Equal(t, "postgres:16", out[1][1], "short cells stay whole")

		// The re-rendered table fits the requested width.
		assert.LessOrEqual(t, renderedWidth(t, "table", out, true), 30)
	})

	t.Run("columns never shrink below their header width", func(t *testing.T) {
		t.Parallel()

		out := fitTableWidth(12, "table", header, data, true)
		assert.Equal(t, "w...", out[0][0], "NAME floor is 4 cells, tail takes 3")
		assert.Equal(t, "do...", out[0][1], "IMAGE floor is 5 cells, tail takes 3")
	})

	t.Run("compact output fits too", func(t *testing.T) {
		t.Parallel()

		out := fitTableWidth(30, "compact", header, data, true)
		assert.LessOrEqual(t, renderedWidth(t, "compact", out, true), 30)
	})

	t.Run("color mode ellipsizes with a single glyph", func(t *testing.T) {
		t.Parallel()

		out := fitTableWidth(30, "table", header, data, false)
		assert.Equal(t, "docker.io/library…", out[0][1])
	})

	t.Run("noColor output stays pure ASCII", func(t *testing.T) {
		t.Parallel()

		out := fitTableWidth(30, "table", header, data, true)
		var buf bytes.Buffer
		require.NoError(t, renderTable(&buf, "table", header, out, true))
		assert.Equal(t, -1, strings.IndexFunc(buf.String(), func(r rune) bool { return r > 127 }))
	})

	t.Run("empty data is returned unchanged", func(t *testing.T) {
		t.Parallel()

		out := fitTableWidth(10, "table", header, nil, true)
		assert.Empty(t, out)
	})
}

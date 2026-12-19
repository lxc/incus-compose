package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/olekukonko/tablewriter"
	"github.com/olekukonko/tablewriter/renderer"
	"github.com/olekukonko/tablewriter/tw"
)

// renderTable writes header and data in format -- "table" or "compact" with an
// optional ",noheader" modifier -- rendered as incus renders its list commands.
// noColor selects pure ASCII symbols instead of box-drawing glyphs.
func renderTable(w io.Writer, format string, header []string, data [][]string, noColor bool) error {
	fields := strings.SplitN(format, ",", 2)
	format = fields[0]

	if len(fields) == 2 && slices.Contains(strings.Split(fields[1], ","), "noheader") {
		// A nil header also disables merging: hierarchicalMerge keys off its
		// length, as in incus.
		header = nil
	}

	symbols := tw.NewSymbols(tw.StyleLight)
	if noColor {
		symbols = tw.NewSymbols(tw.StyleASCII)
	}

	table := tablewriter.NewTable(
		w,
		tablewriter.WithRowConfig(tw.CellConfig{
			Alignment:  tw.CellAlignment{Global: tw.AlignLeft},
			Formatting: tw.CellFormatting{AutoWrap: tw.WrapNone},
			Merging:    hierarchicalMerge(len(header)),
			Padding:    tw.CellPadding{Global: tw.Padding{Left: " ", Right: " "}},
		}),
		tablewriter.WithHeaderConfig(tw.CellConfig{
			Alignment:  tw.CellAlignment{Global: tw.AlignCenter},
			Formatting: tw.CellFormatting{AutoFormat: tw.Off},
			Padding:    tw.CellPadding{Global: tw.Padding{Left: " ", Right: " "}},
		}),
		tablewriter.WithRenderer(renderer.NewBlueprint(tw.Rendition{Symbols: symbols})),
	)
	table.Header(header)

	err := table.Bulk(data)
	if err != nil {
		return err
	}

	switch format {
	case "table":
		table.Options(tablewriter.WithRendition(tw.Rendition{
			Settings: tw.Settings{
				Separators: tw.Separators{BetweenRows: tw.On},
			},
		}))
	case "compact":
		table.Options(
			tablewriter.WithRendition(tw.Rendition{
				Borders: tw.BorderNone,
				Settings: tw.Settings{
					Lines: tw.LinesNone,
				},
			}),
			tablewriter.WithRowConfig(tw.CellConfig{Merging: tw.CellMerging{}}),
			tablewriter.WithPadding(tw.Padding{}),
		)
	default:
		return fmt.Errorf("invalid format %q", format)
	}

	return table.Render()
}

// hierarchicalMerge merges a run of equal leading cells into one, so a label
// prints once per group; a cell only merges when the cells left of it merge
// too. Fewer than two columns means no merging.
func hierarchicalMerge(n int) tw.CellMerging {
	if n < 2 {
		return tw.CellMerging{}
	}

	indices := make([]int, n-1)
	for i := range n - 1 {
		indices[i] = i
	}

	return tw.CellMerging{
		Mode:          tw.MergeHierarchical,
		ByColumnIndex: tw.NewBoolMapper(indices...),
	}
}

// validateListFormat checks a --format value against the formats a command
// renders, plus the ,noheader and ,header modifiers.
func validateListFormat(value string, allowed ...string) error {
	fields := strings.SplitN(value, ",", 2)

	if len(fields) == 2 {
		for _, option := range strings.Split(fields[1], ",") {
			switch option {
			case "noheader", "header", "":
			default:
				return fmt.Errorf("invalid modifier %q on flag \"--format\" (%q)", option, value)
			}
		}
	}

	if !slices.Contains(allowed, fields[0]) {
		return fmt.Errorf("invalid value %q for flag \"--format\" (must be %s)", fields[0], strings.Join(allowed, ", "))
	}

	return nil
}

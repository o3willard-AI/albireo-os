// Rendering the comparison as text: the CLI prints this, and the first-boot web
// UI shows the same content through the JSON fields on Comparison.
package modeladvice

import (
	"fmt"
	"sort"
	"strings"
)

// Text renders the comparison as a fixed-width table plus the gaps and the
// caveats. Nothing is summarised away: a model with no score shows "—", and
// every caveat the data earned is printed under the table.
func (c *Comparison) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Model advice — list %s, dated %s\n", c.ListVersion, c.Released)
	fmt.Fprintf(&b, "asked for: kind=%s%s require=%s want=%d\n\n",
		c.Request.Kind, memoryNote(c.Request), c.Request.Require, c.Request.Want)

	if len(c.Candidates) == 0 {
		b.WriteString("No candidate can be shown.\n")
	} else {
		header := []string{"#", "model", "quality", "speed", "price", "privacy", "verification"}
		rows := make([][]string, 0, len(c.Candidates))
		for _, cand := range c.Candidates {
			row := []string{fmt.Sprintf("%d", cand.Rank), cand.Name}
			for _, dim := range dimensionOrder {
				cell := cand.cell(dim)
				disp := cell.Display
				if cell.Winner {
					disp += "*"
				}
				row = append(row, disp)
			}
			row = append(row, cand.Verification)
			rows = append(rows, row)
		}
		b.WriteString(table(header, rows))
		b.WriteString("\n* best on that dimension (ties are marked on both, a dimension with " +
			"fewer than two scores has no leader)\n")
		for _, cand := range c.Candidates {
			fmt.Fprintf(&b, "\n%s — %s/%s\n  %s\n", cand.Name, cand.Provider, cand.Kind, cand.VerificationNote)
		}
	}

	if len(c.Rows) > 0 {
		b.WriteString("\nwhat the columns mean\n")
		for _, r := range c.Rows {
			fmt.Fprintf(&b, "  %-8s %s\n", r.Dimension, r.Meaning)
		}
	}
	if len(c.Gaps) > 0 {
		b.WriteString("\nwhat this release could not offer\n")
		for _, g := range c.Gaps {
			fmt.Fprintf(&b, "  - %s\n", g)
		}
	}
	if len(c.Caveats) > 0 {
		b.WriteString("\nwhat these numbers are\n")
		for _, cv := range c.Caveats {
			fmt.Fprintf(&b, "  - %s\n", cv)
		}
	}
	return b.String()
}

func memoryNote(r RequestView) string {
	if r.MemoryMiB == 0 {
		return " memory=unknown"
	}
	return fmt.Sprintf(" memory=%d MiB", r.MemoryMiB)
}

func (c Candidate) cell(dim string) Cell {
	for _, cell := range c.Cells {
		if cell.Dimension == dim {
			return cell
		}
	}
	return Cell{Dimension: dim, Display: "—", Basis: BasisUnknown}
}

// table pads every column to its widest cell, so the output is readable in a
// terminal, a log and a PR comment alike.
func table(header []string, rows [][]string) string {
	widths := make([]int, len(header))
	for i, h := range header {
		widths[i] = len(h)
	}
	for _, row := range rows {
		for i, cell := range row {
			if len(cell) > widths[i] {
				widths[i] = len(cell)
			}
		}
	}
	var b strings.Builder
	writeRow := func(cells []string) {
		for i, cell := range cells {
			if i > 0 {
				b.WriteString("  ")
			}
			b.WriteString(cell)
			if i < len(cells)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-len(cell)))
			}
		}
		b.WriteByte('\n')
	}
	writeRow(header)
	sep := make([]string, len(header))
	for i := range header {
		sep[i] = strings.Repeat("-", widths[i])
	}
	writeRow(sep)
	for _, row := range rows {
		writeRow(row)
	}
	return b.String()
}

// Summary describes the list itself — what the release carries and how it was
// verified. `advice list` prints it, and it is the honest answer to "what does
// the advice list actually know?".
func (l *List) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "advice list %s, dated %s, format %s\n", l.ListVersion, l.Released, l.Format)
	fmt.Fprintf(&b, "%d models, scores on the %d..%d scale (higher is better)\n\n", len(l.Models), l.Scores.Min, l.Scores.Max)
	for _, dim := range dimensionOrder {
		fmt.Fprintf(&b, "%-8s %s\n", dim, l.Scores.Dimensions.Map()[dim])
	}
	b.WriteString("\nmodels\n")
	for _, m := range l.Models {
		fmt.Fprintf(&b, "  %-34s %-5s ctx=%-9d verification=%s\n", m.ID, m.Kind, m.ContextTokens, m.Verification.Status)
		for _, dim := range dimensionOrder {
			s := m.Scores.Map()[dim]
			v, ok := s.Number()
			val := "—"
			if ok {
				val = fmt.Sprintf("%d", v)
			}
			fmt.Fprintf(&b, "      %-8s %-4s %-10s", dim, val, s.Basis)
			if s.Source != "" {
				fmt.Fprintf(&b, " %s", s.Source)
			}
			b.WriteByte('\n')
		}
		if m.Pricing != nil {
			fmt.Fprintf(&b, "      pricing   %s %s/Mtok in, %s/Mtok out (quoted %s, %s)\n",
				m.Pricing.Currency, m.Pricing.InputPerMTok, m.Pricing.OutputPerMTok, m.Pricing.QuotedOn, m.Pricing.Source)
		}
		if len(m.Verification.Runs) > 0 {
			for _, r := range m.Verification.Runs {
				fmt.Fprintf(&b, "      run       %-9s %-24s mean %d ms, peak %d MiB, %s (%s)\n",
					r.Role, counts(r.Counts), r.MeanMillis, r.PeakRssMiB, r.Corpus, r.Evidence)
			}
		}
		if m.Notes != "" {
			fmt.Fprintf(&b, "      notes     %s\n", m.Notes)
		}
	}
	if len(l.Provenance) > 0 {
		b.WriteString("\nprovenance\n")
		for _, p := range l.Provenance {
			fmt.Fprintf(&b, "  - %s\n", p)
		}
	}
	return b.String()
}

// Coverage reports, per kind, how many models the list carries and how many
// could actually be recommended. The installer shows it when advice is asked
// for and cannot be given.
func (l *List) Coverage() string {
	kinds := []string{KindLocal, KindCloud}
	var b strings.Builder
	for _, kind := range kinds {
		total, eligible := 0, 0
		statuses := map[string]int{}
		for _, m := range l.Models {
			if m.Kind != kind {
				continue
			}
			total++
			statuses[m.Verification.Status]++
			if m.Verification.Status == StatusVerified || m.Verification.Status == StatusMeasured {
				eligible++
			}
		}
		parts := make([]string, 0, len(statuses))
		for _, s := range []string{StatusVerified, StatusMeasured, StatusNotRun, StatusWithdrawn} {
			if statuses[s] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", statuses[s], s))
			}
		}
		sort.Strings(parts)
		fmt.Fprintf(&b, "%-5s %d listed, %d comparable (%s)\n", kind, total, eligible, strings.Join(parts, ", "))
	}
	return b.String()
}

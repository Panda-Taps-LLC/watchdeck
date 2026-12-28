package pricing

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The weekly check of the price table against Anthropic's pricing page
// (.github/workflows/prices.yml). The page is read from the file named by
// WATCHDECK_PRICING_PAGE, so `go test ./...` never touches the network.

const pageEnv = "WATCHDECK_PRICING_PAGE"

func TestLivePricingPage(t *testing.T) {
	p := os.Getenv(pageEnv)
	if p == "" {
		t.Skip(pageEnv + " is not set")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range comparePage(string(b)) {
		t.Error(d)
	}
}

// comparePage names every way the page's two price tables and Lookup differ:
// a model the table does not price, a different price, or a page that no
// longer has the tables in the known form. A row only the table has is no
// difference: usage from when a model was offered still needs its price.
func comparePage(page string) []string {
	var diffs []string
	for _, tab := range []struct {
		heading string
		variant string
		cols    []string
		min     int
	}{
		{"## Model pricing", "", []string{"Model", "Base input tokens", "5m cache writes", "1h cache writes", "Cache hits and refreshes", "Output tokens"}, 10},
		{"### Fast mode pricing", variantFast, []string{"Model", "Input", "Output"}, 1},
	} {
		rows, err := pageTable(page, tab.heading, tab.cols)
		if err != nil {
			diffs = append(diffs, err.Error())
			continue
		}
		if len(rows) < tab.min {
			diffs = append(diffs, fmt.Sprintf("%s: %d rows, want at least %d", tab.heading, len(rows), tab.min))
		}
		for _, row := range rows {
			id, variant, err := modelOf(row[0])
			if err != nil {
				diffs = append(diffs, fmt.Sprintf("%s: %v", tab.heading, err))
				continue
			}
			if tab.variant != "" {
				variant = tab.variant
			}
			got, ok := Lookup(id, variant)
			if !ok {
				diffs = append(diffs, fmt.Sprintf("%s: %q (%s) is on the page and not in the table", tab.heading, row[0], id))
				continue
			}
			have := []float64{got.Input, got.CacheWrite5m, got.CacheWrite1h, got.CacheRead, got.Output}
			if len(row) == 3 {
				have = []float64{got.Input, got.Output}
			}
			for i, cell := range row[1:] {
				want, err := price(cell)
				if err != nil {
					diffs = append(diffs, fmt.Sprintf("%s: %s, %s: %v", tab.heading, id, tab.cols[i+1], err))
				} else if !near(have[i], want) {
					diffs = append(diffs, fmt.Sprintf("%s: %s %s, %s: the page says $%v, the table $%v", tab.heading, id, variant, tab.cols[i+1], want, have[i]))
				}
			}
		}
	}
	return diffs
}

// pageTable returns the body rows of the first table under a heading. The
// page has later tables with the same model names and other prices (batch),
// so it stops at the table's end and at the next heading.
func pageTable(page, heading string, cols []string) ([][]string, error) {
	var rows [][]string
	under, head := false, false
	for _, line := range strings.Split(page, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case !under:
			under = line == heading
			continue
		case !strings.HasPrefix(line, "|"):
			if head {
				return rows, nil
			}
			if strings.HasPrefix(line, "#") {
				return nil, fmt.Errorf("%s: no table under the heading", heading)
			}
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if !head {
			if strings.Join(cells, "|") != strings.Join(cols, "|") {
				return nil, fmt.Errorf("%s: the columns are now %q", heading, cells)
			}
			head = true
			continue
		}
		if strings.Trim(line, "|:- ") == "" {
			continue
		}
		if len(cells) != len(cols) {
			return nil, fmt.Errorf("%s: a row with %d cells: %s", heading, len(cells), line)
		}
		rows = append(rows, cells)
	}
	if !head {
		return nil, fmt.Errorf("%s: heading or table not found", heading)
	}
	return rows, nil
}

// modelOf turns "Claude Opus 4.1 ([retired](...))" into claude-opus-4-1. A
// note on prompt length names the variant; one it does not know is an error,
// so a new way of pricing is looked at by a person.
func modelOf(cell string) (id, variant string, err error) {
	name, note, _ := strings.Cut(cell, "(")
	switch {
	case !strings.Contains(note, "prompt"):
	case note == "for prompts up to 100,000 tokens)":
	case note == "for prompts over 100,000 tokens)":
		variant = variantLong
	default:
		return "", "", fmt.Errorf("%q: unknown note on prompts", cell)
	}
	return strings.NewReplacer(" ", "-", ".", "-").Replace(strings.ToLower(strings.TrimSpace(name))), variant, nil
}

// price reads "$0.20 / MTok<sup>1</sup>" and "$16 USD / MTok".
func price(cell string) (float64, error) {
	num, unit, ok := strings.Cut(cell, " ")
	unit, _, _ = strings.Cut(unit, "<sup>")
	if !ok || !strings.HasPrefix(num, "$") || (unit != "/ MTok" && unit != "USD / MTok") {
		return 0, fmt.Errorf("%q is not a price per million tokens", cell)
	}
	return strconv.ParseFloat(num[1:], 64)
}

func TestComparePage(t *testing.T) {
	b, err := os.ReadFile("testdata/page.md")
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
	if d := comparePage(page); len(d) != 0 {
		t.Fatalf("the sample differs: %q", d)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"new model":       {"| Claude Opus 5.5 | $4 ", "| Claude Opus 9.9 | $4 ", "claude-opus-9-9"},
		"new fast model":  {"| Claude Opus 5 | $10 USD", "| Claude Haiku 4.5 | $10 USD", "claude-haiku-4-5"},
		"price":           {"| Claude Haiku 4.5 | $1 ", "| Claude Haiku 4.5 | $1.10 ", "the page says $1.1, the table $1"},
		"cache price":     {"$0.20 / MTok<sup>2</sup>", "$0.40 / MTok<sup>2</sup>", "Cache hits"},
		"fast price":      {"$80 USD", "$90 USD", "Output"},
		"long price":      {"| $2.50 / MTok |\n| Claude Haiku 4.5", "| $2.75 / MTok |\n| Claude Haiku 4.5", "claude-haiku-5-5 long"},
		"prompt note":     {"over 100,000", "over 200,000", "unknown note"},
		"columns":         {"| 5m cache writes |", "| Cache writes |", "columns are now"},
		"unit":            {"$75 / MTok", "$75 / KTok", "not a price"},
		"heading":         {"## Model pricing", "## Prices", "not found"},
		"fast heading":    {"### Fast mode pricing", "### Faster", "not found"},
		"table gone":      {"| Model | Base input", "Model, Base input", "columns are now"},
		"half the models": {"| Claude Opus 5 | $5 ", "\n| Claude Opus 5 | $5 ", "rows, want at least"},
	} {
		if strings.Count(page, c.old) == 0 {
			t.Fatalf("%s: %q is not in the sample", name, c.old)
		}
		d := strings.Join(comparePage(strings.Replace(page, c.old, c.new, 1)), "\n")
		if !strings.Contains(d, c.want) {
			t.Errorf("%s: got %q, want %q", name, d, c.want)
		}
	}
}

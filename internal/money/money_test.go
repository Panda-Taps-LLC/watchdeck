package money

import (
	"errors"
	"math/big"
	"strconv"
	"strings"
	"testing"
)

// TestParseUSD: a dollar amount is decimal text with at most four decimals,
// from 0.0001 to 100000, and nothing else.
func TestParseUSD(t *testing.T) {
	good := map[string]int64{
		"5":           5_000_000,
		"5.00":        5_000_000,
		"5.0":         5_000_000,
		"0.25":        250_000,
		"20":          20_000_000,
		"0.0001":      100,
		"0.001":       1_000,
		"1.2345":      1_234_500,
		"100000":      100_000_000_000,
		"100000.0000": 100_000_000_000,
		"99999.9999":  99_999_999_900,
		"0.10":        100_000,
		"12.5":        12_500_000,
	}
	for in, want := range good {
		got, err := ParseUSD(in)
		if err != nil || got != want {
			t.Errorf("ParseUSD(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	format := []string{
		"", " ", "5 ", " 5", "+5", "-5", "-0.25", "5.", ".5", "5.00000", "0.00001", "1e3", "1E3", "5.0e0", "5e-1",
		"0x10", "0b11", "0o17", "017", "05", "00", "00.5", "1_000", "1,000", "1,5", "5.5.5", "$5", "5$", "5 USD",
		"५", "5\n", "5\x00", "NaN", "nan", "Inf", "inf", ".inf", "+Inf", "true", "five", "5..0", "1.-5",
		"0.١", "٥", "5.00\t", "１２",
	}
	for _, in := range format {
		got, err := ParseUSD(in)
		if !errors.Is(err, ErrUSDFormat) || got != 0 {
			t.Errorf("ParseUSD(%q) = %d, %v; want ErrUSDFormat", in, got, err)
		}
	}
	rng := []string{
		"0", "0.0", "0.00", "0.0000", // zero
		"100000.0001", "100001", "1000000", "999999", "99999999999999999999999",
		"184467440737095516160", "9223372036854775808", strings.Repeat("9", 4000),
	}
	for _, in := range rng {
		got, err := ParseUSD(in)
		if !errors.Is(err, ErrUSDRange) || got != 0 {
			t.Errorf("ParseUSD(%q) = %d, %v; want ErrUSDRange", in, got, err)
		}
	}
	// The errors are fixed text: nothing of the input is in them.
	for _, in := range []string{"EVIL| requested", strings.Repeat("9", 40)} {
		_, err := ParseUSD(in)
		if err == nil || strings.Contains(err.Error(), "EVIL") || strings.Contains(err.Error(), "999") || strings.Contains(err.Error(), "|") {
			t.Errorf("ParseUSD(%q) error %v", in, err)
		}
	}
}

// TestParseUSDIsExact: every accepted amount equals its decimal text times
// one million exactly (checked with rationals); a float64 parse would be off
// for amounts such as 0.1 + 0.2 style values, so none is used.
func TestParseUSDIsExact(t *testing.T) {
	million := big.NewRat(1_000_000, 1)
	check := func(s string) {
		t.Helper()
		got, err := ParseUSD(s)
		if err != nil {
			t.Fatalf("ParseUSD(%q): %v", s, err)
		}
		r, ok := new(big.Rat).SetString(s)
		if !ok {
			t.Fatalf("big.Rat cannot read %q", s)
		}
		r.Mul(r, million)
		if !r.IsInt() || r.Num().Int64() != got {
			t.Fatalf("ParseUSD(%q) = %d, exact value %s", s, got, r.RatString())
		}
	}
	// every ten-thousandth up to 2 dollars, then a spread to the ceiling
	for n := int64(1); n <= 20_000; n++ {
		check(strconv.FormatInt(n/10_000, 10) + "." + pad4(n%10_000))
	}
	for n := int64(20_001); n <= 1_000_000_000; n += 7_919_333 {
		check(strconv.FormatInt(n/10_000, 10) + "." + pad4(n%10_000))
	}
	// the classic binary-fraction traps
	for _, s := range []string{"0.1", "0.2", "0.3", "0.7", "1.1", "2.675", "1.005", "0.0003", "4.35", "8.2", "64.1", "99999.9999", "0.29", "0.57", "0.58", "1.15", "16.4"} {
		check(s)
	}
}

func pad4(n int64) string {
	s := strconv.FormatInt(n, 10)
	return strings.Repeat("0", 4-len(s)) + s
}

func TestFormatUSD(t *testing.T) {
	for _, c := range []struct {
		micro int64
		want  string
	}{
		{0, "0.00"},
		{5_000_000, "5.00"},
		{250_000, "0.25"},
		{100, "0.0001"},
		{1_000, "0.001"},
		{1_234_500, "1.2345"},
		{12_500_000, "12.50"},
		{100_000_000_000, "100000.00"},
		{99_999_999_900, "99999.9999"},
		// below a ten-thousandth of a dollar: rounded half up to four decimals
		{49, "0.00"},
		{50, "0.0001"},
		{4_621, "0.0046"},
		{4_650, "0.0047"},
		{5_031_234, "5.0312"},
		{999_950, "1.00"},
		{999_949, "0.9999"},
		{-250_000, "-0.25"},
		{-49, "0.00"},
		{9_223_372_036_854_775_807, "9223372036854.7758"},
		{-9_223_372_036_854_775_808, "-9223372036854.7758"},
	} {
		if got := FormatUSD(c.micro); got != c.want {
			t.Errorf("FormatUSD(%d) = %q, want %q", c.micro, got, c.want)
		}
	}
}

// TestUSDRoundTrip: every amount ParseUSD can return formats to text that
// parses back to the same amount, and the text is canonical (formatting it
// again from the parse gives the same bytes).
func TestUSDRoundTrip(t *testing.T) {
	check := func(micro int64) {
		t.Helper()
		s := FormatUSD(micro)
		back, err := ParseUSD(s)
		if err != nil || back != micro {
			t.Fatalf("ParseUSD(FormatUSD(%d) = %q) = %d, %v", micro, s, back, err)
		}
		if i := strings.IndexByte(s, '.'); i < 0 || len(s)-i-1 < 2 || len(s)-i-1 > 4 {
			t.Fatalf("FormatUSD(%d) = %q: want two to four decimals", micro, s)
		}
	}
	for m := MinMicro; m <= 3_000_000; m += 100 {
		check(m)
	}
	for m := int64(3_000_000); m <= MaxMicro; m += 99_999_900 {
		check(m)
	}
	check(MaxMicro)
	check(MinMicro)
}

func TestValidUSD(t *testing.T) {
	for micro, want := range map[int64]bool{
		0: false, -100: false, 99: false, 100: true, 150: false, 200: true, 5_000_000: true,
		MaxMicro: true, MaxMicro + 100: false, MaxMicro - 100: true, MaxMicro - 1: false,
	} {
		if got := ValidUSD(micro); got != want {
			t.Errorf("ValidUSD(%d) = %v, want %v", micro, got, want)
		}
	}
}

func FuzzParseUSD(f *testing.F) {
	for _, s := range []string{"5", "5.00", "0.0001", "100000", "1e3", "-5", "0x10", "", "9999999999999999999999", "0.00001", "05"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		micro, err := ParseUSD(s)
		if err != nil {
			if micro != 0 {
				t.Fatalf("ParseUSD(%q) = %d with error %v", s, micro, err)
			}
			if !errors.Is(err, ErrUSDFormat) && !errors.Is(err, ErrUSDRange) {
				t.Fatalf("ParseUSD(%q): unexpected error %v", s, err)
			}
			return
		}
		if !ValidUSD(micro) {
			t.Fatalf("ParseUSD(%q) = %d, not a valid amount", s, micro)
		}
		r, ok := new(big.Rat).SetString(s)
		if !ok {
			t.Fatalf("accepted %q, which is not a decimal", s)
		}
		r.Mul(r, big.NewRat(1_000_000, 1))
		if !r.IsInt() || r.Num().Int64() != micro {
			t.Fatalf("ParseUSD(%q) = %d, exact %s", s, micro, r.RatString())
		}
		if back, err := ParseUSD(FormatUSD(micro)); err != nil || back != micro {
			t.Fatalf("round trip of %q: %d, %v", s, back, err)
		}
	})
}

// Package money reads and writes US dollar amounts for the spend budget
// (Plan 11). In files and flags an amount is decimal text with at most four
// decimals ("5", "5.00", "0.25"); in memory, JSON, activity records and the
// spend ledger it is an integer count of micro-dollars (one millionth of a
// dollar). The text is read digit by digit: no amount ever passes through a
// float, so what is written is exactly what is enforced.
//
// The package imports nothing of this module and does no work at init (the
// hook links it through internal/manifest), so the policy parser, the
// commands and the dashboard can all share it.
package money

import "errors"

// MicroPerUSD is how many micro-dollars make a dollar.
const MicroPerUSD int64 = 1_000_000

// The smallest and largest amount ParseUSD accepts: 0.0001 and 100000
// dollars.
const (
	MinMicro int64 = 100
	MaxMicro int64 = 100_000 * MicroPerUSD
)

// USDRule says what ParseUSD accepts, for error messages and usage text.
const USDRule = "a dollar amount such as 5 or 2.50 (digits, at most 4 decimals), from 0.0001 to 100000"

// ParseUSD's errors. Their text is fixed: nothing of the input is repeated,
// so a caller may put them in a message that reaches a permission reason.
var (
	// ErrUSDFormat: the text is not plain decimal digits with at most four
	// decimals (a sign, an exponent, a separator, a leading zero, a space).
	ErrUSDFormat = errors.New("not a dollar amount (digits with at most 4 decimals, such as 5 or 2.50)")
	// ErrUSDRange: a well-formed amount of zero, or above 100000 dollars.
	ErrUSDRange = errors.New("a dollar amount must be from 0.0001 to 100000")
)

// ParseUSD reads decimal dollars into micro-dollars. The text is one or
// more ASCII digits without a leading zero (a lone 0 is a digit), then
// optionally a point and one to four digits; nothing else: no sign, no
// exponent, no hexadecimal, no digit separator, no surrounding space. The
// amount must be from 0.0001 to 100000 dollars. Any other text is
// ErrUSDFormat; a well-formed amount outside the bounds is ErrUSDRange.
func ParseUSD(s string) (int64, error) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	whole, frac := s[:i], ""
	if whole == "" || (len(whole) > 1 && whole[0] == '0') {
		return 0, ErrUSDFormat
	}
	if i < len(s) {
		if s[i] != '.' {
			return 0, ErrUSDFormat
		}
		frac = s[i+1:]
		if len(frac) < 1 || len(frac) > 4 {
			return 0, ErrUSDFormat
		}
		for j := 0; j < len(frac); j++ {
			if frac[j] < '0' || frac[j] > '9' {
				return 0, ErrUSDFormat
			}
		}
	}
	// 100000 has six digits: a longer whole part is over the ceiling, and
	// stopping here keeps the arithmetic far from overflow.
	if len(whole) > 6 {
		return 0, ErrUSDRange
	}
	var micro int64
	for j := 0; j < len(whole); j++ {
		micro = micro*10 + int64(whole[j]-'0')
	}
	micro *= MicroPerUSD
	scale := MicroPerUSD / 10
	for j := 0; j < len(frac); j++ {
		micro += int64(frac[j]-'0') * scale
		scale /= 10
	}
	if micro < MinMicro || micro > MaxMicro {
		return 0, ErrUSDRange
	}
	return micro, nil
}

// ValidUSD reports whether micro is an amount ParseUSD can return: from
// MinMicro to MaxMicro and a whole number of ten-thousandths of a dollar.
func ValidUSD(micro int64) bool {
	return micro >= MinMicro && micro <= MaxMicro && micro%100 == 0
}

// FormatUSD writes micro-dollars as decimal dollars with two to four
// decimals and no currency sign: 5000000 is "5.00", 250000 "0.25", 100
// "0.0001". An amount finer than a ten-thousandth of a dollar (a spend
// figure, never a cap) is rounded half up to four decimals. For every
// amount ParseUSD returns, ParseUSD(FormatUSD(m)) == m.
func FormatUSD(micro int64) string {
	neg := micro < 0
	u := uint64(micro)
	if neg {
		u = -u // also right for the smallest int64
	}
	q := (u + 50) / 100 // ten-thousandths of a dollar
	whole, frac := q/10_000, q%10_000
	var buf [32]byte
	i := len(buf)
	digits := 4
	for digits > 2 && frac%10 == 0 {
		frac /= 10
		digits--
	}
	for ; digits > 0; digits-- {
		i--
		buf[i] = byte('0' + frac%10)
		frac /= 10
	}
	i--
	buf[i] = '.'
	for {
		i--
		buf[i] = byte('0' + whole%10)
		whole /= 10
		if whole == 0 {
			break
		}
	}
	if neg && q != 0 {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

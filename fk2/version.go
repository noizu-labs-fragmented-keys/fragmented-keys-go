package fk2

import (
	"strconv"
	"time"
)

// FKEpochMS is the FK epoch: Unix milliseconds of 2026-01-01T00:00:00Z
// (spec 5.3). A fixed constant of the standard.
const FKEpochMS int64 = 1767225600000

// Seed returns the seed version for a wall-clock reading (spec 5.4):
// (nowMS - FKEpochMS) * 10. Negative before the FK epoch.
func Seed(nowMS int64) int64 { return (nowMS - FKEpochMS) * 10 }

// SeedAt is Seed for a time.Time, flooring to whole milliseconds.
func SeedAt(t time.Time) int64 { return Seed(t.UnixMilli()) }

// FormatVersion renders a version in base-10 ASCII (spec 5.2).
func FormatVersion(v int64) string { return strconv.FormatInt(v, 10) }

// ParseVersion parses a canonical version (spec 5.2): "0", or an optional
// leading "-" and digits with no leading zero, no "+", "-0", point or exponent,
// within int64. Anything else returns an invalid_input error.
func ParseVersion(s string) (int64, error) {
	if v, ok := parseVersion(s); ok {
		return v, nil
	}
	return 0, newErr(CodeInvalidInput, "%q is not a canonical int64 version", s)
}

func parseVersion(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	digits := s
	if s[0] == '-' {
		digits = s[1:]
		if digits == "" || digits[0] == '0' {
			return 0, false
		}
	}
	if digits == "" || (digits[0] == '0' && len(digits) > 1) {
		return 0, false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

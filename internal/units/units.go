// Package units parses and prints the settings the way the Go runtime does.
package units

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

var suffixes = []struct {
	name string
	mult float64
}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40}, {"B", 1}}

// ParseBytes accepts what GOMEMLIMIT accepts, and "off" as 0. MB and GB are
// refused, as the runtime refuses them, so that a value copied from here works.
func ParseBytes(s string) (int64, error) {
	if s == "off" {
		return 0, nil
	}
	num, mult := s, 1.0
	for _, u := range suffixes {
		if strings.HasSuffix(s, u.name) {
			num, mult = strings.TrimSuffix(s, u.name), u.mult
			break
		}
	}
	v, err := strconv.ParseInt(num, 10, 64)
	if err != nil || v <= 0 || float64(v)*mult > math.MaxInt64/2 {
		return 0, fmt.Errorf("bad memory size %q: use a whole number with B, KiB, MiB, GiB or TiB, as GOMEMLIMIT does", s)
	}
	return int64(float64(v) * mult), nil
}

// ParseGOGC accepts a non-negative whole number or "off" (returned as -1).
func ParseGOGC(s string) (int, error) {
	if s == "off" {
		return -1, nil
	}
	v, err := strconv.ParseInt(s, 10, 32)
	if err != nil || v < 1 {
		return 0, fmt.Errorf("bad GOGC %q: use a whole number from 1 up, or off", s)
	}
	return int(v), nil
}

// GOGC prints a setting.
func GOGC(v int) string {
	if v < 0 {
		return "off"
	}
	return strconv.Itoa(v)
}

// Limit prints a memory limit so that the runtime can read it back.
func Limit(v int64) string {
	switch {
	case v <= 0:
		return "off"
	case v%(1<<30) == 0:
		return fmt.Sprintf("%dGiB", v>>30)
	case v%(1<<20) == 0:
		return fmt.Sprintf("%dMiB", v>>20)
	default:
		return fmt.Sprintf("%dB", v)
	}
}

// Bytes prints a size for people.
func Bytes(v float64) string {
	switch {
	case v >= 10*(1<<30):
		return fmt.Sprintf("%.1f GiB", v/(1<<30))
	case v >= 1<<30:
		return fmt.Sprintf("%.2f GiB", v/(1<<30))
	default:
		return fmt.Sprintf("%.0f MiB", v/(1<<20))
	}
}

package units

import "testing"

func TestBytes(t *testing.T) {
	for in, want := range map[string]int64{"off": 0, "1024": 1024, "7B": 7, "3KiB": 3072, "900MiB": 900 << 20, "2GiB": 2 << 30, "1TiB": 1 << 40} {
		if got, err := ParseBytes(in); err != nil || got != want {
			t.Errorf("%q: %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-1", "0", "2GB", "2G", "1.5GiB", "MiB", "99999999999TiB"} {
		if got, err := ParseBytes(in); err == nil {
			t.Errorf("%q was read as %d; the Go runtime refuses it", in, got)
		}
	}
	for _, v := range []int64{0, 5, 512 << 20, 3 << 30, 1843 << 20} {
		if got, err := ParseBytes(Limit(v)); err != nil || got != v {
			t.Errorf("%d printed as %q, read back as %d, %v", v, Limit(v), got, err)
		}
	}
}

func TestGOGC(t *testing.T) {
	for in, want := range map[string]int{"off": -1, "1": 1, "100": 100} {
		if got, err := ParseGOGC(in); err != nil || got != want || GOGC(got) != in {
			t.Errorf("%q: %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0", "-5", "abc", "1e3", "99999999999"} {
		if _, err := ParseGOGC(in); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}

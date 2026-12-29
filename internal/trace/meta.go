package trace

import (
	"encoding/json"
	"fmt"
	"strings"
)

const metaPrefix = "#gogc-whatif "

// Meta is what the recorder knows and the GC log does not. It is stored as one
// comment line at the end of the log, so a recording stays a plain text file.
type Meta struct {
	GOGC     int     `json:"gogc"`               // GCOff for off
	Set      bool    `json:"gogc_set,omitempty"` // GOGC came from the environment
	Limit    int64   `json:"limit,omitempty"`    // GOMEMLIMIT in bytes
	Wall     float64 `json:"wall_s"`             // seconds from start to exit
	CPU      float64 `json:"cpu_s,omitempty"`    // user+system CPU seconds
	PeakRSS  int64   `json:"rss,omitempty"`      // highest resident set, bytes
	PeakAnon int64   `json:"anon,omitempty"`     // highest resident anonymous memory
	Go       string  `json:"go,omitempty"`       // Go version the program was built with
	Warmup   float64 `json:"warmup,omitempty"`   // seconds to ignore at the start
}

// Line renders m for appending to a log.
func (m Meta) Line() string {
	b, _ := json.Marshal(m) // plain struct of numbers and strings: cannot fail
	return metaPrefix + string(b) + "\n"
}

func parseMeta(line string) (*Meta, error) {
	var m Meta
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, metaPrefix)), &m); err != nil {
		return nil, fmt.Errorf("damaged recording footer: %w", err)
	}
	if m.Limit < 0 || m.Wall < 0 || m.CPU < 0 || m.PeakRSS < 0 || m.PeakAnon < 0 || m.Warmup < 0 {
		return nil, fmt.Errorf("damaged recording footer: negative value")
	}
	return &m, nil
}

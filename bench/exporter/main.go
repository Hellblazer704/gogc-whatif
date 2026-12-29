// Command exporter serves made-up Prometheus metrics, as a scrape target.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9900", "listen address")
	series := flag.Int("series", 500, "series per scrape")
	flag.Parse()
	start := time.Now()
	http.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		var b bytes.Buffer
		v := time.Since(start).Milliseconds()
		for i := 0; i < *series; i++ {
			fmt.Fprintf(&b, "demo_requests_total{path=\"/api/v1/resource/%d\",method=\"GET\",code=\"200\"} %d\n", i, v*int64(i%7+1))
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		w.Write(b.Bytes())
	})
	log.Fatal(http.ListenAndServe(*addr, nil))
}

// Command loadgen sends HTTP requests at a fixed rate, so that a service does
// the same work whatever its GC settings are. A closed loop would send more to
// a faster server and make runs incomparable.
package main

import (
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

func main() {
	plan := flag.String("plan", "500:10s", "comma-separated rate:duration steps, e.g. 200:10s,800:10s")
	workers := flag.Int("c", 64, "connections")
	gz := flag.Bool("gzip", false, "ask for gzip")
	post := flag.String("post", "", "send this body with POST; {n} is the request number, {b64n} the same in base64")
	ctype := flag.String("type", "", "Content-Type for -post")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: loadgen [flags] URL...")
		os.Exit(2)
	}
	urls := flag.Args()
	jobs := make(chan int, 1<<16)
	var ok, bad, dropped atomic.Int64
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{MaxIdleConnsPerHost: *workers, DisableCompression: true},
	}
	done := make(chan struct{})
	for i := 0; i < *workers; i++ {
		go func() {
			for n := range jobs {
				method, body := "GET", io.Reader(nil)
				if *post != "" {
					num := fmt.Sprintf("%012d", n)
					b64 := base64.StdEncoding.EncodeToString([]byte(num))
					method, body = "POST", strings.NewReader(strings.NewReplacer("{n}", num, "{b64n}", b64).Replace(*post))
				}
				req, err := http.NewRequest(method, strings.ReplaceAll(urls[n%len(urls)], "{n}", strconv.Itoa(n)), body)
				if err != nil {
					bad.Add(1)
					continue
				}
				if *ctype != "" {
					req.Header.Set("Content-Type", *ctype)
				}
				if *gz {
					req.Header.Set("Accept-Encoding", "gzip")
				}
				resp, err := client.Do(req)
				if err != nil {
					bad.Add(1)
					continue
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode/100 == 2 {
					ok.Add(1)
				} else {
					bad.Add(1)
				}
			}
			done <- struct{}{}
		}()
	}
	n := 0
	for _, step := range strings.Split(*plan, ",") {
		r, d, _ := strings.Cut(step, ":")
		rate, err1 := strconv.ParseFloat(r, 64)
		length, err2 := time.ParseDuration(d)
		if err1 != nil || err2 != nil || rate <= 0 {
			fmt.Fprintf(os.Stderr, "loadgen: bad step %q\n", step)
			os.Exit(2)
		}
		start, sent := time.Now(), 0
		for time.Since(start) < length {
			for due := int(time.Since(start).Seconds() * rate); sent < due; sent++ {
				select {
				case jobs <- n:
				default:
					dropped.Add(1)
				}
				n++
			}
			time.Sleep(time.Millisecond)
		}
	}
	close(jobs)
	for i := 0; i < *workers; i++ {
		<-done
	}
	fmt.Printf("ok=%d failed=%d dropped=%d\n", ok.Load(), bad.Load(), dropped.Load())
}

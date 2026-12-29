package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = "internal/trace/testdata/go1.27-pacer.log"

func runCLI(t *testing.T, in string, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := cli(context.Background(), args, strings.NewReader(in), &out, &errOut)
	return out.String(), err
}

func TestPredictText(t *testing.T) {
	out, err := runCLI(t, "", "predict", "-max-rss", "1GiB", "-gogc", "75,200", sample)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<- now", "Suggestion: GOGC=", "the program chooses it itself", "peak RSS"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is missing from:\n%s", want, out)
		}
	}
}

func TestPredictFromStdinWithoutFooter(t *testing.T) {
	b, err := os.ReadFile("internal/trace/testdata/go1.27-gctrace.log")
	if err != nil {
		t.Fatal(err)
	}
	out, err := runCLI(t, string(b), "predict", "-limit", "300MiB", "-gogc", "off", "-max-rss", "1GiB", "-")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"no memory measurement", "no suggestion"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is missing from:\n%s", want, out)
		}
	}
}

func TestPredictJSONAndHTML(t *testing.T) {
	page := filepath.Join(t.TempDir(), "out.html")
	out, err := runCLI(t, "", "predict", "-json", "-html", page, "-limit", "off,150MiB,400MiB", sample)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Predictions []struct {
			GOGC      string  `json:"gogc"`
			CPU       float64 `json:"gc_cpu_seconds"`
			Thrashing bool    `json:"thrashing"`
		} `json:"predictions"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Predictions) != 24 || got.Predictions[0].CPU <= 0 {
		t.Errorf("got %+v", got)
	}
	html, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<svg", "</html>", "GOGC=200"} {
		if !bytes.Contains(html, []byte(want)) {
			t.Errorf("%q is missing from the page", want)
		}
	}
	if bytes.Contains(html, []byte("NaN")) {
		t.Error("the page contains NaN")
	}
}

func TestCompare(t *testing.T) {
	out, err := runCLI(t, "", "compare", sample, "internal/trace/testdata/go1.27-gctrace.log")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "rule of thumb") {
		t.Errorf("got:\n%s", out)
	}
	if out, err = runCLI(t, "", "compare", "-json", sample, sample); err != nil || !json.Valid([]byte(out)) {
		t.Errorf("JSON: %v\n%s", err, out)
	}
}

func TestMistakes(t *testing.T) {
	for _, args := range [][]string{
		{"frobnicate"},
		{"predict"},
		{"predict", "-gogc", "0", sample},
		{"predict", "-gogc", "off", sample},
		{"predict", "-limit", "2GB", sample},
		{"predict", "-max-rss", "lots", sample},
		{"predict", "-nope", sample},
		{"compare", sample},
		{"record"},
		{"validate"},
		{"validate", "-runs", "0", "--", "true"},
	} {
		if _, err := runCLI(t, "", args...); !errors.Is(err, errUsage) {
			t.Errorf("%v: got %v, want a usage error", args, err)
		}
	}
	if _, err := runCLI(t, "", "predict", "missing.gclog"); err == nil || errors.Is(err, errUsage) {
		t.Errorf("missing file: %v", err)
	}
	if _, err := runCLI(t, "nothing here", "predict", "-"); err == nil {
		t.Error("an empty log was accepted")
	}
	if _, err := runCLI(t, ""); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("no arguments: %v", err)
	}
}

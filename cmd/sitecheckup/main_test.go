package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func command(t *testing.T, args ...string) (code int, out, errOut string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code = run(t.Context(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestUsage(t *testing.T) {
	tests := []struct {
		args []string
		code int
		says string
	}{
		{nil, exitUsage, "Usage:"},
		{[]string{"help"}, exitOK, "Usage:"},
		{[]string{"version"}, exitOK, "sitecheckup "},
		{[]string{"audti"}, exitUsage, `no command called "audti"`},
		{[]string{"audit"}, exitUsage, "audit <address>"},
		{[]string{"audit", "-h"}, exitOK, "-max-pages"},
		{[]string{"audit", "a.example", "b.example"}, exitUsage, "audit <address>"},
		{[]string{"audit", "a.example", "-rate", "100"}, exitUsage, "at most 20"},
		{[]string{"audit", "a.example", "-rate", "NaN"}, exitUsage, "at most 20"},
		{[]string{"audit", "a.example", "-max-pages", "0"}, exitUsage, "at least 1"},
		{[]string{"audit", "a.example", "-timeout", "1ms"}, exitUsage, "at least 1s"},
		{[]string{"audit", "a.example", "-color", "red"}, exitError, "#1757ac"},
		{[]string{"audit", "a.example", "-logo", "none.png"}, exitError, "none.png"},
		{[]string{"audit", "a.example", "-ignore", "typo"}, exitError, `no check called "typo"`},
		{[]string{"audit", "ftp://a.example"}, exitError, "only http and https"},
		{[]string{"compare", "one.json"}, exitUsage, "compare <old.json>"},
		{[]string{"compare", "one.json", "two.json"}, exitError, "one.json"},
		{[]string{"demo", "extra"}, exitUsage, "demo [flags]"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			code, out, errOut := command(t, tt.args...)
			if code != tt.code || !strings.Contains(out+errOut, tt.says) {
				t.Errorf("code %d, want %d; output %q does not say %q", code, tt.code, out+errOut, tt.says)
			}
		})
	}
}

func TestRulesList(t *testing.T) {
	code, out, _ := command(t, "rules")
	if code != exitOK || !strings.Contains(out, "image-alt") || !strings.Contains(out, "Security (15% of the score)") {
		t.Errorf("code %d: %s", code, out)
	}
}

func TestAuditAndCompare(t *testing.T) {
	title := "<title>A small shop in a small town</title>"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, title+"<h1>Shop</h1>")
	}))
	defer server.Close()
	dir := t.TempDir()

	code, out, errOut := command(t, "audit", server.URL, "-rate", "20", "-out", dir, "-client", "Shop", "-fail-under", "101")
	if code != exitLowScore || !strings.Contains(errOut, "below 101") || !strings.Contains(out, "Report:") {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "127.0.0.1-*"))
	if len(files) != 2 {
		t.Fatalf("files = %v", files)
	}
	first := filepath.Join(dir, "first.json")
	if err := os.Rename(files[1], first); err != nil {
		t.Fatal(err)
	}

	title = ""
	if code, out, errOut := command(t, "audit", "-rate", "20", "-quiet", "-out", dir, server.URL); code != exitOK || out+errOut != "" {
		t.Fatalf("quiet run: code %d, out %q, err %q", code, out, errOut)
	}
	progress := filepath.Join(dir, "sub", "progress.html")
	code, out, errOut = command(t, "compare", first, files[1], "-html", progress)
	if code != exitOK || !strings.Contains(out, "New (1)") || !strings.Contains(out, "Pages without a title") {
		t.Errorf("compare: code %d, out %q, err %q", code, out, errOut)
	}
	if _, err := os.Stat(progress); err != nil {
		t.Error(err)
	}
}

func TestDemoAndMismatchedCompare(t *testing.T) {
	dir := t.TempDir()
	code, out, errOut := command(t, "demo", "-out", dir)
	if code != exitOK || !strings.Contains(out, "grade F") {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
	for _, name := range []string{"before.html", "before.json", "after.html", "after.json", "progress.html"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Size() == 0 {
			t.Errorf("%s: %v", name, err)
		}
	}

	data, err := os.ReadFile(filepath.Join(dir, "after.json"))
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.json")
	if err := os.WriteFile(other, bytes.Replace(data, []byte(`"site": "https://crumbandco.example/"`), []byte(`"site": "https://other.example/"`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := command(t, "compare", other, filepath.Join(dir, "after.json")); code != exitError || !strings.Contains(errOut, "different sites") {
		t.Errorf("code %d, err %q", code, errOut)
	}
	old := regexp.MustCompile(`"generated": "\d{4}`).ReplaceAll(data, []byte(`"generated": "2001`))
	if err := os.WriteFile(other, old, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := command(t, "compare", filepath.Join(dir, "after.json"), other); code != exitError || !strings.Contains(errOut, "older one first") {
		t.Errorf("code %d, err %q", code, errOut)
	}
}

func TestServeDemoStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan int)
	var out, errOut bytes.Buffer
	go func() { done <- run(ctx, []string{"demo", "-serve", "0"}, &out, &errOut) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case code := <-done:
		if code != exitOK || !strings.Contains(out.String(), "http://127.0.0.1:") {
			t.Errorf("code %d, out %q, err %q", code, out.String(), errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop")
	}
}

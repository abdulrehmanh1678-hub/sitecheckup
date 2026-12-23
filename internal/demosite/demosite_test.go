package demosite

import (
	"net/http"
	"testing"
)

// The demo must never touch a real website.
func TestTransportStaysHome(t *testing.T) {
	server, err := Start(false)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client := &http.Client{Transport: server.Transport}
	if resp, err := client.Get(server.URL); err != nil {
		t.Errorf("the demo site itself: %v", err)
	} else {
		resp.Body.Close()
	}
	if resp, err := client.Get("http://localhost/"); err == nil {
		resp.Body.Close()
		t.Error("the demo connected to a host outside .example")
	}
}

func TestPagesRender(t *testing.T) {
	for path := range titles {
		for _, fixed := range []bool{false, true} {
			if path == "/cakes" && !fixed {
				continue // slow on purpose; covered by the audit test
			}
			w := &recorder{header: http.Header{}}
			r, _ := http.NewRequest(http.MethodGet, "http://localhost"+path, nil)
			Handler(fixed).ServeHTTP(w, r)
			if w.status > 200 || w.size == 0 {
				t.Errorf("%s (fixed %v): status %d, %d bytes", path, fixed, w.status, w.size)
			}
		}
	}
}

type recorder struct {
	header       http.Header
	status, size int
}

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) WriteHeader(status int)      { r.status = status }
func (r *recorder) Write(p []byte) (int, error) { r.size += len(p); return len(p), nil }

package crawl

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxHops       = 10
	maxPageBytes  = 5 << 20
	maxRetryAfter = 30 * time.Second
)

// Hop is one step of a redirect chain.
type Hop struct {
	URL    string `json:"url"`
	Status int    `json:"status"`
}

// Response is the outcome of a request after following redirects.
type Response struct {
	URL    string // as requested
	Final  string // after redirects
	Hops   []Hop  // the redirects, empty when there were none
	Status int
	Header http.Header
	Body   []byte
	// Wire is the size of the body as sent, that is after compression.
	Wire int64
	// Wait is the time between sending the request and the first byte back.
	Wait time.Duration
	// CertExpires is when the site's certificate runs out; zero over http.
	CertExpires time.Time
	Err         error
}

// Failed reports whether the address is broken for a visitor. Pages that ask
// for a sign-in or turn bots away exist, so they do not count.
func (r *Response) Failed() bool {
	if r.Err != nil {
		return !errors.Is(r.Err, errRobots)
	}
	return r.Status >= 400 && !r.Unsure()
}

// Unsure reports whether the server refused to say. 999 is LinkedIn's answer
// to anything that is not a browser.
func (r *Response) Unsure() bool {
	switch r.Status {
	case 401, 403, 405, 406, 429, 451, 999:
		return true
	}
	return false
}

var (
	errRobots       = errors.New("robots.txt asks crawlers not to fetch this address")
	errTooManyHops  = errors.New("too many redirects")
	errRedirectLoop = errors.New("redirect loop")
)

type fetcher struct {
	client    *http.Client
	userAgent string
	interval  time.Duration

	mu    sync.Mutex
	gates map[string]*gate
}

// gate spaces out the requests to one host.
type gate struct {
	interval time.Duration
	next     time.Time
}

func newFetcher(opts Options) *fetcher {
	transport := opts.Transport
	if transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.DialContext = (&net.Dialer{Timeout: opts.Timeout}).DialContext
		t.MaxIdleConnsPerHost = opts.Workers
		transport = t
	}
	jar, _ := cookiejar.New(nil) // never fails without options
	f := &fetcher{
		client: &http.Client{
			Transport: transport,
			Timeout:   opts.Timeout,
			Jar:       jar, // some sites redirect for ever without cookies
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		userAgent: opts.UserAgent,
		gates:     map[string]*gate{},
	}
	if opts.Rate > 0 {
		f.interval = time.Duration(float64(time.Second) / opts.Rate)
	}
	return f
}

func (f *fetcher) gate(host string) *gate {
	host = strings.ToLower(host)
	g := f.gates[host]
	if g == nil {
		g = &gate{interval: f.interval}
		f.gates[host] = g
	}
	return g
}

// slowDown raises the pause for a host, never lowers it.
func (f *fetcher) slowDown(host string, interval time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if g := f.gate(host); interval > g.interval {
		g.interval = interval
	}
}

func (f *fetcher) wait(ctx context.Context, host string) error {
	f.mu.Lock()
	g := f.gate(host)
	now := time.Now()
	slot := g.next
	if slot.Before(now) {
		slot = now
	}
	g.next = slot.Add(g.interval)
	f.mu.Unlock()
	return sleep(ctx, time.Until(slot))
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// request describes one fetch.
type request struct {
	method string
	url    string
	// allow is asked before every hop; nil allows everything.
	allow func(context.Context, *url.URL) bool
	// keep decides from the headers whether the body is worth keeping.
	keep func(http.Header) bool
	// measure reads and counts a body that is not kept.
	measure bool
}

// do sends a request and follows redirects itself, so every hop is recorded,
// rate limited and checked against robots.txt.
func (f *fetcher) do(ctx context.Context, req request) *Response {
	out := &Response{URL: req.url, Final: req.url}
	seen := map[string]bool{}
	current := req.url
	for {
		u, err := url.Parse(current)
		if err != nil {
			out.Err = err
			return out
		}
		if seen[current] {
			out.Err = errRedirectLoop
			return out
		}
		seen[current] = true
		if req.allow != nil && !req.allow(ctx, u) {
			out.Err = errRobots
			return out
		}

		next, err := f.once(ctx, u, req, out)
		if err != nil {
			out.Err = err
			return out
		}
		if next == "" {
			return out
		}
		out.Hops = append(out.Hops, Hop{URL: current, Status: out.Status})
		if len(out.Hops) > maxHops {
			out.Err = errTooManyHops
			return out
		}
		current = next
		out.Final = next
	}
}

// once sends a single request, trying a second time after a network error or
// when the server asks for a pause. It returns the next address on a redirect.
func (f *fetcher) once(ctx context.Context, u *url.URL, req request, out *Response) (string, error) {
	for attempt := 0; ; attempt++ {
		if err := f.wait(ctx, u.Host); err != nil {
			return "", err
		}
		next, retryAfter, err := f.send(ctx, u, req, out)
		if attempt > 0 || ctx.Err() != nil {
			return next, err
		}
		switch {
		case err != nil && !permanent(err):
			if sleep(ctx, 500*time.Millisecond) != nil {
				return "", err
			}
		case err == nil && retryAfter > 0:
			f.slowDown(u.Host, 2*f.interval)
			if err := sleep(ctx, retryAfter); err != nil {
				return "", err
			}
		default:
			return next, err
		}
	}
}

func (f *fetcher) send(ctx context.Context, u *url.URL, req request, out *Response) (next string, retryAfter time.Duration, err error) {
	var sent, first time.Time
	trace := &httptrace.ClientTrace{
		WroteRequest:         func(httptrace.WroteRequestInfo) { sent = time.Now() },
		GotFirstResponseByte: func() { first = time.Now() },
	}
	r, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), req.method, u.String(), nil)
	if err != nil {
		return "", 0, err
	}
	r.Header.Set("User-Agent", f.userAgent)
	r.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	r.Header.Set("Accept-Language", "en;q=0.9,*;q=0.5")
	// Asking by hand stops net/http from unpacking the body silently, which
	// would hide whether the server compresses at all.
	r.Header.Set("Accept-Encoding", "gzip")

	started := time.Now()
	resp, err := f.client.Do(r)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()

	out.Status, out.Header, out.Body, out.Wire = resp.StatusCode, resp.Header, nil, resp.ContentLength
	out.Wait = time.Since(started)
	if !sent.IsZero() && first.After(sent) {
		out.Wait = first.Sub(sent)
	}

	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		out.CertExpires = resp.TLS.PeerCertificates[0].NotAfter
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
			return "", min(time.Duration(s)*time.Second, maxRetryAfter), nil
		}
	}
	if location := resp.Header.Get("Location"); location != "" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		target, err := u.Parse(location)
		if err != nil {
			return "", 0, fmt.Errorf("redirect to an invalid address: %w", err)
		}
		if target.Scheme != "http" && target.Scheme != "https" {
			return "", 0, fmt.Errorf("redirect to a %q address", target.Scheme)
		}
		target.Fragment = ""
		return target.String(), 0, nil
	}
	if req.method == http.MethodHead {
		return "", 0, nil
	}
	return "", 0, readBody(resp, req, out)
}

func readBody(resp *http.Response, req request, out *Response) error {
	keep := req.keep != nil && req.keep(resp.Header)
	if !keep && !req.measure {
		return nil
	}
	wire := &countingReader{r: resp.Body}
	var body io.Reader = wire
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") && keep {
		unzipped, err := gzip.NewReader(wire)
		if err != nil {
			return fmt.Errorf("unreadable gzip body: %w", err)
		}
		body = unzipped
	}
	if !keep {
		_, err := io.Copy(io.Discard, io.LimitReader(body, 4*maxPageBytes))
		out.Wire = wire.n
		return err
	}
	data, err := io.ReadAll(io.LimitReader(body, maxPageBytes))
	out.Body, out.Wire = data, wire.n
	return err
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// permanent errors will not go away on a second try.
func permanent(err error) bool {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	return errors.As(err, &dns) && dns.IsNotFound || errors.As(err, &cert)
}

// Explain turns a network error into words a client can read.
func Explain(err error) string {
	var dns *net.DNSError
	var host x509.HostnameError
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var timeout net.Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errRobots), errors.Is(err, errTooManyHops), errors.Is(err, errRedirectLoop):
		return err.Error()
	case errors.As(err, &dns):
		return "the domain name was not found"
	case errors.As(err, &host):
		return "the security certificate is for a different domain"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "the security certificate has expired"
	case errors.As(err, &unknown), errors.As(err, &invalid):
		return "the security certificate is not trusted"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "the server took too long to answer"
	}
	var wrapped *url.Error
	if errors.As(err, &wrapped) {
		err = wrapped.Err
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return "could not connect to the server"
	}
	return err.Error()
}

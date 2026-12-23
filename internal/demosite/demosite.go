// Package demosite serves a made-up bakery website for demos and tests. It
// comes in two versions: one full of common mistakes, and the same site after
// they were fixed.
//
// The site answers to names under .example, a suffix reserved for
// documentation, and its transport refuses to connect anywhere else. Nothing
// here can reach a real website.
package demosite

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"embed"
	"fmt"
	"html/template"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"math/big"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Host is the made-up domain of the bakery.
const Host = "crumbandco.example"

//go:embed pages/*.html
var files embed.FS

var pages = template.Must(template.ParseFS(files, "pages/*.html"))

// titles are the good titles, used by the fixed site.
var titles = map[string]string{
	"/":          "Fresh sourdough and cakes | Crumb & Co.",
	"/breads":    "Sourdough, rye and focaccia | Crumb & Co.",
	"/cakes":     "Celebration cakes to order | Crumb & Co.",
	"/about":     "The bakers behind the bread | Crumb & Co.",
	"/contact":   "Find us and opening hours | Crumb & Co.",
	"/order":     "Order bread online | Crumb & Co.",
	"/wholesale": "Bread for cafés and restaurants | Crumb & Co.",
}

// SlowPage is how long the broken site takes to answer for /cakes.
const SlowPage = 900 * time.Millisecond

// Handler serves the site. With fixed set, the mistakes are gone.
func Handler(fixed bool) http.Handler {
	return &site{fixed: fixed}
}

type site struct{ fixed bool }

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		name = r.Host
	}
	switch name {
	case "harbourmill.example":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><title>Harbour Mill</title><h1>Harbour Mill</h1>")
		return
	case "oldfriends.example", "maps.example":
		http.NotFound(w, r)
		return
	}
	if s.fixed {
		if r.TLS == nil && name == Host {
			http.Redirect(w, r, "https://"+Host+r.URL.RequestURI(), http.StatusMovedPermanently)
			return
		}
		s.serveFixed(w, r)
		return
	}
	s.serveBroken(w, r)
}

func (s *site) serveBroken(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Server", "Apache/2.4.29 (Ubuntu)")
	h.Set("X-Powered-By", "PHP/7.2.24")
	switch r.URL.Path {
	case "/robots.txt":
		write(w, "text/plain", "User-agent: *\nDisallow: /admin\n\nSitemap: https://"+Host+"/sitemap.xml\n")
	case "/sitemap.xml":
		s.sitemap(w, "/", "/breads", "/cakes", "/about", "/contact", "/wholesale", "/christmas-menu")
	case "/style.css":
		write(w, "text/css", stylesheet+strings.Repeat("/* rules left over from the old theme */\n", 900))
	case "/menu.js":
		write(w, "text/javascript", script+strings.Repeat("// left over from the old menu plugin\n", 1200))
	case "/img/hero.png":
		h.Set("Content-Type", "image/png")
		serveBytes(w, r, heavyPNG())
	case "/team":
		http.Redirect(w, r, "/people", http.StatusFound)
	case "/people":
		http.Redirect(w, r, "/about", http.StatusFound)
	case "/cakes":
		time.Sleep(SlowPage)
		s.page(w, r)
	case "/":
		http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: "demo", Path: "/"})
		s.page(w, r)
	default:
		s.common(w, r)
	}
}

func (s *site) serveFixed(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Strict-Transport-Security", "max-age=31536000")
	h.Set("Content-Security-Policy", "default-src 'self'; frame-src https://maps.example; frame-ancestors 'self'")
	h.Set("X-Content-Type-Options", "nosniff")
	if strings.HasPrefix(r.URL.Path, "/img/") || strings.HasPrefix(r.URL.Path, "/style") || strings.HasPrefix(r.URL.Path, "/menu") {
		h.Set("Cache-Control", "public, max-age=31536000")
	}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && !strings.HasSuffix(r.URL.Path, ".jpg") {
		h.Set("Content-Encoding", "gzip")
		h.Set("Vary", "Accept-Encoding")
		zw := gzip.NewWriter(w)
		defer zw.Close()
		w = &gzipWriter{ResponseWriter: w, zw: zw}
	}
	switch r.URL.Path {
	case "/robots.txt":
		write(w, "text/plain", "User-agent: *\nDisallow: /admin\n\nSitemap: https://"+Host+"/sitemap.xml\n")
	case "/sitemap.xml":
		s.sitemap(w, "/", "/breads", "/cakes", "/about", "/contact", "/order", "/wholesale")
	case "/style.css":
		write(w, "text/css", stylesheet)
	case "/menu.js":
		write(w, "text/javascript", script)
	case "/":
		http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: "demo", Path: "/", Secure: r.TLS != nil, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		s.page(w, r)
	default:
		s.common(w, r)
	}
}

// common serves what is the same in both versions.
func (s *site) common(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/img/logo.svg":
		write(w, "image/svg+xml", logo)
	case "/img/loaf.jpg", "/img/rye.jpg", "/img/tin.jpg", "/img/basket.jpg":
		w.Header().Set("Content-Type", "image/jpeg")
		serveBytes(w, r, lightJPEG(r.URL.Path))
	default:
		s.page(w, r)
	}
}

func (s *site) page(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index"
	}
	title, ok := titles[r.URL.Path]
	if !ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, "<!doctype html><title>Not found</title><h1>Not found</h1>")
		return
	}
	var out bytes.Buffer
	err := pages.ExecuteTemplate(&out, name+".html", struct {
		Fixed       bool
		Title, Path string
	}{s.fixed, title, r.URL.Path})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	write(w, "text/html; charset=utf-8", out.String())
}

func (s *site) sitemap(w http.ResponseWriter, paths ...string) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, p := range paths {
		fmt.Fprintf(&b, "  <url><loc>https://%s%s</loc></url>\n", Host, p)
	}
	b.WriteString("</urlset>\n")
	write(w, "application/xml", b.String())
}

func write(w http.ResponseWriter, contentType, body string) {
	w.Header().Set("Content-Type", contentType)
	_, _ = io.WriteString(w, body)
}

func serveBytes(w http.ResponseWriter, r *http.Request, data []byte) {
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

type gzipWriter struct {
	http.ResponseWriter
	zw *gzip.Writer
}

func (g *gzipWriter) Write(p []byte) (int, error) { return g.zw.Write(p) }

// heavyPNG is a picture straight from the camera: grainy and far too big.
var heavyPNG = sync.OnceValue(func() []byte {
	const w, h = 1100, 740
	rng := mathrand.New(mathrand.NewPCG(1, 2))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			grain := rng.IntN(64)
			img.Set(x, y, color.RGBA{uint8(150 + grain - y/12), uint8(96 + grain - y/14), uint8(48 + rng.IntN(48)), 255})
		}
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img) // writing to memory cannot fail
	return out.Bytes()
})

var lightCache sync.Map

func lightJPEG(name string) []byte {
	if data, ok := lightCache.Load(name); ok {
		return data.([]byte)
	}
	const w, h = 640, 420
	shade := uint8(len(name) * 5)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			dx, dy := x-w/2, y-h/2
			c := color.RGBA{244, 236, 222, 255}
			if dx*dx*2+dy*dy*5 < 120000 {
				c = color.RGBA{196 - shade/2, 142 - shade/2, 84, 255}
			}
			img.Set(x, y, c)
		}
	}
	var out bytes.Buffer
	_ = jpeg.Encode(&out, img, &jpeg.Options{Quality: 80})
	lightCache.Store(name, out.Bytes())
	return out.Bytes()
}

const stylesheet = `body { font: 1.1rem/1.6 Georgia, serif; color: #33261a; background: #fffaf2; margin: 0 }
header, main, footer { max-width: 44rem; margin: 0 auto; padding: 1rem }
header { display: flex; align-items: center; gap: 1.5rem }
nav { display: flex; flex-wrap: wrap; gap: 1rem }
a { color: #8a3b12 }
main img { max-width: 100%; height: auto; border-radius: 8px }
label { display: inline-block; min-width: 8rem }
input, select, textarea, button { font: inherit; padding: .4rem .6rem }
footer { font-size: .9rem; border-top: 1px solid #e6d8c3 }
`

const script = `document.querySelectorAll("nav a").forEach(function (link) {
  if (link.pathname === location.pathname) link.setAttribute("aria-current", "page");
});
`

const logo = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 48" width="48" height="48"><circle cx="24" cy="24" r="22" fill="#8a3b12"/><path d="M12 28c0-9 5-14 12-14s12 5 12 14z" fill="#fffaf2"/></svg>`

// Server is a running copy of the site, reachable only through Transport.
type Server struct {
	URL       string
	Transport http.RoundTripper
	servers   []*http.Server
}

// Start serves the site over both http and https on this computer.
func Start(fixed bool) (*Server, error) {
	certificate, pool, err := selfSigned()
	if err != nil {
		return nil, err
	}
	plain, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	secure, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		plain.Close()
		return nil, err
	}
	out := &Server{URL: "https://" + Host + "/"}
	serve := func(l net.Listener) {
		server := &http.Server{
			Handler:           Handler(fixed),
			ReadHeaderTimeout: 10 * time.Second,
			ErrorLog:          log.New(io.Discard, "", 0),
		}
		out.servers = append(out.servers, server)
		go func() { _ = server.Serve(l) }() // ends when Close is called
	}
	serve(plain)
	serve(tls.NewListener(secure, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12}))

	out.Transport = &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if !strings.HasSuffix(host, ".example") {
				return nil, fmt.Errorf("the demo does not connect to %s", host)
			}
			to := secure.Addr().String()
			if port == "80" {
				to = plain.Addr().String()
			}
			return (&net.Dialer{}).DialContext(ctx, network, to)
		},
	}
	return out, nil
}

// Close stops the site.
func (s *Server) Close() {
	for _, server := range s.servers {
		_ = server.Close()
	}
}

func selfSigned() (tls.Certificate, *x509.CertPool, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "sitecheckup demo"},
		DNSNames:              []string{Host, "harbourmill.example", "oldfriends.example", "maps.example"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(180 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool, nil
}

package crawl

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	maxSitemaps    = 6
	maxSitemapURLs = 5000
)

// Sitemap is what the site's sitemap files list.
type Sitemap struct {
	Found bool
	Files []string // the sitemap files that were read
	URLs  []string // pages on this site, in order, without duplicates
}

// Lists reports whether the sitemap names the page with this key.
func (s *Sitemap) Lists(key string) bool {
	for _, u := range s.URLs {
		if Key(u) == key {
			return true
		}
	}
	return false
}

type sitemapXML struct {
	URLs  []sitemapEntry `xml:"url"`
	Files []sitemapEntry `xml:"sitemap"`
}

type sitemapEntry struct {
	Loc string `xml:"loc"`
}

func (c *crawler) loadSitemap(ctx context.Context, declared []string) Sitemap {
	queue := declared
	if len(queue) == 0 {
		queue = []string{origin(c.site) + "/sitemap.xml"}
	}
	var out Sitemap
	seenFile, seenURL := map[string]bool{}, map[string]bool{}
	for len(queue) > 0 && len(seenFile) < maxSitemaps {
		file := queue[0]
		queue = queue[1:]
		u, err := c.site.Parse(strings.TrimSpace(file))
		if err != nil || seenFile[u.String()] || !sameSite(u.Host, c.site.Host) {
			continue
		}
		seenFile[u.String()] = true
		resp := c.fetch.do(ctx, request{method: http.MethodGet, url: u.String(), allow: c.allowed, keep: always})
		if resp.Err != nil || resp.Status != http.StatusOK {
			continue
		}
		parsed, err := parseSitemap(resp.Body)
		if err != nil {
			continue
		}
		out.Found = true
		out.Files = append(out.Files, u.String())
		for _, f := range parsed.Files {
			queue = append(queue, f.Loc)
		}
		for _, entry := range parsed.URLs {
			page, err := url.Parse(strings.TrimSpace(entry.Loc))
			if err != nil || !sameSite(page.Host, c.site.Host) || len(out.URLs) >= maxSitemapURLs {
				continue
			}
			if key := keyOf(page); !seenURL[key] {
				seenURL[key] = true
				out.URLs = append(out.URLs, page.String())
			}
		}
	}
	return out
}

func parseSitemap(body []byte) (*sitemapXML, error) {
	if bytes.HasPrefix(body, []byte{0x1f, 0x8b}) { // sitemap.xml.gz
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if body, err = io.ReadAll(io.LimitReader(zr, 10*maxPageBytes)); err != nil {
			return nil, err
		}
	}
	var out struct {
		XMLName xml.Name
		sitemapXML
	}
	if err := xml.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if out.XMLName.Local != "urlset" && out.XMLName.Local != "sitemapindex" {
		return nil, xml.UnmarshalError("not a sitemap: <" + out.XMLName.Local + ">")
	}
	return &out.sitemapXML, nil
}

func always(http.Header) bool { return true }

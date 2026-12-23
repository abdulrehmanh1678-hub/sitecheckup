package robots

import (
	"net/url"
	"testing"
	"time"
)

func allowed(t *testing.T, p *Policy, path string) bool {
	t.Helper()
	u, err := url.Parse("https://shop.example" + path)
	if err != nil {
		t.Fatal(err)
	}
	return p.Allowed(u)
}

func TestAllowed(t *testing.T) {
	tests := []struct {
		name, robots, path string
		want               bool
	}{
		{"empty file", "", "/anything", true},
		{"empty disallow allows all", "User-agent: *\nDisallow:", "/x", true},
		{"disallow everything", "User-agent: *\nDisallow: /", "/x", false},
		{"disallow everything covers the bare host", "User-agent: *\nDisallow: /", "", false},
		{"robots.txt is always allowed", "User-agent: *\nDisallow: /", "/robots.txt", true},
		{"prefix match", "User-agent: *\nDisallow: /admin", "/admin/users", false},
		{"prefix is not substring", "User-agent: *\nDisallow: /admin", "/my/admin", true},
		{"longest rule wins", "User-agent: *\nDisallow: /shop\nAllow: /shop/public", "/shop/public/1", true},
		{"longest rule wins in any order", "User-agent: *\nAllow: /shop/public\nDisallow: /shop", "/shop/secret", false},
		{"allow beats disallow on a tie", "User-agent: *\nDisallow: /a\nAllow: /a", "/a", true},
		{"wildcard", "User-agent: *\nDisallow: /*.pdf", "/files/menu.pdf?v=2", false},
		{"end anchor matches", "User-agent: *\nDisallow: /*.pdf$", "/files/menu.pdf", false},
		{"end anchor rejects a longer path", "User-agent: *\nDisallow: /*.pdf$", "/files/menu.pdf?v=2", true},
		{"two wildcards", "User-agent: *\nDisallow: /*/private/*/x", "/a/private/b/x", false},
		{"query string", "User-agent: *\nDisallow: /*?sort=", "/shop?sort=price", false},
		{"percent encoding is normalised", "User-agent: *\nDisallow: /%7ejoe", "/~joe/", false},
		{"encoded slash stays distinct", "User-agent: *\nDisallow: /a%2Fb", "/a/b", true},
		{"non-ASCII path", "User-agent: *\nDisallow: /café", "/caf%C3%A9/menu", false},
		{"own group replaces the wildcard group", "User-agent: *\nDisallow: /\n\nUser-agent: SiteCheckup\nDisallow: /tmp", "/page", true},
		{"other bots' groups are ignored", "User-agent: otherbot\nDisallow: /", "/page", true},
		{"grouped agents share rules", "User-agent: otherbot\nUser-agent: sitecheckup\nDisallow: /x", "/x", false},
		{"comments and junk lines", "# hi\nnonsense\nUser-agent: * # all\nDisallow: /x # no", "/x", false},
		{"windows line ends and BOM", "\xef\xbb\xbfUser-agent: *\r\nDisallow: /x\r\n", "/x", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := allowed(t, Parse([]byte(tt.robots), "sitecheckup"), tt.path); got != tt.want {
				t.Errorf("Allowed(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

func TestFixedPolicies(t *testing.T) {
	if !allowed(t, AllowAll(), "/x") {
		t.Error("AllowAll refused a path")
	}
	if allowed(t, DisallowAll(), "/x") {
		t.Error("DisallowAll allowed a path")
	}
}

func TestCrawlDelayAndSitemaps(t *testing.T) {
	p := Parse([]byte("Sitemap: https://a.example/one.xml\nUser-agent: *\nCrawl-delay: 1.5\nSitemap: https://a.example/two.xml"), "sitecheckup")
	if p.CrawlDelay != 1500*time.Millisecond {
		t.Errorf("CrawlDelay = %v", p.CrawlDelay)
	}
	if len(p.Sitemaps) != 2 || p.Sitemaps[0] != "https://a.example/one.xml" {
		t.Errorf("Sitemaps = %v", p.Sitemaps)
	}
	for in, want := range map[string]time.Duration{
		"99999999999999": maxCrawlDelay, "-4": 0, "soon": 0, "NaN": 0,
	} {
		if got := Parse([]byte("User-agent: *\nCrawl-delay: "+in), "x").CrawlDelay; got != want {
			t.Errorf("Crawl-delay %q = %v, want %v", in, got, want)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("User-agent: *\nDisallow: /a*b$", "/a/b")
	f.Add("User-agent: *\nDisallow: /%zz%4", "/%25")
	f.Fuzz(func(t *testing.T, body, path string) {
		Parse([]byte(body), "sitecheckup").Allowed(&url.URL{Path: path})
	})
}

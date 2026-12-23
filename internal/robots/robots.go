// Package robots parses robots.txt files and answers whether a path may be
// fetched, following RFC 9309: the most specific matching rule wins, and an
// allow rule beats a disallow rule of the same length.
package robots

import (
	"bufio"
	"bytes"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxCrawlDelay stops a typo such as "Crawl-delay: 86400" from hanging a run.
const maxCrawlDelay = 30 * time.Second

// Policy is what one robots.txt file says to one user agent.
type Policy struct {
	rules       []rule
	disallowAll bool

	// CrawlDelay is the pause the site asks for between requests, if any.
	CrawlDelay time.Duration
	// Sitemaps lists every Sitemap line, whichever group it appears near.
	Sitemaps []string
}

type rule struct {
	allow   bool
	pattern string
}

// AllowAll is the policy for a site with no robots.txt.
func AllowAll() *Policy { return &Policy{} }

// DisallowAll is the policy when robots.txt could not be read because of a
// server error. RFC 9309 says to assume nothing may be crawled.
func DisallowAll() *Policy { return &Policy{disallowAll: true} }

// Parse reads a robots.txt body and keeps the rules that apply to agent, which
// is a bare product token such as "sitecheckup".
func Parse(body []byte, agent string) *Policy {
	agent = strings.ToLower(agent)
	policy := &Policy{}

	type group struct {
		rules []rule
		delay time.Duration
	}
	var specific, wildcard group
	var haveSpecific bool

	// Which groups the current lines belong to. Consecutive User-agent lines
	// share one group; the first rule line ends the list of agents.
	var inSpecific, inWildcard, readingAgents bool

	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line, _, _ := strings.Cut(scanner.Text(), "#")
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)

		switch key {
		case "user-agent":
			if !readingAgents {
				inSpecific, inWildcard, readingAgents = false, false, true
			}
			switch strings.ToLower(value) {
			case "*":
				inWildcard = true
			case agent:
				inSpecific, haveSpecific = true, true
			}
		case "allow", "disallow":
			readingAgents = false
			if value == "" {
				continue // "Disallow:" with no path allows everything
			}
			r := rule{allow: key == "allow", pattern: normalise(value)}
			if inSpecific {
				specific.rules = append(specific.rules, r)
			}
			if inWildcard {
				wildcard.rules = append(wildcard.rules, r)
			}
		case "crawl-delay":
			readingAgents = false
			seconds, err := strconv.ParseFloat(value, 64)
			if err != nil || !(seconds > 0) {
				continue
			}
			delay := maxCrawlDelay
			if seconds < maxCrawlDelay.Seconds() {
				delay = time.Duration(seconds * float64(time.Second))
			}
			if inSpecific {
				specific.delay = delay
			}
			if inWildcard {
				wildcard.delay = delay
			}
		case "sitemap":
			policy.Sitemaps = append(policy.Sitemaps, value)
		}
	}

	chosen := wildcard
	if haveSpecific {
		chosen = specific
	}
	policy.rules = chosen.rules
	policy.CrawlDelay = chosen.delay
	return policy
}

// Allowed reports whether u may be fetched.
func (p *Policy) Allowed(u *url.URL) bool {
	if p.disallowAll {
		return false
	}
	target := u.EscapedPath()
	if target == "" {
		target = "/"
	}
	if target == "/robots.txt" {
		return true
	}
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	target = normalise(target)

	allowed, longest := true, -1
	for _, r := range p.rules {
		if !matches(r.pattern, target) {
			continue
		}
		if n := len(r.pattern); n > longest || (n == longest && r.allow) {
			allowed, longest = r.allow, n
		}
	}
	return allowed
}

// matches reports whether pattern matches a prefix of target. "*" stands for
// any run of characters and a final "$" anchors the pattern to the end.
func matches(pattern, target string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	pattern = strings.TrimSuffix(pattern, "$")
	parts := strings.Split(pattern, "*")

	if !strings.HasPrefix(target, parts[0]) {
		return false
	}
	rest := target[len(parts[0]):]
	if len(parts) == 1 {
		return !anchored || rest == ""
	}
	last := len(parts) - 1
	for _, part := range parts[1:last] {
		i := strings.Index(rest, part)
		if i < 0 {
			return false
		}
		rest = rest[i+len(part):]
	}
	if anchored {
		return strings.HasSuffix(rest, parts[last])
	}
	return strings.Contains(rest, parts[last])
}

// normalise makes percent-encoding comparable: "%7e" and "~" are the same
// path, while an encoded "/" must stay encoded.
func normalise(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				if unreserved(byte(v)) {
					b.WriteByte(byte(v))
				} else {
					b.WriteString(strings.ToUpper(s[i : i+3]))
				}
				i += 2
				continue
			}
		}
		if c >= 0x80 {
			const hex = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func unreserved(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '-' || c == '.' || c == '_' || c == '~'
}

package crawl

import (
	"net/url"
	"path"
	"strings"
)

// trackingParams only label where a visitor came from. Two addresses that
// differ in nothing else are the same page.
var trackingParams = map[string]bool{
	"fbclid": true, "gclid": true, "msclkid": true, "mc_cid": true, "mc_eid": true, "igshid": true,
}

// Key is the form of an address used to recognise a page already seen: lower
// case host, no default port, no fragment, no tracking parameters.
func Key(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return keyOf(u)
}

func keyOf(in *url.URL) string {
	u := *in
	u.Fragment, u.RawFragment = "", ""
	u.User = nil
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "http" {
		u.Host = strings.TrimSuffix(u.Host, ":80")
	}
	if u.Scheme == "https" {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if u.RawQuery != "" {
		var kept []string
		for _, part := range strings.Split(u.RawQuery, "&") {
			name, _, _ := strings.Cut(part, "=")
			name = strings.ToLower(name)
			if part == "" || strings.HasPrefix(name, "utm_") || trackingParams[name] {
				continue
			}
			kept = append(kept, part)
		}
		u.RawQuery = strings.Join(kept, "&")
	}
	u.ForceQuery = false
	return u.String()
}

// sameSite treats www.shop.example and shop.example as one site.
func sameSite(a, b string) bool {
	return strings.TrimPrefix(strings.ToLower(a), "www.") == strings.TrimPrefix(strings.ToLower(b), "www.")
}

func origin(u *url.URL) string { return strings.ToLower(u.Scheme + "://" + u.Host) }

// notPages are file types that are checked like any other link but never
// fetched as a page, so a folder of PDFs does not use up the page budget.
var notPages = map[string]bool{
	".pdf": true, ".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".avif": true,
	".svg": true, ".ico": true, ".css": true, ".js": true, ".json": true, ".xml": true, ".txt": true,
	".zip": true, ".gz": true, ".rar": true, ".7z": true, ".dmg": true, ".exe": true, ".apk": true,
	".mp3": true, ".mp4": true, ".mov": true, ".avi": true, ".webm": true, ".wav": true,
	".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true, ".csv": true,
	".woff": true, ".woff2": true, ".ttf": true, ".ics": true, ".epub": true,
}

func looksLikePage(u *url.URL) bool { return !notPages[strings.ToLower(path.Ext(u.Path))] }

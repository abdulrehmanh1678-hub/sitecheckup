package audit

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/crawl"
)

// The limits behind the checks that measure something.
const (
	minTitle, maxTitle             = 10, 60
	minDescription, maxDescription = 50, 160
	minWords                       = 100
	maxPageBytes                   = 2_000_000
	maxImageBytes                  = 300_000
	minCompressBytes               = 1_400 // fits in one network packet anyway
	maxWait                        = 800 * time.Millisecond
	certWarning                    = 21 * 24 * time.Hour
)

// Lookup finds a rule by its ID.
func Lookup(id string) *Rule {
	for i := range Rules {
		if Rules[i].ID == id {
			return &Rules[i]
		}
	}
	return nil
}

func overHTTPS(s *crawl.Site) bool { return strings.HasPrefix(s.Start, "https:") }

// Rules lists every check in the order they are run.
var Rules []Rule

func init() {
	Rules = append(Rules, seoRules...)
	Rules = append(Rules, linkRules...)
	Rules = append(Rules, accessibilityRules...)
	Rules = append(Rules, speedRules...)
	Rules = append(Rules, securityRules...)
}

var seoRules = []Rule{
	{
		ID: "title-missing", Category: SEO, Severity: High,
		Title: "Pages without a title",
		Good:  "Every page has a title",
		Why:   "The title is the blue link people click in search results and the name on the browser tab. Without one, a search engine makes something up.",
		Fix:   "Give each page a title of up to 60 characters that names the page first and the business second.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if title(p) == "" {
					add(p, "", "")
				}
			}
		},
	},
	{
		ID: "title-length", Category: SEO, Severity: Low,
		Title: "Titles that are too short or too long",
		Good:  "Titles are a sensible length",
		Why:   "Search results cut titles off at around 60 characters, and a one-word title gives people little reason to click.",
		Fix:   fmt.Sprintf("Aim for %d to %d characters.", minTitle, maxTitle),
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if n := utf8.RuneCountInString(title(p)); n > 0 && indexable(p) && (n < minTitle || n > maxTitle) {
					add(p, fmt.Sprintf("%q is %s long", title(p), plural(n, "character", "characters")), "")
				}
			}
		},
	},
	{
		ID: "title-duplicate", Category: SEO, Severity: Medium,
		Title: "Different pages share the same title",
		Good:  "Every page has its own title",
		Why:   "When pages share a title, search engines cannot tell which one answers a search and may show the wrong one.",
		Fix:   "Rewrite the titles so each one says what is different about its page.",
		check: func(s *crawl.Site, add addFunc) { duplicates(s, title, add) },
	},
	{
		ID: "description-missing", Category: SEO, Severity: Medium,
		Title: "Pages without a description",
		Good:  "Every page has a description",
		Why:   "The description is the short text under the link in search results. It is free advertising, and without it the page shows whatever text comes first.",
		Fix:   `Add <meta name="description" content="..."> with one or two sentences about what the visitor will find.`,
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if description(p) == "" && indexable(p) {
					add(p, "", "")
				}
			}
		},
	},
	{
		ID: "description-length", Category: SEO, Severity: Low,
		Title: "Descriptions that are too short or too long",
		Good:  "Descriptions are a sensible length",
		Why:   "Search results show about 160 characters. Longer text is cut off, and very short text is often ignored.",
		Fix:   fmt.Sprintf("Aim for %d to %d characters.", minDescription, maxDescription),
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if n := utf8.RuneCountInString(description(p)); n > 0 && indexable(p) && (n < minDescription || n > maxDescription) {
					add(p, fmt.Sprintf("The description is %s long", plural(n, "character", "characters")), "")
				}
			}
		},
	},
	{
		ID: "description-duplicate", Category: SEO, Severity: Low,
		Title: "Different pages share the same description",
		Good:  "Every page has its own description",
		Why:   "Repeated descriptions make a site's search results look alike, so people cannot see which page they want.",
		Fix:   "Write a separate description for each page.",
		check: func(s *crawl.Site, add addFunc) { duplicates(s, description, add) },
	},
	{
		ID: "h1-missing", Category: SEO, Severity: Medium, content: true,
		Title: "Pages without a main heading",
		Good:  "Every page has a main heading",
		Why:   "The main heading tells visitors, search engines and screen readers what the page is about.",
		Fix:   "Put the page's name in one <h1> near the top.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if len(mainHeadings(p)) == 0 && !p.Doc.ScriptBuilt {
					add(p, "", "")
				}
			}
		},
	},
	{
		ID: "h1-multiple", Category: SEO, Severity: Low, content: true,
		Title: "Pages with several main headings",
		Good:  "No page has more than one main heading",
		Why:   "Several main headings blur what the page is about.",
		Fix:   "Keep the most important <h1> and make the others <h2>.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if h := mainHeadings(p); len(h) > 1 {
					add(p, fmt.Sprintf("%d main headings: %s", len(h), quoted(h, 3)), "")
				}
			}
		},
	},
	{
		ID: "noindex", Category: SEO, Severity: Medium,
		Title: "Pages hidden from search engines",
		Good:  "No page asks search engines to stay away",
		Why:   "These pages carry a noindex instruction and will never appear in search results. That is right for a thank-you page and a costly mistake on a sales page.",
		Fix:   "Check each page listed. If people should find it, remove the noindex instruction.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if indexable(p) {
					continue
				}
				detail := ""
				if s.Sitemap.Lists(p.Key) {
					detail = "The sitemap lists this page, so the site is sending mixed signals"
				}
				add(p, detail, "")
			}
		},
	},
	{
		ID: "canonical-wrong", Category: SEO, Severity: Medium,
		Title: "Canonical links that point to the wrong place",
		Good:  "Canonical links point to working pages",
		Why:   "A canonical link tells search engines which copy of a page to list. If it points to a broken page or another site, this page can drop out of the results.",
		Fix:   "Point the canonical link at the page's own full address, or at the working page it is a copy of.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if len(p.Doc.Canonicals) > 1 {
					add(p, "The page has more than one canonical link", "")
					continue
				}
				for _, c := range p.Doc.Canonicals {
					if host(c) != host(s.Start) {
						add(p, "The canonical link goes to another site: "+c, "")
					} else if r := s.Checks[crawl.Key(c)]; r != nil && r.Failed() {
						add(p, fmt.Sprintf("The canonical link goes to %s, which %s", Short(s.Start, c), outcome(r)), "")
					}
				}
			}
		},
	},
	{
		ID: "canonical-missing", Category: SEO, Severity: Low,
		Title: "Pages without a canonical link",
		Good:  "Pages name their canonical address",
		Why:   "The same page can be reached by several addresses. A canonical link tells search engines which one counts, so the ranking is not split.",
		Fix:   `Add <link rel="canonical" href="..."> with the page's own full address.`,
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if len(p.Doc.Canonicals) == 0 && indexable(p) {
					add(p, "", "")
				}
			}
		},
	},
	{
		ID: "sitemap-missing", Category: SEO, Severity: Medium,
		Title: "No sitemap",
		Good:  "The site has a sitemap",
		Why:   "A sitemap is a list of pages that helps search engines find everything, new pages above all.",
		Fix:   "Publish /sitemap.xml and name it in robots.txt. Most website builders can do this for you.",
		check: func(s *crawl.Site, add addFunc) {
			if !s.Sitemap.Found {
				add(nil, "No readable sitemap was found at /sitemap.xml or in robots.txt", "")
			}
		},
	},
	{
		ID: "sitemap-stale", Category: SEO, Severity: Medium,
		Title:   "The sitemap lists pages that do not work",
		Good:    "Sitemap pages that were checked all work",
		Why:     "Search engines lose trust in a sitemap that sends them to missing or moved pages.",
		Fix:     "Remove the addresses below from the sitemap or replace them with the pages' new addresses.",
		applies: func(s *crawl.Site) bool { return s.Sitemap.Found },
		check: func(s *crawl.Site, add addFunc) {
			for _, address := range s.Sitemap.URLs {
				r := s.Checks[crawl.Key(address)]
				if r != nil && (r.Failed() || len(r.Hops) > 0) {
					add(nil, fmt.Sprintf("%s %s", Short(s.Start, address), outcome(r)), "")
				}
			}
		},
	},
	{
		ID: "orphan-page", Category: SEO, Severity: Low,
		Title:   "Pages that nothing links to",
		Good:    "Every page can be reached by a link",
		Why:     "These pages are in the sitemap but no page links to them, so visitors will not find them and search engines rate them as unimportant.",
		Fix:     "Link to each page from a menu or a related page, or remove it if it is no longer needed.",
		applies: func(s *crawl.Site) bool { return s.Sitemap.Found && !s.Incomplete },
		check: func(s *crawl.Site, add addFunc) {
			linked := map[string]bool{}
			for _, p := range s.Pages {
				for _, l := range p.Doc.Links {
					if to := s.PageFor(l.URL); to != nil && to != p {
						linked[to.Key] = true
					}
				}
			}
			for _, p := range s.Pages {
				if p.Depth < 0 && !linked[p.Key] {
					add(p, "", "")
				}
			}
		},
	},
	{
		ID: "robots-missing", Category: SEO, Severity: Low,
		Title: "No robots.txt",
		Good:  "The site has a robots.txt file",
		Why:   "robots.txt tells search engines where the sitemap is and which areas to leave alone.",
		Fix:   "Publish /robots.txt with a Sitemap line, even if nothing is blocked.",
		check: func(s *crawl.Site, add addFunc) {
			if r := s.Robots; r == nil || r.Err != nil || r.Status >= 400 {
				add(nil, "", "")
			}
		},
	},
	{
		ID: "social-preview", Category: SEO, Severity: Low,
		Title: "Links look plain when shared",
		Good:  "Pages have a title and picture for sharing",
		Why:   "When someone shares a page in a chat or on social media, Open Graph tags supply the title and picture. Without them the link is easy to scroll past.",
		Fix:   "Add og:title and og:image tags to each page.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				var missing []string
				for _, tag := range []string{"og:title", "og:image"} {
					if p.Doc.OpenGraph[tag] == "" {
						missing = append(missing, tag)
					}
				}
				if len(missing) > 0 && indexable(p) {
					add(p, "Missing "+strings.Join(missing, " and "), "")
				}
			}
		},
	},
	{
		ID: "script-built", Category: SEO, Severity: Medium,
		Title: "Pages that are empty until a script runs",
		Good:  "Pages arrive with their content",
		Why:   "The server sends an almost empty page, and JavaScript fills it in. Google usually reads such pages, but later than others. Link previews in chats, many other search engines and AI assistants see only the empty page.",
		Fix:   "Send the main heading and the most important text in the page itself. Most frameworks can do this for you: look for server rendering or prerendering.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if p.Doc.ScriptBuilt {
					add(p, fmt.Sprintf("%s before scripts run", plural(p.Doc.Words, "word", "words")), "")
				}
			}
		},
	},
	{
		ID: "thin-content", Category: SEO, Severity: Low, content: true,
		Title: "Pages with very little text",
		Good:  "Pages have enough text to be found",
		Why:   "A page with a few words gives a search engine nothing to match against what people type.",
		Fix:   fmt.Sprintf("Answer the questions customers ask about the topic. Under %d words is a sign that something is missing.", minWords),
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if p.Doc.Words < minWords && indexable(p) && !p.Doc.ScriptBuilt {
					add(p, plural(p.Doc.Words, "word", "words"), "")
				}
			}
		},
	},
}

var linkRules = []Rule{
	{
		ID: "broken-link", Category: Links, Severity: High,
		Title: "Broken links inside the site",
		Good:  "Links inside the site all work",
		Why:   "A visitor who hits an error page often leaves. Search engines also stop at a broken link.",
		Fix:   "Correct each link, or redirect the old address to the page that replaced it.",
		check: func(s *crawl.Site, add addFunc) {
			eachLink(s, func(p *crawl.Page, name, address string, r *crawl.Response) {
				if r.Failed() && host(address) == host(s.Start) {
					add(p, fmt.Sprintf("%s goes to %s, which %s", name, Short(s.Start, address), outcome(r)), "")
				}
			})
		},
	},
	{
		ID: "broken-external-link", Category: Links, Severity: Medium,
		Title: "Broken links to other websites",
		Good:  "Links to other websites all work",
		Why:   "Dead links make a site look neglected, even when the fault is on the other side.",
		Fix:   "Update or remove the links below.",
		check: func(s *crawl.Site, add addFunc) {
			eachLink(s, func(p *crawl.Page, name, address string, r *crawl.Response) {
				if r.Failed() && host(address) != host(s.Start) {
					add(p, fmt.Sprintf("%s goes to %s, which %s", name, address, outcome(r)), "")
				}
			})
		},
	},
	{
		ID: "broken-file", Category: Links, Severity: High,
		Title: "Images, scripts or styles that do not load",
		Good:  "Images, scripts and styles all load",
		Why:   "Visitors see an empty box, or a page that looks or works wrong.",
		Fix:   "Upload the missing file or correct its address.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				seen := map[string]bool{}
				for _, address := range pageFiles(p) {
					key := crawl.Key(address)
					if r := s.Resources[key]; r != nil && !seen[key] && r.Failed() {
						seen[key] = true
						add(p, fmt.Sprintf("%s %s", Short(s.Start, address), outcome(r)), "")
					}
				}
			}
		},
	},
	{
		ID: "soft-404", Category: Links, Severity: Medium,
		Title: "Missing pages do not report an error",
		Good:  "Missing pages report an error correctly",
		Why:   "The site answers \"OK\" for a page that does not exist. Search engines may list these empty pages, and broken links on the site cannot be detected.",
		Fix:   "Make the server answer 404 for pages that do not exist. A friendly error page is fine as long as the status is 404.",
		check: func(s *crawl.Site, add addFunc) {
			if m := s.Missing; m != nil && m.Err == nil && m.Status == http.StatusOK {
				add(nil, "", "")
			}
		},
	},
	{
		ID: "broken-anchor", Category: Links, Severity: Low, content: true,
		Title: "Links to a section that does not exist",
		Good:  "Links to page sections all land",
		Why:   "The visitor asks to jump to a section and nothing happens, or they land at the top of the page.",
		Fix:   "Give the section the id the link expects, or correct the link.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				seen := map[string]bool{}
				for _, l := range p.Doc.Links {
					u, err := url.Parse(l.URL)
					if err != nil || u.Fragment == "" || strings.EqualFold(u.Fragment, "top") || strings.ContainsAny(u.Fragment, "/!:=") || seen[l.URL] {
						continue // "#/route" and "#!page" belong to scripts
					}
					seen[l.URL] = true
					if to := s.PageFor(l.URL); to != nil && !to.Doc.ScriptBuilt && !to.Doc.Anchors[u.Fragment] {
						add(p, fmt.Sprintf("%s jumps to #%s on %s, which has no such section", linkName(l.Name), u.Fragment, Short(s.Start, to.Final)), "")
					}
				}
			}
		},
	},
	{
		ID: "redirect-chain", Category: Links, Severity: Medium,
		Title: "Links that bounce through several redirects",
		Good:  "No link needs more than one redirect",
		Why:   "Each redirect is another wait for the visitor, longest on a phone, and search engines give up after a few.",
		Fix:   "Link straight to the final address.",
		check: func(s *crawl.Site, add addFunc) {
			eachLink(s, func(p *crawl.Page, name, address string, r *crawl.Response) {
				if len(r.Hops) > 1 && !r.Failed() && r.Err == nil && host(address) == host(s.Start) {
					add(p, fmt.Sprintf("%s goes to %s and takes %d redirects to reach %s", name, Short(s.Start, address), len(r.Hops), Short(s.Start, r.Final)), "")
				}
			})
		},
	},
	{
		ID: "redirected-link", Category: Links, Severity: Low,
		Title: "Links to an old address",
		Good:  "Links inside the site go straight to the page",
		Why:   "The link still works through a redirect, but it is slower and stops working if the redirect is ever removed.",
		Fix:   "Change the link to the new address.",
		check: func(s *crawl.Site, add addFunc) {
			eachLink(s, func(p *crawl.Page, name, address string, r *crawl.Response) {
				if len(r.Hops) == 1 && !r.Failed() && r.Err == nil && host(address) == host(s.Start) {
					add(p, fmt.Sprintf("%s goes to %s, now %s", name, Short(s.Start, address), Short(s.Start, r.Final)), "")
				}
			})
		},
	},
}

var accessibilityRules = []Rule{
	{
		ID: "image-alt", Category: Accessibility, Severity: High, content: true,
		Title: "Images without a text description",
		Good:  "Every image has a text description",
		Why:   "People who use a screen reader hear only \"image\" or a file name. Search engines also read this text to list pictures.",
		Fix:   `Add alt text that says what the picture shows. Use alt="" for pictures that are only decoration.`,
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				for _, img := range p.Doc.Images {
					if !img.HasAlt && !img.Hidden {
						add(p, "", img.Snippet)
					}
				}
			}
		},
	},
	{
		ID: "form-label", Category: Accessibility, Severity: High, content: true,
		Title: "Form fields without a label",
		Good:  "Every form field has a label",
		Why:   "A screen reader cannot say what to type, and voice control cannot reach the field. Grey hint text inside the box does not count: it vanishes when someone starts typing.",
		Fix:   `Add a <label for="..."> that matches the field's id.`,
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				for _, field := range p.Doc.UnlabelledInput {
					add(p, "", field)
				}
			}
		},
	},
	{
		ID: "button-name", Category: Accessibility, Severity: High, content: true,
		Title: "Buttons without a name",
		Good:  "Every button has a name",
		Why:   "A button that shows only an icon is announced as \"button\", with no hint of what it does.",
		Fix:   `Add text inside the button, or an aria-label such as aria-label="Open menu".`,
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				for _, b := range p.Doc.NamelessButtons {
					add(p, "", b)
				}
			}
		},
	},
	{
		ID: "link-name", Category: Accessibility, Severity: Medium, content: true,
		Title: "Links without any text",
		Good:  "Every link has a name",
		Why:   "A link around an icon or an undescribed picture is read out as its web address, or not at all.",
		Fix:   "Add text to the link, alt text to the picture inside it, or an aria-label.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				for _, l := range p.Doc.Links {
					if l.Name == "" && !l.Hidden {
						add(p, "", l.Snippet)
					}
				}
			}
		},
	},
	{
		ID: "html-lang", Category: Accessibility, Severity: Medium,
		Title: "Pages that do not say their language",
		Good:  "Every page says its language",
		Why:   "Screen readers pick the voice from this setting, and browsers use it to offer translation.",
		Fix:   `Set the language on the page, for example <html lang="en">.`,
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if p.Doc.Lang == "" {
					add(p, "", "")
				}
			}
		},
	},
	{
		ID: "viewport", Category: Accessibility, Severity: High,
		Title: "Pages not set up for phones",
		Good:  "Pages are set up for phone screens",
		Why:   "Without a viewport setting, phones show a shrunken desktop page with tiny text. Search engines rank the phone version of a site.",
		Fix:   `Add <meta name="viewport" content="width=device-width, initial-scale=1">.`,
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if !p.Doc.HasViewport {
					add(p, "", "")
				}
			}
		},
	},
	{
		ID: "zoom-blocked", Category: Accessibility, Severity: Medium,
		Title: "Pages that stop visitors zooming in",
		Good:  "Visitors can zoom in on every page",
		Why:   "People with low vision rely on zooming to read.",
		Fix:   "Remove user-scalable=no and maximum-scale from the viewport setting.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if blocksZoom(p.Doc.Viewport) {
					add(p, "The viewport setting is "+strconv.Quote(p.Doc.Viewport), "")
				}
			}
		},
	},
	{
		ID: "heading-order", Category: Accessibility, Severity: Low, content: true,
		Title: "Headings that skip a level",
		Good:  "Headings follow in order",
		Why:   "Screen reader users move around by heading. A jump from level 2 to level 4 sounds as if a section is missing.",
		Fix:   "Choose heading levels by structure and use styling to change their size.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				previous := 0
				for _, h := range p.Doc.Headings {
					if previous > 0 && h.Level > previous+1 {
						add(p, fmt.Sprintf("%q is level %d, straight after level %d", h.Text, h.Level, previous), "")
						break
					}
					previous = h.Level
				}
			}
		},
	},
	{
		ID: "vague-link", Category: Accessibility, Severity: Low, content: true,
		Title: "Links with vague text",
		Good:  "Link text says where each link goes",
		Why:   "Screen readers can list the links on a page. \"Click here\" five times tells nobody anything, and search engines learn nothing either.",
		Fix:   "Name the destination in the link, for example \"See our opening hours\".",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				seen := map[string]bool{}
				for _, l := range p.Doc.Links {
					text := strings.ToLower(strings.Trim(l.Name, " .…>»→!"))
					if vague[text] && !l.Hidden && !seen[l.Href] {
						seen[l.Href] = true
						add(p, fmt.Sprintf("%q goes to %s", l.Name, Short(s.Start, l.URL)), "")
					}
				}
			}
		},
	},
	{
		ID: "alt-filename", Category: Accessibility, Severity: Low, content: true,
		Title: "Image descriptions that are only a file name",
		Good:  "Image descriptions are written for people",
		Why:   "\"IMG_2041.jpg\" read aloud helps nobody.",
		Fix:   "Replace the file name with a few words about the picture.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				for _, img := range p.Doc.Images {
					if img.HasAlt && !img.Hidden && fileNameAlt.MatchString(img.Snippet) {
						add(p, "", img.Snippet)
					}
				}
			}
		},
	},
	{
		ID: "frame-title", Category: Accessibility, Severity: Low, content: true,
		Title: "Embedded content without a title",
		Good:  "Embedded content has a title",
		Why:   "Maps and videos are announced only as \"frame\", so people cannot tell whether to enter or skip them.",
		Fix:   `Add a title to the <iframe>, for example title="Map to the shop".`,
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				for _, f := range p.Doc.Frames {
					if !f.Titled {
						add(p, "", f.Snippet)
					}
				}
			}
		},
	},
	{
		ID: "duplicate-id", Category: Accessibility, Severity: Low, content: true,
		Title: "The same id used more than once",
		Good:  "Ids are unique on each page",
		Why:   "Labels and links to a section find their target by id. With two of the same, they can reach the wrong one.",
		Fix:   "Make each id on a page unique.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if ids := p.Doc.DuplicateIDs; len(ids) > 0 {
					add(p, "Repeated: "+quoted(ids, 5), "")
				}
			}
		},
	},
}

var speedRules = []Rule{
	{
		ID: "slow-response", Category: Speed, Severity: High,
		Title: "Slow server response",
		Good:  "The server answers quickly",
		Why:   "Nothing can appear on screen until the server answers. Time lost here is added to every page view.",
		Fix:   "Turn on page caching first. If it is still slow, look at the hosting plan or at slow plugins and database queries.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if p.Wait > maxWait {
					add(p, fmt.Sprintf("The server took %.1f seconds to answer. Under %.1f is good", p.Wait.Seconds(), maxWait.Seconds()), "")
				}
			}
		},
	},
	{
		ID: "page-weight", Category: Speed, Severity: High,
		Title: "Pages that are too heavy",
		Good:  "Pages are a reasonable size",
		Why:   "Heavy pages load slowly on a phone and use up visitors' data. Many people leave before the page appears.",
		Fix:   "Start with the largest images below, then remove scripts the page does not need.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if weight, files := pageWeight(s, p); weight > maxPageBytes {
					add(p, fmt.Sprintf("%s in %s. Under %s is good", Bytes(weight), plural(files+1, "file", "files"), Bytes(maxPageBytes)), "")
				}
			}
		},
	},
	{
		ID: "large-image", Category: Speed, Severity: Medium, content: true,
		Title: "Images that are larger than they need to be",
		Good:  "Images are a sensible size",
		Why:   "Photos straight from a camera are often ten times larger than a screen can show.",
		Fix:   "Resize each image to the size it is shown at and save it as WebP or AVIF.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				seen := map[string]bool{}
				for _, img := range p.Doc.Images {
					key := crawl.Key(img.URL)
					if r := s.Resources[key]; r != nil && !seen[key] && r.Status < 300 && r.Wire > maxImageBytes {
						seen[key] = true
						add(p, fmt.Sprintf("%s is %s", Short(s.Start, img.URL), Bytes(r.Wire)), "")
					}
				}
			}
		},
	},
	{
		ID: "compression", Category: Speed, Severity: Medium,
		Title: "Text files sent without compression",
		Good:  "Text files are compressed",
		Why:   "Compression typically makes pages, styles and scripts about 70% smaller, at no cost to quality.",
		Fix:   "Turn on gzip or Brotli on the server. Most hosts have a switch for it.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if uncompressed(p.Response) {
					add(p, fmt.Sprintf("The page itself (%s)", Bytes(p.Wire)), "")
				}
				eachText(s, p, func(address string, r *crawl.Response) {
					if uncompressed(r) {
						add(p, fmt.Sprintf("%s (%s)", Short(s.Start, address), Bytes(r.Wire)), "")
					}
				})
			}
		},
	},
	{
		ID: "caching", Category: Speed, Severity: Low,
		Title: "Files that browsers cannot keep",
		Good:  "Files are kept by the browser between visits",
		Why:   "Returning visitors have to check or download the same pictures and scripts again on every page.",
		Fix:   "Send a Cache-Control header such as \"max-age=31536000\" for files whose name changes when they do, and a shorter time for the rest.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				seen := map[string]bool{}
				for _, address := range pageFiles(p) {
					key := crawl.Key(address)
					r := s.Resources[key]
					if r == nil || seen[key] || r.Err != nil || r.Status >= 300 || host(address) != host(s.Start) || cacheable(r.Header) {
						continue
					}
					seen[key] = true
					add(p, Short(s.Start, address), "")
				}
			}
		},
	},
	{
		ID: "blocking-script", Category: Speed, Severity: Low,
		Title: "Scripts that hold up the page",
		Good:  "No script holds up the page",
		Why:   "The browser stops drawing the page until these scripts have downloaded and run.",
		Fix:   "Add defer to the script tag, or move it to the end of the page.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				for _, script := range p.Doc.Scripts {
					if script.Blocking {
						add(p, Short(s.Start, script.URL), "")
					}
				}
			}
		},
	},
	{
		ID: "image-size", Category: Speed, Severity: Low, content: true,
		Title: "Images without a set size",
		Good:  "Images reserve their space",
		Why:   "Text jumps down as each picture loads, and people tap the wrong thing.",
		Fix:   "Add width and height to each <img> so the browser can keep the space free.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				for _, img := range p.Doc.Images {
					if !img.Sized && img.URL != "" && !img.Hidden {
						add(p, "", img.Snippet)
					}
				}
			}
		},
	},
}

var securityRules = []Rule{
	{
		ID: "https", Category: Security, Severity: High,
		Title: "The site is not secure (no HTTPS)",
		Good:  "The site uses HTTPS",
		Why:   "Browsers label the site \"Not secure\", and anything typed into it can be read on the way.",
		Fix:   "Install a certificate and redirect every http address to https. Let's Encrypt certificates are free, and most hosts can turn this on.",
		check: func(s *crawl.Site, add addFunc) {
			if !overHTTPS(s) {
				add(nil, "", "")
			}
		},
	},
	{
		ID: "http-redirect", Category: Security, Severity: High,
		Title:   "The insecure address still works",
		Good:    "The insecure address redirects to the secure one",
		Why:     "People who type the address without https stay on an unprotected copy of the site.",
		Fix:     "Redirect every http address to its https version with a permanent (301) redirect.",
		applies: func(s *crawl.Site) bool { return s.PlainHTTP != nil && s.PlainHTTP.Err == nil },
		check: func(s *crawl.Site, add addFunc) {
			if r := s.PlainHTTP; r.Status < 400 && strings.HasPrefix(r.Final, "http:") {
				add(nil, r.Final+" opens without moving to https", "")
			}
		},
	},
	{
		ID: "certificate", Category: Security, Severity: High,
		Title:   "The security certificate is about to run out",
		Good:    "The security certificate is not about to run out",
		Why:     "When it runs out, every visitor gets a full-page warning instead of the site.",
		Fix:     "Renew the certificate now and check that automatic renewal is on.",
		applies: overHTTPS,
		check: func(s *crawl.Site, add addFunc) {
			ends := s.Pages[0].CertExpires
			if left := ends.Sub(s.Started); !ends.IsZero() && left < certWarning {
				add(nil, fmt.Sprintf("It runs out on %s, %s from the day of this audit", ends.UTC().Format("2 January 2006"), plural(int(left.Hours()/24), "day", "days")), "")
			}
		},
	},
	{
		ID: "mixed-content", Category: Security, Severity: High,
		Title:   "Secure pages that load insecure files",
		Good:    "Secure pages load only secure files",
		Why:     "Browsers block these files or warn about them, so parts of the page can be missing.",
		Fix:     "Change http:// to https:// in the addresses below.",
		applies: overHTTPS,
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				files := pageFiles(p)
				for _, f := range p.Doc.Frames {
					files = append(files, f.URL)
				}
				for _, address := range files {
					if strings.HasPrefix(address, "http:") {
						add(p, address, "")
					}
				}
			}
		},
	},
	{
		ID: "insecure-form", Category: Security, Severity: High,
		Title: "Forms that send data unprotected",
		Good:  "Forms send their data securely",
		Why:   "Names, addresses and passwords typed here travel in plain text.",
		Fix:   "Make the form's action an https address.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				for _, f := range p.Doc.Forms {
					target := f.Action
					if target == "" {
						target = p.Final
					}
					if !strings.HasPrefix(target, "http:") {
						continue
					}
					if f.HasPassword {
						add(p, "A password is sent to "+target, "")
					} else {
						add(p, "The form sends to "+target, "")
					}
				}
			}
		},
	},
	{
		ID: "cookie-flags", Category: Security, Severity: Medium,
		Title: "Cookies without protection",
		Good:  "Cookies are protected",
		Why:   "A sign-in cookie without these settings can be stolen on public wifi or by a harmful script, and with it the account.",
		Fix:   "Set Secure on every cookie, and HttpOnly on cookies that keep someone signed in.",
		check: checkCookies,
	},
	{
		ID: "hsts", Category: Security, Severity: Medium,
		Title:   "Browsers are not told to always use HTTPS",
		Good:    "Browsers are told to always use HTTPS",
		Why:     "Without the Strict-Transport-Security header, the first request of a visit can still be intercepted.",
		Fix:     "Send Strict-Transport-Security: max-age=31536000 once every part of the site works over https.",
		applies: overHTTPS,
		check:   missingHeader(func(h http.Header) bool { return h.Get("Strict-Transport-Security") != "" }),
	},
	{
		ID: "csp", Category: Security, Severity: Low,
		Title: "No content security policy",
		Good:  "A content security policy is set",
		Why:   "A content security policy limits which scripts may run, which blunts many attacks on forms and checkouts.",
		Fix:   "Start with a Content-Security-Policy-Report-Only header to see what the site loads, then enforce it. Where you can't set headers, a <meta http-equiv> tag at the top of the page works too.",
		check: func(s *crawl.Site, add addFunc) {
			for _, p := range s.Pages {
				if p.Header.Get("Content-Security-Policy") == "" && p.Doc.Policy == "" {
					add(p, "", "")
				}
			}
		},
	},
	{
		ID: "nosniff", Category: Security, Severity: Low,
		Title: "Browsers may guess file types",
		Good:  "Browsers do not guess file types",
		Why:   "A browser that guesses can be tricked into running an uploaded file as a script.",
		Fix:   "Send X-Content-Type-Options: nosniff.",
		check: missingHeader(func(h http.Header) bool { return strings.EqualFold(h.Get("X-Content-Type-Options"), "nosniff") }),
	},
	{
		ID: "framing", Category: Security, Severity: Low,
		Title: "Other sites can embed these pages",
		Good:  "Other sites cannot embed these pages",
		Why:   "A hostile site can load the page invisibly and trick visitors into clicking on it.",
		Fix:   "Send Content-Security-Policy: frame-ancestors 'self', or X-Frame-Options: SAMEORIGIN. Browsers ignore both in a <meta> tag, so this one needs a header.",
		check: missingHeader(func(h http.Header) bool {
			return h.Get("X-Frame-Options") != "" || strings.Contains(strings.ToLower(h.Get("Content-Security-Policy")), "frame-ancestors")
		}),
	},
	{
		ID: "version-leak", Category: Security, Severity: Low,
		Title: "The server gives away its software version",
		Good:  "The server keeps its software version private",
		Why:   "Attackers search for sites that run versions with known holes.",
		Fix:   "Turn off version details in the server settings, and keep the software up to date.",
		check: func(s *crawl.Site, add addFunc) {
			for _, name := range []string{"Server", "X-Powered-By", "X-AspNet-Version", "X-Generator"} {
				if value := s.Pages[0].Header.Get(name); versionNumber.MatchString(value) {
					add(nil, fmt.Sprintf("%s: %s", name, value), "")
				}
			}
		},
	},
}

var (
	versionNumber = regexp.MustCompile(`\d+\.\d+`)
	fileNameAlt   = regexp.MustCompile(`(?i) alt="[^" ]+\.(jpe?g|png|gif|webp|avif|svg|heic)"`)
	sessionCookie = regexp.MustCompile(`(?i)sess|sid$|auth|token|login`)
)

var vague = map[string]bool{
	"click here": true, "here": true, "click": true, "read more": true, "more": true, "learn more": true,
	"link": true, "this": true, "this page": true, "details": true, "continue": true, "go": true,
	"see more": true, "find out more": true, "more info": true,
}

func title(p *crawl.Page) string {
	if len(p.Doc.Titles) == 0 {
		return ""
	}
	return p.Doc.Titles[0]
}

func description(p *crawl.Page) string {
	if len(p.Doc.Descriptions) == 0 {
		return ""
	}
	return p.Doc.Descriptions[0]
}

func mainHeadings(p *crawl.Page) []string {
	var out []string
	for _, h := range p.Doc.Headings {
		if h.Level == 1 && h.Text != "" {
			out = append(out, h.Text)
		}
	}
	return out
}

func indexable(p *crawl.Page) bool {
	header := strings.ToLower(strings.Join(p.Header.Values("X-Robots-Tag"), ","))
	return !noindex.MatchString(p.Doc.Robots) && !noindex.MatchString(header)
}

var noindex = regexp.MustCompile(`\b(noindex|none)\b`)

// duplicates reports pages that share the same non-empty text. Pages that
// name another page as canonical are copies on purpose.
func duplicates(s *crawl.Site, text func(*crawl.Page) string, add addFunc) {
	groups := map[string][]*crawl.Page{}
	counted := func(p *crawl.Page) bool {
		return text(p) != "" && indexable(p) &&
			(len(p.Doc.Canonicals) == 0 || crawl.Key(p.Doc.Canonicals[0]) == p.Key)
	}
	for _, p := range s.Pages {
		if counted(p) {
			key := strings.ToLower(text(p))
			groups[key] = append(groups[key], p)
		}
	}
	for _, p := range s.Pages {
		if !counted(p) {
			continue
		}
		group := groups[strings.ToLower(text(p))]
		if len(group) < 2 {
			continue
		}
		other := group[0]
		if other == p {
			other = group[1]
		}
		detail := fmt.Sprintf("%q is also used on %s", text(p), Short(s.Start, other.Final))
		if more := len(group) - 2; more > 0 {
			detail += " and " + plural(more, "other page", "other pages")
		}
		add(p, detail, "")
	}
}

// eachLink visits every checked link once per page and destination.
func eachLink(s *crawl.Site, visit func(p *crawl.Page, name, address string, r *crawl.Response)) {
	for _, p := range s.Pages {
		seen := map[string]bool{}
		for _, l := range p.Doc.Links {
			key := crawl.Key(l.URL)
			r := s.Checks[key]
			if l.URL == "" || r == nil || seen[key] {
				continue
			}
			seen[key] = true
			visit(p, linkName(l.Name), l.URL, r)
		}
	}
}

func eachText(s *crawl.Site, p *crawl.Page, visit func(string, *crawl.Response)) {
	seen := map[string]bool{}
	see := func(address string) {
		key := crawl.Key(address)
		if r := s.Resources[key]; r != nil && !seen[key] && r.Err == nil && r.Status < 300 && host(address) == host(s.Start) {
			seen[key] = true
			visit(address, r)
		}
	}
	for _, address := range p.Doc.Stylesheets {
		see(address)
	}
	for _, script := range p.Doc.Scripts {
		see(script.URL)
	}
}

func uncompressed(r *crawl.Response) bool {
	return r.Wire > minCompressBytes && r.Header.Get("Content-Encoding") == ""
}

func cacheable(h http.Header) bool {
	control := strings.ToLower(h.Get("Cache-Control"))
	if strings.Contains(control, "no-store") || strings.Contains(control, "no-cache") {
		return false
	}
	for _, part := range strings.Split(control, ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		if name == "max-age" {
			seconds, err := strconv.Atoi(strings.Trim(value, `"`))
			return err == nil && seconds > 0
		}
	}
	expires, err := http.ParseTime(h.Get("Expires"))
	return err == nil && expires.After(time.Now())
}

func missingHeader(present func(http.Header) bool) func(*crawl.Site, addFunc) {
	return func(s *crawl.Site, add addFunc) {
		for _, p := range s.Pages {
			if !present(p.Header) {
				add(p, "", "")
			}
		}
	}
}

// checkCookies names cookies but never repeats their values.
func checkCookies(s *crawl.Site, add addFunc) {
	seen := map[string]bool{}
	for _, p := range s.Pages {
		for _, cookie := range (&http.Response{Header: p.Header}).Cookies() {
			if seen[cookie.Name] {
				continue
			}
			seen[cookie.Name] = true
			var missing []string
			if !cookie.Secure {
				missing = append(missing, "Secure")
			}
			if !cookie.HttpOnly && sessionCookie.MatchString(cookie.Name) {
				missing = append(missing, "HttpOnly")
			}
			if len(missing) > 0 {
				add(nil, fmt.Sprintf("Cookie %q lacks %s", cookie.Name, strings.Join(missing, " and ")), "")
			}
		}
	}
}

func blocksZoom(viewport string) bool {
	for _, part := range strings.FieldsFunc(viewport, func(r rune) bool { return r == ',' || r == ';' }) {
		name, value, _ := strings.Cut(strings.ReplaceAll(part, " ", ""), "=")
		switch name {
		case "user-scalable":
			if value == "no" || value == "0" {
				return true
			}
		case "maximum-scale":
			if scale, err := strconv.ParseFloat(value, 64); err == nil && scale < 2 {
				return true
			}
		}
	}
	return false
}

// outcome finishes a sentence that starts with an address.
func outcome(r *crawl.Response) string {
	switch {
	case r.Err != nil:
		return "does not open: " + crawl.Explain(r.Err)
	case r.Status >= 400:
		return strings.TrimSpace(fmt.Sprintf("answers %d %s", r.Status, http.StatusText(r.Status)))
	case len(r.Hops) > 0:
		return "redirects to " + r.Final
	}
	return "works"
}

func linkName(name string) string {
	if name == "" {
		return "A link without text"
	}
	if utf8.RuneCountInString(name) > 60 {
		name = string([]rune(name)[:59]) + "…"
	}
	return strconv.Quote(name)
}

func quoted(items []string, limit int) string {
	var out []string
	for i, item := range items {
		if i == limit {
			out = append(out, fmt.Sprintf("and %d more", len(items)-limit))
			break
		}
		out = append(out, strconv.Quote(item))
	}
	return strings.Join(out, ", ")
}

func host(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Host), "www.")
}

// Bytes formats a size for people.
func Bytes(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%d KB", (n+500)/1000)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

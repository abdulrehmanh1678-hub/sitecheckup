# sitecheckup

[![CI](https://github.com/abdulrehmanh1678-hub/sitecheckup/actions/workflows/ci.yml/badge.svg)](https://github.com/abdulrehmanh1678-hub/sitecheckup/actions/workflows/ci.yml)

Point it at a website and get a report you can hand to the owner: what is wrong, why it matters to their business, and what to do about it.

sitecheckup is one small program with no account, no server and no browser to install. It crawls a site politely, runs 55 checks on search engine basics, broken links, accessibility, speed and security, and writes a single HTML file with **your** name, logo and color on it.

![The first page of a report: a score of 38 out of 100, a bar for each category and the five things to fix first](docs/report.png)

This is a real report on a made-up bakery site that ships inside the program. [See it as a PDF](docs/sample-report.pdf), or make it yourself with `sitecheckup demo`.

## Try it

You need [Go](https://go.dev/dl/) 1.26 or newer.

```sh
go install github.com/abdulrehmanh1678-hub/sitecheckup/cmd/sitecheckup@latest

sitecheckup demo                      # audit the made-up site, nothing leaves your computer
sitecheckup audit https://example.com # audit a real one
```

Audit only sites you own or have been asked to look at.

## For client work

**1. Audit the site with your branding.**

```sh
sitecheckup audit https://client-site.com \
  -client "Client Ltd" -prepared-by "Your Studio" \
  -contact "you@yourstudio.com" -logo logo.png -color "#8a3b12"
```

This writes `reports/client-site.com-2026-01-31.html` and a `.json` file next to it. The HTML is one self-contained file, so it can be emailed, and it prints cleanly to PDF from any browser. The tool's own name appears nowhere in it.

**2. Explain each problem in plain words.** Every issue says why it matters, what to do and exactly where it is. When the same mistake is in a shared header or footer, it is listed once with the pages it affects.

![Broken links, missing files and a redirect chain, each with the page and the link text](docs/issues.png)

**3. Fix things, audit again, and show the difference.**

```sh
sitecheckup compare reports/client-site.com-2026-01-31.json reports/client-site.com-2026-02-28.json -html progress.html
```

![A progress report: the score went from 38 to 100, with a list of what was fixed](docs/progress.png)

A problem counts as fixed only if the check ran again and passed. Switching a check off never looks like progress.

## What it checks

| Category | Share of score | Examples |
| --- | --- | --- |
| Search engines | 25% | missing, repeated or cut-off titles and descriptions, pages hidden by `noindex`, wrong canonical links, stale sitemap, orphan pages |
| Links and files | 20% | broken links in and out, images that do not load, redirect chains, links to sections that do not exist, missing pages that answer "200 OK" |
| Accessibility | 20% | images without alt text, form fields without labels, nameless buttons and links, blocked zoom, heading order |
| Speed | 20% | slow server, heavy pages, oversized images, no compression, no caching, blocking scripts |
| Security | 15% | no HTTPS or no redirect to it, certificate about to expire, mixed content, insecure forms, cookie flags, security headers |

`sitecheckup rules` prints all 55 with their names. Turn some off with `-ignore csp,framing`.

### How the score works

Each category starts at 100. A broken rule takes off up to 25 points if it is serious, 10 if it is medium and 4 if it is small: 40% of that as soon as one page has the problem, and the rest in proportion to how many pages do. The overall score is the weighted average. "+5 points" next to an issue is what the overall score would gain if only that were fixed, worked out by scoring the site again without it.

## Good manners

A crawler is a guest on someone else's server, so sitecheckup:

- reads `robots.txt` first and obeys it, including `Crawl-delay`. It uses the rules for `sitecheckup` if there are any, otherwise the rules for `*`. If `robots.txt` fails with a server error, it does not crawl at all
- sends at most 3 requests a second to any one server (`-rate`), and pauses when a server answers "too many requests"
- stops after 50 pages and 200 other links (`-max-pages`, `-max-links`)
- sends only GET and HEAD requests, and never submits a form
- asks other websites for one page each, to see whether the link works, and goes no further
- says who it is in its user agent

It also tries not to raise false alarms. A failed HEAD request is repeated with GET before a link is called broken, and links that answer with a sign-in or a bot wall are reported as "check by hand". The repaired copy of the demo site is part of the test suite, and it must come out with zero findings.

## What it cannot see

- **Anything built by JavaScript.** It reads the HTML the server sends. When a page is only a frame that a script fills in, the report says so, and checks that had nothing to look at count neither as passed nor as failed.
- **Fonts, videos and files named inside stylesheets**, which are not counted in page size.
- **Color contrast, keyboard use and whether alt text makes sense.** These need a person, and the report says so.
- **Real loading times.** Server wait is measured from your computer. For what visitors experience, use field data such as the Chrome UX Report.

## In a build

`-fail-under` makes the exit code 3 when the score is too low, so a site can be checked on every deploy:

```sh
sitecheckup audit https://staging.example.com -fail-under 85 -quiet
```

The JSON report has everything the HTML shows and more, with a `schema` number that changes if the format does.

## How it is built

```
cmd/sitecheckup    the commands and their flags
internal/crawl     fetching: rate limits, redirects, robots.txt, sitemaps, page budget
internal/robots    robots.txt parser that follows RFC 9309
internal/htmldoc   turns HTML into titles, links, images and accessible names
internal/audit     the 55 rules, scoring and comparison
internal/report    HTML, JSON and terminal output
internal/demosite  the bakery, broken and repaired, on a transport that cannot leave .example
```

It is written in Go, and its only dependencies are `golang.org/x/net` (HTML parsing) and `golang.org/x/text` (old text encodings). Adding a check means adding one entry to `internal/audit/rules.go`.

```sh
go test ./...          # everything runs against local test servers
golangci-lint run
sitecheckup demo -serve 8080   # look at the broken bakery in a browser
```

CI runs the tests on Linux, macOS and Windows. The pictures above are taken by the [Refresh samples](.github/workflows/samples.yml) workflow from a real report.

## License

[MIT](LICENSE)

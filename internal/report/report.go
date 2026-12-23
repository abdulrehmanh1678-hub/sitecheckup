// Package report writes an audit as a client-ready HTML page, as JSON and as
// a short summary for the terminal.
package report

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/audit"
)

//go:embed templates/*
var files embed.FS

// Branding puts the person who did the audit on the report.
type Branding struct {
	Client     string
	PreparedBy string
	Contact    string
	Color      string // "#rrggbb"
	Logo       string // data: address made by LoadLogo
}

// DefaultColor is used when no brand color is given.
const DefaultColor = "#1757ac"

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// CheckColor accepts only #rrggbb, because the value goes into a stylesheet.
func CheckColor(s string) error {
	if !hexColor.MatchString(s) {
		return fmt.Errorf("the color must look like #1757ac, not %q", s)
	}
	return nil
}

const maxLogoBytes = 500_000

var logoTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml",
}

// LoadLogo reads an image so it can be stored inside the report, which keeps
// the report a single file that can be emailed.
func LoadLogo(path string) (string, error) {
	kind, ok := logoTypes[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return "", errors.New("the logo must be a PNG, JPEG, GIF, WebP or SVG file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(data) > maxLogoBytes {
		return "", fmt.Errorf("the logo is %s; use one under %s", audit.Bytes(int64(len(data))), audit.Bytes(maxLogoBytes))
	}
	if kind != "image/svg+xml" && http.DetectContentType(data) != kind {
		return "", fmt.Errorf("%s does not hold the kind of image its name says", filepath.Base(path))
	}
	return "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"date":     func(t time.Time) string { return t.Format("2 January 2006") },
	"short":    audit.Short,
	"bytes":    audit.Bytes,
	"host":     hostOf,
	"pageName": pageName,
	"wait":     waitText,
	"plural":   plural,
	"band":     bandOf,
	"add":      func(a, b int) int { return a + b },
	"lower":    strings.ToLower,
	"severity": func(s audit.Severity) string { return severityNames[s] },
	"mark":     func(s audit.Severity) string { return severityMarks[s] },
	// LoadLogo is the only source of logos, and it builds the address itself.
	"safeLogo": func(s string) template.URL { return template.URL(s) }, // #nosec G203
	"points":   func(f float64) string { return strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0") },
}).ParseFS(files, "templates/*.html", "templates/*.css"))

var severityNames = map[audit.Severity]string{audit.High: "High", audit.Medium: "Medium", audit.Low: "Low"}

// severityMarks go with the names, so the severity never depends on color.
var severityMarks = map[audit.Severity]string{audit.High: "▲", audit.Medium: "◆", audit.Low: "●"}

type band struct{ Class, Label string }

func bandOf(score int) band {
	switch {
	case score >= 90:
		return band{"good", "Good"}
	case score >= 70:
		return band{"fair", "Fair"}
	case score >= 50:
		return band{"weak", "Weak"}
	default:
		return band{"poor", "Poor"}
	}
}

const (
	maxPlaces       = 8 // different findings shown for one issue
	maxPagesInPlace = 3
	maxPageRows     = 100
)

// place is a finding with every page it occurs on, so a logo without a
// description is shown once and not once per page.
type place struct {
	Detail, Snippet string
	Pages           []string
	More            int
}

type issueView struct {
	audit.Issue
	Number int
	Places []place
	Hidden int
	// JustPages is set when there is nothing to say beyond which pages.
	JustPages bool
}

type section struct {
	audit.CategoryScore
	ID     string
	Issues []issueView
	Passed []audit.Passed
}

type pageRow struct {
	audit.PageSummary
	Percent int // of the heaviest page
}

type page struct {
	*audit.Report
	Brand      Branding
	Style      template.CSS
	Top        []issueView
	Sections   []section
	Rows       []pageRow
	RowsHidden int
	Counts     map[string]int
	Dash       float64 // length of the filled part of the score ring
}

const ringLength = 326.73 // 2 * pi * 52

// HTML writes the client report as one self-contained page.
func HTML(w io.Writer, r *audit.Report, brand Branding) error {
	style, err := stylesheet(&brand)
	if err != nil {
		return err
	}
	data := page{
		Report: r, Brand: brand, Style: style,
		Counts: map[string]int{},
		Dash:   ringLength * float64(r.Score) / 100,
	}
	bySection := map[audit.Category][]issueView{}
	for i, issue := range r.Issues {
		view := issueView{Issue: issue, Number: i + 1}
		view.Places, view.Hidden, view.JustPages = group(issue.Findings)
		if i < audit.TopFixes {
			data.Top = append(data.Top, view)
		}
		data.Counts[string(issue.Severity)]++
		bySection[issue.Category] = append(bySection[issue.Category], view)
	}
	for _, c := range r.Categories {
		s := section{CategoryScore: c, ID: slug(string(c.Name)), Issues: bySection[c.Name]}
		for _, p := range r.Passed {
			if p.Category == c.Name {
				s.Passed = append(s.Passed, p)
			}
		}
		data.Sections = append(data.Sections, s)
	}
	var heaviest int64 = 1
	for _, p := range r.Pages {
		heaviest = max(heaviest, p.Bytes)
	}
	for i, p := range r.Pages {
		if i == maxPageRows {
			data.RowsHidden = len(r.Pages) - i
			break
		}
		data.Rows = append(data.Rows, pageRow{p, int(max(1, 100*p.Bytes/heaviest))})
	}
	return templates.ExecuteTemplate(w, "report.html", data)
}

// CompareHTML writes a progress report for two audits.
func CompareHTML(w io.Writer, d *audit.Diff, brand Branding) error {
	style, err := stylesheet(&brand)
	if err != nil {
		return err
	}
	return templates.ExecuteTemplate(w, "compare.html", struct {
		*audit.Diff
		Brand Branding
		Style template.CSS
	}{d, brand, style})
}

func stylesheet(brand *Branding) (template.CSS, error) {
	if brand.Color == "" {
		brand.Color = DefaultColor
	}
	if err := CheckColor(brand.Color); err != nil {
		return "", err
	}
	css, err := files.ReadFile("templates/report.css")
	if err != nil {
		return "", err
	}
	// Safe to mark as CSS: the file is ours and the color was checked above.
	return template.CSS(":root{--brand:" + brand.Color + "}\n" + string(css)), nil // #nosec G203
}

func group(findings []audit.Finding) (places []place, hidden int, justPages bool) {
	index := map[[2]string]int{}
	seen := map[[3]string]bool{}
	justPages = true
	for _, f := range findings {
		key := [2]string{f.Detail, f.Snippet}
		if key != [2]string{} {
			justPages = false
		}
		i, ok := index[key]
		if !ok {
			i = len(places)
			index[key] = i
			places = append(places, place{Detail: f.Detail, Snippet: f.Snippet})
		}
		if f.Page == "" || seen[[3]string{f.Detail, f.Snippet, f.Page}] {
			continue
		}
		seen[[3]string{f.Detail, f.Snippet, f.Page}] = true
		limit := maxPagesInPlace
		if key == [2]string{} {
			limit = 2 * maxPlaces
		}
		if len(places[i].Pages) < limit {
			places[i].Pages = append(places[i].Pages, f.Page)
		} else {
			places[i].More++
		}
	}
	if len(places) > maxPlaces {
		hidden = len(places) - maxPlaces
		places = places[:maxPlaces]
	}
	return places, hidden, justPages
}

// JSON writes the whole report for other programs and for Compare.
func JSON(w io.Writer, r *audit.Report) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// ReadJSON loads a report written by JSON.
func ReadJSON(path string) (*audit.Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r audit.Report
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%s is not a sitecheckup JSON report: %w", path, err)
	}
	if r.Schema != audit.SchemaVersion {
		return nil, fmt.Errorf("%s uses report format %d; this version reads format %d", path, r.Schema, audit.SchemaVersion)
	}
	return &r, nil
}

// Text writes a short summary for the terminal.
func Text(w io.Writer, r *audit.Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", r.Site)
	fmt.Fprintf(&b, "Score %d/100, grade %s. %s, %s checked in %.1fs.\n\n", r.Score, r.Grade,
		plural(r.Stats.Pages, "page", "pages"), plural(r.Stats.LinksChecked, "link", "links"), float64(r.Stats.ElapsedMS)/1000)
	for _, c := range r.Categories {
		filled := (c.Score + 5) / 10
		fmt.Fprintf(&b, "  %-16s %3d  %s%s\n", c.Name, c.Score, strings.Repeat("█", filled), strings.Repeat("░", 10-filled))
	}
	if len(r.Issues) == 0 {
		b.WriteString("\nNo problems found.\n")
	}
	var last audit.Severity
	for _, issue := range r.Issues {
		if issue.Severity != last {
			last = issue.Severity
			fmt.Fprintf(&b, "\n%s\n", severityNames[last])
		}
		where := "whole site"
		if !issue.SiteWide {
			where = plural(issue.AffectedPages, "page", "pages")
		}
		fmt.Fprintf(&b, "  %-52s %-11s %s\n", issue.Title, where, issue.ID)
	}
	for _, note := range r.Notes {
		fmt.Fprintf(&b, "\nNote: %s\n", note)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// CompareText writes a comparison for the terminal.
func CompareText(w io.Writer, d *audit.Diff) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\nScore %d to %d (%+d), grade %s to %s\n\n", d.Site, d.ScoreFrom, d.ScoreTo, d.ScoreTo-d.ScoreFrom, d.GradeFrom, d.GradeTo)
	for _, c := range d.Categories {
		fmt.Fprintf(&b, "  %-16s %3d to %3d  (%+d)\n", c.Name, c.From, c.To, c.To-c.From)
	}
	list := func(name string, issues []audit.Issue) {
		if len(issues) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n%s (%d)\n", name, len(issues))
		for _, issue := range issues {
			fmt.Fprintf(&b, "  %-6s  %s\n", severityNames[issue.Severity], issue.Title)
		}
	}
	list("Fixed", d.Fixed)
	list("New", d.New)
	if len(d.Remaining) > 0 {
		fmt.Fprintf(&b, "\nStill open (%d)\n", len(d.Remaining))
		for _, r := range d.Remaining {
			fmt.Fprintf(&b, "  %-6s  %s (%d places, was %d)\n", severityNames[r.Severity], r.Title, r.Now, r.Before)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return address
	}
	return u.Host
}

// pageName is how a page is named in a sentence.
func pageName(site, address string) string {
	if name := audit.Short(site, address); name != "/" {
		return name
	}
	return "the home page"
}

func waitText(ms int64) string {
	if ms < 1 {
		return "under 1 ms"
	}
	return fmt.Sprintf("%d ms", ms)
}

func slug(s string) string { return strings.ReplaceAll(strings.ToLower(s), " ", "-") }

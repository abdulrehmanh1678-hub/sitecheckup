// Command sitecheckup audits a website and writes a report for its owner.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/audit"
	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/crawl"
	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/demosite"
	"github.com/abdulrehmanh1678-hub/sitecheckup/internal/report"
)

// version is set by the release build.
var version = ""

const usage = `sitecheckup audits a website and writes a report you can hand to its owner.

Usage:
  sitecheckup audit <address> [flags]        crawl a site and write the report
  sitecheckup compare <old.json> <new.json>  show what changed between two audits
  sitecheckup demo [flags]                   audit a made-up site on this computer
  sitecheckup rules                          list every check
  sitecheckup version

Run "sitecheckup audit -h" for the flags. Audit only sites you own or have
been asked to look at.
`

// Exit codes.
const (
	exitOK       = 0
	exitError    = 1
	exitUsage    = 2
	exitLowScore = 3
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

type app struct {
	ctx    context.Context
	out    io.Writer
	errOut io.Writer
}

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	a := app{ctx, out, errOut}
	if len(args) == 0 {
		fmt.Fprint(errOut, usage)
		return exitUsage
	}
	switch command, rest := args[0], args[1:]; command {
	case "audit":
		return a.audit(rest)
	case "compare":
		return a.compare(rest)
	case "demo":
		return a.demo(rest)
	case "rules":
		return a.rules()
	case "version", "--version", "-v":
		fmt.Fprintln(out, "sitecheckup", toolVersion())
		return exitOK
	case "help", "--help", "-h":
		fmt.Fprint(out, usage)
		return exitOK
	default:
		fmt.Fprintf(errOut, "sitecheckup: there is no command called %q\n\n%s", command, usage)
		return exitUsage
	}
}

func toolVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func (a app) fail(err error) int {
	if errors.Is(err, context.Canceled) {
		err = errors.New("stopped")
	}
	fmt.Fprintln(a.errOut, "sitecheckup:", err)
	return exitError
}

// brandFlags adds the flags that put a name on a report.
type brandFlags struct {
	brand report.Branding
	logo  string
}

func (b *brandFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&b.brand.Client, "client", "", "the client's `name`, shown at the top of the report")
	fs.StringVar(&b.brand.PreparedBy, "prepared-by", "", "your `name` or business")
	fs.StringVar(&b.brand.Contact, "contact", "", "how to reach you, as `text`")
	fs.StringVar(&b.logo, "logo", "", "your logo, an image `file` stored inside the report")
	fs.StringVar(&b.brand.Color, "color", report.DefaultColor, "your brand color as `#rrggbb`")
}

func (b *brandFlags) load() (report.Branding, error) {
	if err := report.CheckColor(b.brand.Color); err != nil {
		return b.brand, err
	}
	if b.logo != "" {
		logo, err := report.LoadLogo(b.logo)
		if err != nil {
			return b.brand, err
		}
		b.brand.Logo = logo
	}
	return b.brand, nil
}

// parse accepts flags before and after the other arguments, which the flag
// package does not do by itself.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func (a app) flagSet(name, synopsis string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.errOut)
	fs.Usage = func() {
		fmt.Fprintf(a.errOut, "Usage: sitecheckup %s\n\n", synopsis)
		fs.PrintDefaults()
	}
	return fs
}

func usageCode(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	return exitUsage
}

func (a app) audit(args []string) int {
	fs := a.flagSet("audit", "audit <address> [flags]")
	var brand brandFlags
	brand.register(fs)
	var (
		pages    = fs.Int("max-pages", 50, "stop after reading this many pages")
		links    = fs.Int("max-links", 200, "check at most this many other links")
		rate     = fs.Float64("rate", 3, "requests per second to any one server, up to 20")
		timeout  = fs.Duration("timeout", 15*time.Second, "how long to wait for one answer")
		external = fs.Bool("external", true, "check links to other websites")
		exclude  = fs.String("exclude", "", "comma-separated `paths` to leave alone, such as /blog,/shop")
		ignore   = fs.String("ignore", "", "comma-separated `checks` to switch off (see \"sitecheckup rules\")")
		outDir   = fs.String("out", "reports", "`folder` for the report files")
		under    = fs.Int("fail-under", 0, "exit with code 3 when the score is below this")
		quiet    = fs.Bool("quiet", false, "print nothing but errors")
	)
	positional, err := parse(fs, args)
	if err != nil {
		return usageCode(err)
	}
	if len(positional) != 1 {
		fs.Usage()
		return exitUsage
	}
	switch {
	case *pages < 1 || *links < 1:
		err = errors.New("-max-pages and -max-links must be at least 1")
	case !(*rate > 0 && *rate <= 20):
		err = errors.New("-rate must be above 0 and at most 20 requests per second")
	case *timeout < time.Second:
		err = errors.New("-timeout must be at least 1s")
	}
	if err != nil {
		fmt.Fprintln(a.errOut, "sitecheckup:", err)
		return exitUsage
	}
	branding, err := brand.load()
	if err != nil {
		return a.fail(err)
	}
	ignored := list(*ignore)
	for _, id := range ignored {
		if audit.Lookup(id) == nil {
			return a.fail(fmt.Errorf("there is no check called %q; \"sitecheckup rules\" lists them", id))
		}
	}

	result, err := a.check(crawl.Options{
		Start: positional[0], MaxPages: *pages, MaxLinks: *links, Rate: *rate, Timeout: *timeout,
		SkipExternal: !*external, Exclude: list(*exclude),
	}, ignored, *quiet)
	if err != nil {
		return a.fail(err)
	}
	base := fileBase(result)
	written, err := save(*outDir, base, result, branding)
	if err != nil {
		return a.fail(err)
	}
	if !*quiet {
		if err := report.Text(a.out, result); err != nil {
			return a.fail(err)
		}
		fmt.Fprintf(a.out, "\nReport: %s\nData:   %s\n", written[0], written[1])
	}
	if result.Score < *under {
		fmt.Fprintf(a.errOut, "sitecheckup: the score is %d, below %d\n", result.Score, *under)
		return exitLowScore
	}
	return exitOK
}

func (a app) check(opts crawl.Options, ignore []string, quiet bool) (*audit.Report, error) {
	if !quiet && isTerminal(a.errOut) {
		opts.Progress = func(stage string, done int, address string) {
			if len(address) > 60 {
				address = address[:57] + "..."
			}
			fmt.Fprintf(a.errOut, "\r\x1b[K%s: %d  %s", stage, done, address)
		}
		defer fmt.Fprint(a.errOut, "\r\x1b[K")
	}
	site, err := crawl.Run(a.ctx, opts)
	if err != nil {
		return nil, err
	}
	return audit.Run(site, "sitecheckup "+toolVersion(), ignore)
}

func (a app) compare(args []string) int {
	fs := a.flagSet("compare", "compare <old.json> <new.json> [flags]")
	var brand brandFlags
	brand.register(fs)
	file := fs.String("html", "", "also write a progress report to this `file`")
	positional, err := parse(fs, args)
	if err != nil {
		return usageCode(err)
	}
	if len(positional) != 2 {
		fs.Usage()
		return exitUsage
	}
	branding, err := brand.load()
	if err != nil {
		return a.fail(err)
	}
	before, err := report.ReadJSON(positional[0])
	if err != nil {
		return a.fail(err)
	}
	after, err := report.ReadJSON(positional[1])
	if err != nil {
		return a.fail(err)
	}
	if hostname(before.Site) != hostname(after.Site) {
		return a.fail(fmt.Errorf("the reports are for different sites, %s and %s", hostname(before.Site), hostname(after.Site)))
	}
	if after.Generated.Before(before.Generated) {
		return a.fail(errors.New("the first report is newer than the second; give the older one first"))
	}
	diff := audit.Compare(before, after)
	if err := report.CompareText(a.out, diff); err != nil {
		return a.fail(err)
	}
	if *file != "" {
		if err := writeFile(*file, func(w io.Writer) error { return report.CompareHTML(w, diff, branding) }); err != nil {
			return a.fail(err)
		}
		fmt.Fprintf(a.out, "\nProgress report: %s\n", *file)
	}
	return exitOK
}

func (a app) demo(args []string) int {
	fs := a.flagSet("demo", "demo [flags]")
	outDir := fs.String("out", "demo-reports", "`folder` for the report files")
	serve := fs.String("serve", "", "only serve the broken site on this `port`, to look at it in a browser")
	fixed := fs.Bool("fixed", false, "with -serve, show the repaired site")
	positional, err := parse(fs, args)
	if err != nil {
		return usageCode(err)
	}
	if len(positional) > 0 {
		fs.Usage()
		return exitUsage
	}
	if *serve != "" {
		return a.serveDemo(*serve, *fixed)
	}

	branding := report.Branding{Client: "Crumb & Co.", PreparedBy: "Your Studio", Contact: "hello@yourstudio.example"}
	var results [2]*audit.Report
	for i, name := range []string{"before", "after"} {
		server, err := demosite.Start(i == 1)
		if err != nil {
			return a.fail(err)
		}
		results[i], err = a.check(crawl.Options{Start: server.URL, Transport: server.Transport}, nil, false)
		server.Close()
		if err != nil {
			return a.fail(err)
		}
		if _, err := save(*outDir, name, results[i], branding); err != nil {
			return a.fail(err)
		}
	}
	diff := audit.Compare(results[0], results[1])
	progress := filepath.Join(*outDir, "progress.html")
	if err := writeFile(progress, func(w io.Writer) error { return report.CompareHTML(w, diff, branding) }); err != nil {
		return a.fail(err)
	}
	if err := report.Text(a.out, results[0]); err != nil {
		return a.fail(err)
	}
	fmt.Fprintf(a.out, "\nThe site is made up and ran on this computer only. Open these in a browser:\n  %s\n  %s\n  %s\n",
		filepath.Join(*outDir, "before.html"), filepath.Join(*outDir, "after.html"), progress)
	return exitOK
}

func (a app) serveDemo(port string, fixed bool) int {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return a.fail(err)
	}
	server := &http.Server{Handler: demosite.Handler(fixed), ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(a.ctx, func() { _ = server.Close() })
	defer stop()
	fmt.Fprintf(a.out, "The demo site is at http://%s (Ctrl+C stops it)\n", listener.Addr())
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return a.fail(err)
	}
	return exitOK
}

func (a app) rules() int {
	for i, c := range audit.Categories {
		if i > 0 {
			fmt.Fprintln(a.out)
		}
		fmt.Fprintf(a.out, "%s (%.0f%% of the score)\n", c.Name, c.Weight*100)
		for _, rule := range audit.Rules {
			if rule.Category == c.Name {
				fmt.Fprintf(a.out, "  %-22s %-7s %s\n", rule.ID, rule.Severity, rule.Title)
			}
		}
	}
	return exitOK
}

// save writes the HTML and JSON files and returns their paths.
func save(dir, base string, r *audit.Report, brand report.Branding) ([]string, error) {
	page := filepath.Join(dir, base+".html")
	data := filepath.Join(dir, base+".json")
	if err := writeFile(page, func(w io.Writer) error { return report.HTML(w, r, brand) }); err != nil {
		return nil, err
	}
	if err := writeFile(data, func(w io.Writer) error { return report.JSON(w, r) }); err != nil {
		return nil, err
	}
	return []string{page, data}, nil
}

func writeFile(path string, write func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := write(f); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// fileBase names files after the site and the day, so audits of the same
// site can be kept side by side and compared.
func fileBase(r *audit.Report) string {
	host := strings.Map(func(c rune) rune {
		if c == '.' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' {
			return c
		}
		return '-'
	}, strings.ToLower(hostname(r.Site)))
	return host + "-" + r.Generated.Format("2006-01-02")
}

func hostname(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return address
	}
	return u.Host
}

func list(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

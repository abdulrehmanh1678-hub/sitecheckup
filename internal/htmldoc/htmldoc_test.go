package htmldoc

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func parse(t *testing.T, body string) *Document {
	t.Helper()
	base, _ := url.Parse("https://shop.example/dir/page.html")
	doc, err := Parse(strings.NewReader(body), base)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestHead(t *testing.T) {
	d := parse(t, `<!doctype html><html lang="en-GB"><head>
		<title> Bread
		 and  cakes </title>
		<meta name="Description" content=" Fresh  daily ">
		<meta name="viewport" content="width=device-width">
		<meta name="robots" content="NOINDEX, follow">
		<meta property="og:title" content="Bread"><meta property="og:image" content="">
		<link rel="canonical" href="/page"><link rel="stylesheet" href="a.css">
		<link rel="alternate stylesheet" href="b.css"><link rel="shortcut icon" href="/f.ico">
		<script src="a.js"></script><script src="b.js" defer></script><script type="module" src="c.js"></script>
		<script type="application/ld+json">{}</script></head>
		<body><script src="d.js"></script><svg><title>Not the title</title></svg></body></html>`)

	if !reflect.DeepEqual(d.Titles, []string{"Bread and cakes"}) {
		t.Errorf("Titles = %q", d.Titles)
	}
	if !reflect.DeepEqual(d.Descriptions, []string{"Fresh daily"}) {
		t.Errorf("Descriptions = %q", d.Descriptions)
	}
	if d.Lang != "en-GB" || !d.HasViewport || d.Robots != "noindex, follow" || d.StructuredData != 1 {
		t.Errorf("head facts wrong: %+v", d)
	}
	if !reflect.DeepEqual(d.OpenGraph, map[string]string{"og:title": "Bread"}) {
		t.Errorf("OpenGraph = %v", d.OpenGraph)
	}
	if !reflect.DeepEqual(d.Canonicals, []string{"https://shop.example/page"}) {
		t.Errorf("Canonicals = %v", d.Canonicals)
	}
	if !reflect.DeepEqual(d.Stylesheets, []string{"https://shop.example/dir/a.css"}) {
		t.Errorf("Stylesheets = %v", d.Stylesheets)
	}
	var blocking []string
	for _, s := range d.Scripts {
		if s.Blocking {
			blocking = append(blocking, s.URL)
		}
	}
	if len(d.Scripts) != 4 || !reflect.DeepEqual(blocking, []string{"https://shop.example/dir/a.js"}) {
		t.Errorf("Scripts = %+v", d.Scripts)
	}
}

func TestPolicyInMarkup(t *testing.T) {
	d := parse(t, `<head><meta http-equiv="content-security-policy" content=" default-src 'self' ">
		<meta http-equiv="Content-Security-Policy" content="img-src data:"><meta http-equiv="refresh" content="5"></head>
		<body><meta http-equiv="Content-Security-Policy" content="script-src 'none'"></body>`)
	if d.Policy != "default-src 'self', img-src data:" {
		t.Errorf("Policy = %q", d.Policy)
	}
}

func TestLinkNamesAndAddresses(t *testing.T) {
	d := parse(t, `
		<a href="other.html">Other</a>
		<a href="/x"><img src="i.png" alt="Home"></a>
		<a href="/y"><img src="i.png"></a>
		<a href="/z" aria-label="Basket"><svg></svg></a>
		<a href="/w" aria-labelledby="t"></a><span id="t">Terms</span>
		<a href="/v" title="Search"></a>
		<a href="mailto:a@shop.example">Mail</a>
		<a href="javascript:void(0)">Menu</a>
		<a href="http://[bad">Bad</a>
		<a href="/n" rel="noopener NoFollow">N</a>
		<div aria-hidden="true"><a href="/h"></a></div>
		<a name="old">no href</a>`)
	want := []struct{ url, name string }{
		{"https://shop.example/dir/other.html", "Other"},
		{"https://shop.example/x", "Home"},
		{"https://shop.example/y", ""},
		{"https://shop.example/z", "Basket"},
		{"https://shop.example/w", "Terms"},
		{"https://shop.example/v", "Search"},
		{"", "Mail"}, {"", "Menu"}, {"", "Bad"},
		{"https://shop.example/n", "N"},
		{"https://shop.example/h", ""},
	}
	if len(d.Links) != len(want) {
		t.Fatalf("got %d links, want %d", len(d.Links), len(want))
	}
	for i, w := range want {
		if d.Links[i].URL != w.url || d.Links[i].Name != w.name {
			t.Errorf("link %d = %q %q, want %q %q", i, d.Links[i].URL, d.Links[i].Name, w.url, w.name)
		}
	}
	if !d.Links[9].NoFollow || !d.Links[10].Hidden || !d.Anchors["old"] || !d.Anchors["t"] {
		t.Error("nofollow, hidden or anchors not recorded")
	}
}

func TestBaseHref(t *testing.T) {
	d := parse(t, `<head><link rel="stylesheet" href="s.css"><base href="/assets/"></head><a href="p">x</a>`)
	if d.Links[0].URL != "https://shop.example/assets/p" || d.Stylesheets[0] != "https://shop.example/assets/s.css" {
		t.Errorf("base href ignored: %v %v", d.Links[0].URL, d.Stylesheets)
	}
}

func TestImages(t *testing.T) {
	d := parse(t, `<img src="a.png"><img src="b.png" alt=""><img src="c.png" role="presentation">
		<img src="d.png" alt="D" width="10" height="20"><img src="data:image/png;base64,AA">`)
	if d.Images[0].HasAlt || !d.Images[1].HasAlt || !d.Images[2].Hidden || !d.Images[3].Sized || d.Images[0].Sized {
		t.Errorf("Images = %+v", d.Images)
	}
	if d.Images[4].URL != "" {
		t.Error("data: image should have no address to fetch")
	}
}

func TestFormFields(t *testing.T) {
	d := parse(t, `<form action="/send">
		<label for="a">Name</label><input id="a">
		<label>Email <input type="email"></label>
		<input aria-label="Phone">
		<input title="Town">
		<input type="hidden" name="token" value="secret"><input type="submit">
		<input type="text" name="q" placeholder="Search" value="private">
		<label for="empty"></label><textarea id="empty"></textarea>
		<select name="size"></select>
		<input type="password" aria-label="Password">
	</form><input type="image" src="go.png"><button></button><button><img alt="Close"></button><button aria-label="Menu"></button>`)
	if len(d.UnlabelledInput) != 3 {
		t.Errorf("UnlabelledInput = %q, want the search box, textarea and select", d.UnlabelledInput)
	}
	if strings.Contains(strings.Join(d.UnlabelledInput, ""), "private") {
		t.Error("snippets must not quote field values")
	}
	if len(d.NamelessButtons) != 2 {
		t.Errorf("NamelessButtons = %q", d.NamelessButtons)
	}
	if len(d.Forms) != 1 || d.Forms[0].Action != "https://shop.example/send" || !d.Forms[0].HasPassword {
		t.Errorf("Forms = %+v", d.Forms)
	}
}

func TestStructure(t *testing.T) {
	d := parse(t, `<h1>One</h1><h3>Two <em>words</em></h3><h2 hidden>No</h2>
		<p id="x">a b c</p><p id="x">d</p><p id="x">e</p>
		<script>not words here</script><noscript><img src="pixel.gif"></noscript>
		<iframe src="/map"></iframe><iframe src="/ok" title="Map"></iframe>`)
	if !reflect.DeepEqual(d.Headings, []Heading{{1, "One"}, {3, "Two words"}}) {
		t.Errorf("Headings = %v", d.Headings)
	}
	if !reflect.DeepEqual(d.DuplicateIDs, []string{"x"}) {
		t.Errorf("DuplicateIDs = %v", d.DuplicateIDs)
	}
	if d.Words != 8 {
		t.Errorf("Words = %d, want 8", d.Words)
	}
	if len(d.Images) != 0 || d.Frames[0].Titled || !d.Frames[1].Titled {
		t.Errorf("noscript or iframes read wrongly: %+v %+v", d.Images, d.Frames)
	}
}

func TestShorten(t *testing.T) {
	if got := Shorten("héllo", 4); got != "hél…" {
		t.Errorf("Shorten = %q", got)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(`<a href="//x"><h1><form><form><label><input>`)
	f.Fuzz(func(t *testing.T, body string) {
		base, _ := url.Parse("https://shop.example/")
		if _, err := Parse(strings.NewReader(body), base); err != nil {
			t.Skip()
		}
	})
}

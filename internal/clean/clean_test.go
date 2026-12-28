package clean

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestHTMLKeepsOnlyHarmlessMarkup(t *testing.T) {
	for given, want := range map[string]string{
		` <p>Some <b>bold</b> text</p> `:                     `<p>Some <b>bold</b> text</p>`,
		`<script>alert(1)</script>After`:                     `After`,
		`<a href="javascript:alert(1)" onclick="x()">it</a>`: `it`,
		`<img src="/media/img/a.png" onerror="x()">`:         `<img src="/media/img/a.png">`,
		`<iframe src="https://example.com"></iframe>`:        ``,
	} {
		if got := string(HTML(given)); got != want {
			t.Errorf("%s: got %s", given, got)
		}
	}
	if got := string(HTML(`<a href="https://example.com">it</a>`)); !strings.Contains(got, `target="_blank"`) || !strings.Contains(got, "noopener") {
		t.Errorf("got %s", got)
	}
}

func TestPlainHasOnlyWords(t *testing.T) {
	if got := Plain("<p>One &amp;\n two</p><p><i>three</i></p>"); got != "One & two three" {
		t.Errorf("got %q", got)
	}
}

func TestMatchesAreTheOutermost(t *testing.T) {
	page, err := html.Parse(strings.NewReader(`<div class="a x">one<div class="a">two</div></div><p class="a">three</p>`))
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for n := range Matches(page, Class("a")) {
		found = append(found, Text(n))
	}
	if strings.Join(found, " ") != "onetwo three" {
		t.Errorf("got %q", found)
	}
	if Find(page, Class("missing")) != nil || Attribute(nil, "class") != "" || Text(nil) != "" {
		t.Error("found what isn't there")
	}
}

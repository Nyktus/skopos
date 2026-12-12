// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"
)

// built returns the files of the build. Without one, the test is skipped,
// because go test works without Node.js; setting SKOPOS_REQUIRE_WEB_BUILD
// turns the skip into a failure.
func built(t *testing.T) fs.FS {
	t.Helper()
	files := Dist()
	if _, err := fs.Stat(files, "index.html"); err != nil {
		if os.Getenv("SKOPOS_REQUIRE_WEB_BUILD") != "" { //nolint:forbidigo // a switch of the test run, not configuration of Skopos
			t.Fatal("the web UI has not been built; run make web-build")
		}
		t.Skip("the web UI has not been built")
	}
	return files
}

func read(t *testing.T, files fs.FS, name string) string {
	t.Helper()
	b, err := fs.ReadFile(files, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func each(t *testing.T, files fs.FS, f func(name, text string)) {
	t.Helper()
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return err
		}
		switch path.Ext(name) {
		case ".html", ".js", ".css", ".svg":
			f(name, read(t, files, name))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

var (
	scriptTag     = regexp.MustCompile(`(?is)<script(?:\s[^>]*)?>`)
	scriptSource  = regexp.MustCompile(`(?i)\ssrc\s*=`)
	inlineHandler = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
	inlineStyle   = regexp.MustCompile(`(?i)<style[\s>]|\sstyle\s*=`)
	reference     = regexp.MustCompile(`(?i)(?:src|href)\s*=\s*["']([^"']+)["']`)
	absoluteURL   = regexp.MustCompile("(?i)https?://[a-z0-9._-]+|[\"'`]//[a-z0-9._-]+")
	codeFromText  = regexp.MustCompile(`new Function\(|\beval\(|document\.write\(`)
)

// The content security policy allows no inline script and no inline style,
// so the page must not contain any.
func TestIndexHoldsNoInlineCode(t *testing.T) {
	html := read(t, built(t), "index.html")
	for _, tag := range scriptTag.FindAllString(html, -1) {
		if !scriptSource.MatchString(tag) {
			t.Errorf("index.html has an inline script: %s", tag)
		}
	}
	if m := inlineHandler.FindString(html); m != "" {
		t.Errorf("index.html has an inline event handler: %q", m)
	}
	if m := inlineStyle.FindString(html); m != "" {
		t.Errorf("index.html has inline style: %q", m)
	}
}

// Every file that the page names is part of the build.
func TestIndexNamesOnlyFilesOfTheBuild(t *testing.T) {
	files := built(t)
	refs := reference.FindAllStringSubmatch(read(t, files, "index.html"), -1)
	if len(refs) == 0 {
		t.Fatal("index.html names no script")
	}
	for _, ref := range refs {
		if !strings.HasPrefix(ref[1], "/") || strings.HasPrefix(ref[1], "//") {
			t.Errorf("index.html names %q, which is not a path of the UI", ref[1])
			continue
		}
		if _, err := fs.Stat(files, strings.TrimPrefix(ref[1], "/")); err != nil {
			t.Errorf("index.html names %q, which the build does not contain", ref[1])
		}
	}
}

// The UI loads nothing from other hosts. Two strings are no address that
// anything requests: the SVG namespace, and the link to the documentation
// that Vue puts into the text of an error in the browser console, which is
// allowed only with that path.
func TestBuildNamesNoOtherHost(t *testing.T) {
	allowed := map[string]string{"//www.w3.org": "", "//vuejs.org": "/error-reference/"}
	each(t, built(t), func(name, text string) {
		for _, loc := range absoluteURL.FindAllStringIndex(text, -1) {
			m := text[loc[0]:loc[1]]
			_, host, _ := strings.Cut(m, "//")
			prefix, ok := allowed["//"+host]
			if !ok || !strings.HasPrefix(text[loc[1]:], prefix) {
				t.Errorf("%s names the host in %q", name, text[loc[0]:min(loc[1]+20, len(text))])
			}
		}
	})
}

// The runtime of Vue without its template compiler builds no code from text.
func TestBuildRunsNoTextAsCode(t *testing.T) {
	each(t, built(t), func(name, text string) {
		if path.Ext(name) != ".js" {
			return
		}
		if m := codeFromText.FindString(text); m != "" {
			t.Errorf("%s contains %s", name, m)
		}
	})
}

// The patterns find what they are for, also where the build gives them no
// chance to, so that a pattern that is too narrow fails here.
func TestPatternsFindWhatTheyAreFor(t *testing.T) {
	for _, text := range []string{"http://localhost:9000/x.js", "https://10.0.0.5/track", `"//intranet/x"`, `<script src="//cdn.example.com/a.js">`, "HTTPS://Example.COM"} {
		if !absoluteURL.MatchString(text) {
			t.Errorf("absoluteURL does not find %q", text)
		}
	}
	for _, text := range []string{"eval(x)", "window.eval(x)", "new Function(a)", "document.write(a)"} {
		if !codeFromText.MatchString(text) {
			t.Errorf("codeFromText does not find %q", text)
		}
	}
	for _, text := range []string{"reeval(x)", "retrieval(x)", "const evalx = 1"} {
		if codeFromText.MatchString(text) {
			t.Errorf("codeFromText finds %q, which is no call of eval", text)
		}
	}
	for _, tag := range []string{"<script>", "<SCRIPT type=module>", "<script\n>"} {
		if !scriptTag.MatchString(tag) || scriptSource.MatchString(tag) {
			t.Errorf("an inline script %q goes unnoticed", tag)
		}
	}
	for _, text := range []string{`<p style="x">`, "<style>", `<a onclick="x">`} {
		if !inlineStyle.MatchString(text) && !inlineHandler.MatchString(text) {
			t.Errorf("%q goes unnoticed", text)
		}
	}
}

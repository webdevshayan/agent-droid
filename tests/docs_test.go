package tests_test

// The docs site runtimes story (issue #6): a runtimes fragment must exist on
// the landing page, compare every supported runtime honestly, link the three
// driver/adapter/protocol docs, and be anchored from the README quickstart.
// These contracts pin the docs deliverable itself — the docs are the surface.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var (
	runtimesFrag = filepath.Join("..", "docs", "site", "frag-runtimes.html")
	siteIndex    = filepath.Join("..", "docs", "site", "index.html")
	readme       = filepath.Join("..", "README.md")
)

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func TestDocsRuntimesFragment(t *testing.T) {
	frag := readRepoFile(t, runtimesFrag)

	// Every runtime the CLI ships (or lands through the driver protocol)
	// must be covered by name.
	for _, runtime := range []string{"sim", "no-adb", "adb", "WineDroid"} {
		if !strings.Contains(frag, runtime) {
			t.Errorf("frag-runtimes.html: runtime %q not documented", runtime)
		}
	}

	// Pick guidance: the fragment must say when to choose each one, not just
	// list names. The decision axes are CI, real app behavior, real hardware.
	for _, axis := range []string{"CI", "real", "device"} {
		if !strings.Contains(frag, axis) {
			t.Errorf("frag-runtimes.html: pick-guidance axis %q missing", axis)
		}
	}

	// The three protocol docs must be linked so a runtime author can navigate
	// from "when to pick what" straight to the contract they implement.
	for _, doc := range []string{
		"core/docs/DRIVER_PROTOCOL.md",
		"core/docs/ADAPTERS.md",
		"core/docs/SESSION_PROTOCOL.md",
	} {
		if !strings.Contains(frag, doc) {
			t.Errorf("frag-runtimes.html: protocol doc %q not linked", doc)
		}
		if _, err := os.Stat(filepath.Join("..", doc)); err != nil {
			t.Errorf("linked protocol doc %q does not exist in the repo", doc)
		}
	}
}

func TestDocsSiteNavRoutesRuntimes(t *testing.T) {
	index := readRepoFile(t, siteIndex)
	if !strings.Contains(index, `hx-get="frag-runtimes.html"`) {
		t.Error("docs/site/index.html: no nav button loads frag-runtimes.html")
	}
}

func TestReadmeQuickstartAnchorsRuntimes(t *testing.T) {
	md := readRepoFile(t, readme)
	anchor := strings.Index(md, "## Try it in 30 seconds")
	if anchor < 0 {
		t.Fatal("README.md: 30-second quickstart section not found")
	}
	// Skip past the section heading itself, then cut at the next heading.
	lineEnd := strings.Index(md[anchor:], "\n")
	section := md[anchor+lineEnd:]
	if next := strings.Index(section, "\n## "); next >= 0 {
		section = section[:next]
	}
	if !strings.Contains(section, "docs/site/frag-runtimes.html") {
		t.Error("README.md quickstart: no anchor to the runtimes guide")
	}
}

package noadb

// White-box coverage for the pieces the exported surface cannot reach:
// view-tree translation rules and the hook address generator. The
// black-box lifecycle suite lives in noadb_test.go (package noadb_test),
// which drives the runtime through its public contract.

import (
	"strings"
	"testing"

	"github.com/webdevshayan/agent-droid/core/internal/uitree"
)

func TestTranslationPrunesBoundlessLeaves(t *testing.T) {
	root := &uitree.Node{
		Class:  "android.widget.FrameLayout",
		Bounds: uitree.Bounds{0, 0, 100, 200},
		Children: []*uitree.Node{
			// A measured, interesting child must survive.
			{Class: "android.widget.Button", Text: "Go", Bounds: uitree.Bounds{10, 10, 40, 20}},
			// A widget the runtime could not place: no bounds, no ref.
			{Class: "android.widget.TextView", Text: "unplaced"},
			// A container without its own geometry stays because its
			// children are measurable.
			{Class: "android.widget.LinearLayout", Bounds: uitree.Bounds{0, 0, 0, 0},
				Children: []*uitree.Node{
					{Class: "android.widget.Button", Text: "Deep", Bounds: uitree.Bounds{5, 5, 30, 15}},
				}},
			// A boundless leaf with no children anywhere below it goes.
			{Class: "android.widget.View", Bounds: uitree.Bounds{0, 0, 0, 0}},
		},
	}
	pruned := pruneBoundless(root)
	if err := uitree.Validate(pruned); err != nil {
		t.Fatalf("pruned tree invalid: %v", err)
	}
	raw, err := uitree.XML(pruned)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	out := string(raw)
	if !strings.Contains(out, `text="Go"`) || !strings.Contains(out, `text="Deep"`) {
		t.Fatalf("measured children were dropped:\n%s", out)
	}
	if strings.Contains(out, "unplaced") {
		t.Fatalf("a boundless leaf must not become a ref:\n%s", out)
	}
	if !strings.Contains(out, "LinearLayout") {
		t.Fatalf("a boundless container with measurable children must stay:\n%s", out)
	}
}

func TestTranslationRejectsImpossibleGeometry(t *testing.T) {
	root := &uitree.Node{Class: "root", Bounds: uitree.Bounds{-1, 0, 10, 10}}
	if err := uitree.Validate(root); err == nil {
		t.Fatal("negative origins must fail validation before any XML is rendered")
	}
}

func TestHookIDsAreUniqueAndHex(t *testing.T) {
	a, b := newHookID(), newHookID()
	if a == b {
		t.Fatal("two hook IDs collided")
	}
	if len(a) != 16 {
		t.Fatalf("hook id length = %d, want 16 hex characters", len(a))
	}
	for _, id := range []string{a, b} {
		for _, c := range id {
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
			if !isHex {
				t.Fatalf("hook id %q is not hex", id)
			}
		}
	}
}

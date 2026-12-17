package panel

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func nodeAttr(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func hasClass(node *html.Node, target string) bool {
	return slices.Contains(strings.Fields(nodeAttr(node, "class")), target)
}

func TestPanelViewsAreTopLevelInMain(t *testing.T) {
	raw, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("parse index.html: %v", err)
	}

	navViews := make([]string, 0)
	topLevelViews := make(map[string]bool)

	var walk func(node *html.Node, ancestorViewID string)
	walk = func(node *html.Node, ancestorViewID string) {
		nextAncestor := ancestorViewID
		if node.Type == html.ElementNode {
			if node.Data == "a" {
				if viewName := nodeAttr(node, "data-view"); viewName != "" {
					navViews = append(navViews, viewName)
				}
			}
			if node.Data == "section" && hasClass(node, "view") {
				viewID := nodeAttr(node, "id")
				if ancestorViewID != "" {
					t.Errorf("view %q must not be nested inside view %q", viewID, ancestorViewID)
				}
				if node.Parent == nil || node.Parent.Data != "div" || !hasClass(node.Parent, "main") {
					t.Errorf("view %q must be a direct child of div.main", viewID)
				}
				topLevelViews[viewID] = true
				nextAncestor = viewID
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child, nextAncestor)
		}
	}
	walk(doc, "")

	if len(navViews) == 0 {
		t.Fatal("no nav data-view links found in index.html")
	}
	for _, viewName := range navViews {
		wantID := "view-" + viewName
		if !topLevelViews[wantID] {
			t.Errorf("nav view %q missing top-level section #%s", viewName, wantID)
		}
	}
}

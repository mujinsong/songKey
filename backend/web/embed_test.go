package web

import (
	"io/fs"
	"regexp"
	"testing"
)

func TestEmbeddedAssetsAndDOMIDContract(t *testing.T) {
	files := []string{
		"index.html",
		"assets/app.js",
		"assets/graph.js",
		"assets/style.css",
	}
	contents := make(map[string]string, len(files))
	for _, f := range files {
		data, err := fs.ReadFile(AssetsFS, f)
		if err != nil {
			t.Fatalf("read embedded %s failed: %v", f, err)
		}
		if len(data) == 0 {
			t.Fatalf("embedded %s must not be empty", f)
		}
		contents[f] = string(data)
	}

	idRe := regexp.MustCompile(`\bid="([^"]+)"`)
	htmlIDs := make(map[string]bool)
	for _, m := range idRe.FindAllStringSubmatch(contents["index.html"], -1) {
		htmlIDs[m[1]] = true
	}

	tabRe := regexp.MustCompile(`data-tab="([^"]+)"`)
	tabs := tabRe.FindAllStringSubmatch(contents["index.html"], -1)
	if len(tabs) == 0 {
		t.Fatalf("expected data-tab buttons in index.html")
	}
	for _, m := range tabs {
		tabPanelID := "tab-" + m[1]
		if !htmlIDs[tabPanelID] {
			t.Fatalf("index.html declares data-tab=%q but lacks id=%q", m[1], tabPanelID)
		}
	}

	jsIDRe := regexp.MustCompile(`\$\("([^"]+)"\)`)
	jsMatches := jsIDRe.FindAllStringSubmatch(contents["assets/app.js"], -1)
	if len(jsMatches) == 0 {
		t.Fatalf("expected $(\"...\") lookups in assets/app.js")
	}
	for _, m := range jsMatches {
		if !htmlIDs[m[1]] {
			t.Fatalf("assets/app.js references missing DOM id=%q not present in index.html", m[1])
		}
	}
}

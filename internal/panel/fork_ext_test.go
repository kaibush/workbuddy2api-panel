package panel

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestForkExtScriptServedAndFingerprinted(t *testing.T) {
	p := newTestPanel()

	page := httptest.NewRecorder()
	p.ServeHTTP(page, httptest.NewRequest("GET", "/panel/", nil))
	if page.Code != http.StatusOK {
		t.Fatalf("index code=%d want 200", page.Code)
	}
	body := page.Body.String()

	extRec := httptest.NewRecorder()
	p.ServeHTTP(extRec, httptest.NewRequest("GET", "/panel/fork_ext.js", nil))
	if extRec.Code != http.StatusOK {
		t.Fatalf("fork_ext.js code=%d want 200", extRec.Code)
	}
	if ct := extRec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("Content-Type=%q want javascript", ct)
	}
	if extRec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control=%q want no-store", extRec.Header().Get("Cache-Control"))
	}
	if extRec.Header().Get("Content-Security-Policy") == "" {
		t.Error("fork_ext.js missing CSP header")
	}

	sum := sha256.Sum256(extRec.Body.Bytes())
	wantTag := `<script src="fork_ext.js?v=` + hex.EncodeToString(sum[:8]) + `"></script>`
	iApp := strings.Index(body, `<script src="app.js?v=`)
	iExt := strings.Index(body, wantTag)
	if iExt < 0 {
		t.Fatalf("index page missing fingerprinted fork_ext.js tag %s", wantTag)
	}
	if iApp < 0 || iExt < iApp {
		t.Errorf("fork_ext.js must load after app.js: app@%d ext@%d", iApp, iExt)
	}
}

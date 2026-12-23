package panel

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
)

func makeDetailTestJWT(t *testing.T, payload map[string]any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT"})
	body, _ := json.Marshal(payload)
	return base64.RawURLEncoding.EncodeToString(hdr) + "." +
		base64.RawURLEncoding.EncodeToString(body) + ".signature-secret-xyz"
}

func TestAccountDetailEndpoint(t *testing.T) {
	dir := t.TempDir()
	authPath := filepath.Join(dir, "acct-1.json")
	if err := os.WriteFile(authPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	importTime := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(authPath, importTime, importTime); err != nil {
		t.Fatal(err)
	}

	token := makeDetailTestJWT(t, map[string]any{
		"email":              "dev@example.com",
		"email_verified":     true,
		"preferred_username": "dev_user",
		"iss":                "https://www.workbuddy.ai/auth/realms/copilot",
		"azp":                "console",
		"auth_time":          time.Date(2026, 11, 2, 11, 55, 0, 0, time.UTC).Unix(),
		"exp":                time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC).Unix(),
	})

	accountPool := pool.New(filepath.Join(dir, "state.json"))
	accountPool.Add(&auth.Auth{
		UID:          "u-detail-1",
		Nickname:     "dev_user",
		AccessToken:  token,
		RefreshToken: "refresh-token-do-not-leak",
		Domain:       "www.workbuddy.ai",
		FilePath:     authPath,
	})

	p := New(Config{Pool: accountPool})

	req := httptest.NewRequest(http.MethodGet, "/panel/api/accounts/u-detail-1/detail", nil)
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	rawBody := rec.Body.String()
	if strings.Contains(rawBody, "signature-secret-xyz") || strings.Contains(rawBody, "refresh-token-do-not-leak") {
		t.Fatalf("detail response must never expose tokens: %s", rawBody)
	}

	var resp accountDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Email != "dev@example.com" {
		t.Fatalf("email=%q, want dev@example.com", resp.Email)
	}
	if resp.PreferredUsername != "dev_user" {
		t.Fatalf("preferred_username=%q, want dev_user", resp.PreferredUsername)
	}
	if !resp.ImportedAt.Equal(importTime) {
		t.Fatalf("imported_at=%v, want %v", resp.ImportedAt, importTime)
	}
	if resp.AuthProvider != "" {
		t.Fatalf("expected empty auth_provider when upstream omits it, got %q", resp.AuthProvider)
	}
	if resp.AuthProviderNote == "" {
		t.Fatalf("expected helpful auth_provider_note when auth_provider is absent")
	}
	if resp.FileName != "acct-1.json" {
		t.Fatalf("file_name=%q, want acct-1.json", resp.FileName)
	}

	notFoundReq := httptest.NewRequest(http.MethodGet, "/panel/api/accounts/missing/detail", nil)
	notFoundRec := httptest.NewRecorder()
	p.ServeHTTP(notFoundRec, notFoundReq)
	if notFoundRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown uid, got %d", notFoundRec.Code)
	}
}

func TestAccountDetailFrontendMarkers(t *testing.T) {
	html := readPanelFile(t, "index.html")
	js := readPanelFile(t, "app.js")
	ext := readPanelFile(t, "fork_ext.js")
	for _, marker := range []string{`id="thAccImported"`, "导入时间", `id="accDetailVeil"`, `id="accDetailBody"`} {
		if !strings.Contains(html, marker) {
			t.Errorf("index.html missing marker %q", marker)
		}
	}
	for _, marker := range []string{`data-a="detail"`, "s.imported_at"} {
		if !strings.Contains(js, marker) {
			t.Errorf("app.js missing marker %q", marker)
		}
	}
	for _, marker := range []string{"accImportSort", "renderAccountDetail(", "openAccountDetail(", `button[data-a="detail"]`} {
		if !strings.Contains(ext, marker) {
			t.Errorf("fork_ext.js missing marker %q", marker)
		}
	}
}

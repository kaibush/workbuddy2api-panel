package auth

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func makeTestJWT(t *testing.T, payload map[string]any) string {
	t.Helper()
	headerRaw, err := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		t.Fatal(err)
	}
	payloadRaw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(headerRaw) + "." +
		base64.RawURLEncoding.EncodeToString(payloadRaw) + ".sig"
}

func TestDecodeJWTClaimsAndDetailMeta(t *testing.T) {
	authTime := time.Date(2026, 11, 10, 8, 30, 0, 0, time.UTC)
	issuedAt := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	expiresAt := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	token := makeTestJWT(t, map[string]any{
		"sub":                "sub-123",
		"iss":                "https://www.workbuddy.ai/auth/realms/copilot",
		"azp":                "console",
		"scope":              "openid email profile",
		"email":              "alice@example.com",
		"email_verified":     true,
		"preferred_username": "alice_dev",
		"name":               "Alice",
		"auth_time":          authTime.Unix(),
		"iat":                issuedAt.Unix(),
		"exp":                expiresAt.Unix(),
	})

	dir := t.TempDir()
	filePath := filepath.Join(dir, "alice.json")
	if err := os.WriteFile(filePath, []byte(`{"account":{"uid":"u1"},"auth":{"accessToken":"secret"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	acct := &Auth{
		UID:          "u1",
		Nickname:     "alice_dev",
		AccessToken:  token,
		RefreshToken: "refresh-secret",
		ExpiresAt:    expiresAt.Unix(),
		Domain:       "www.workbuddy.ai",
		realm:        "global",
		FilePath:     filePath,
	}

	meta := acct.DetailMeta()
	if !meta.IsJWT || meta.CredentialKind != "oauth_jwt" {
		t.Fatalf("expected oauth_jwt, got is_jwt=%v kind=%q", meta.IsJWT, meta.CredentialKind)
	}
	if meta.Email != "alice@example.com" {
		t.Fatalf("email=%q, want alice@example.com", meta.Email)
	}
	if meta.EmailVerified == nil || !*meta.EmailVerified {
		t.Fatalf("expected email_verified=true, got %v", meta.EmailVerified)
	}
	if meta.PreferredUsername != "alice_dev" || meta.Name != "Alice" {
		t.Fatalf("unexpected username/name: %q / %q", meta.PreferredUsername, meta.Name)
	}
	if meta.Provider != "" {
		t.Fatalf("expected empty provider when upstream does not provide one, got %q", meta.Provider)
	}
	if !meta.AuthTime.Equal(authTime) || !meta.IssuedAt.Equal(issuedAt) || !meta.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("unexpected timestamps: auth=%v iat=%v exp=%v", meta.AuthTime, meta.IssuedAt, meta.ExpiresAt)
	}
	if meta.FileName != "alice.json" {
		t.Fatalf("file_name=%q, want basename alice.json", meta.FileName)
	}
	if !meta.HasRefresh {
		t.Fatalf("expected HasRefresh=true")
	}
}

func TestDetailMetaExplicitProviderFromJWTAndFile(t *testing.T) {
	jwtWithProvider := makeTestJWT(t, map[string]any{
		"email":             "octo@example.com",
		"identity_provider": "github",
	})
	claims := DecodeJWTClaims(jwtWithProvider)
	if claims.Provider != "GitHub" {
		t.Fatalf("provider=%q, want GitHub", claims.Provider)
	}

	dir := t.TempDir()
	filePath := filepath.Join(dir, "x_acct.json")
	if err := os.WriteFile(filePath, []byte(`{"account":{"uid":"u2","email":"xuser@example.com","provider":"twitter"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	acct := &Auth{
		UID:         "u2",
		AccessToken: "plain-opaque-token",
		FilePath:    filePath,
	}
	meta := acct.DetailMeta()
	if meta.Email != "xuser@example.com" || meta.Provider != "X (Twitter)" {
		t.Fatalf("unexpected file metadata: email=%q provider=%q", meta.Email, meta.Provider)
	}
}

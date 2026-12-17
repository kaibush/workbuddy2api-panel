package auth

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type ProfileClaims struct {
	Email             string    `json:"email,omitempty"`
	EmailVerified     *bool     `json:"email_verified,omitempty"`
	PreferredUsername string    `json:"preferred_username,omitempty"`
	Name              string    `json:"name,omitempty"`
	GivenName         string    `json:"given_name,omitempty"`
	FamilyName        string    `json:"family_name,omitempty"`
	Subject           string    `json:"subject,omitempty"`
	Issuer            string    `json:"issuer,omitempty"`
	ClientID          string    `json:"client_id,omitempty"`
	Scope             string    `json:"scope,omitempty"`
	Provider          string    `json:"provider,omitempty"`
	AuthTime          time.Time `json:"auth_time,omitempty"`
	IssuedAt          time.Time `json:"issued_at,omitempty"`
	ExpiresAt         time.Time `json:"expires_at,omitempty"`
	IsJWT             bool      `json:"is_jwt"`
}

type DetailMeta struct {
	ProfileClaims
	CredentialKind string `json:"credential_kind"`
	Domain         string `json:"domain,omitempty"`
	Realm          string `json:"realm,omitempty"`
	EnterpriseID   string `json:"enterprise_id,omitempty"`
	FileName       string `json:"file_name,omitempty"`
	HasRefresh     bool   `json:"has_refresh"`
	EncryptedFile  bool   `json:"encrypted_file,omitempty"`
}

func DecodeJWTClaims(token string) ProfileClaims {
	token = strings.TrimSpace(token)
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[1] == "" {
		return ProfileClaims{}
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return ProfileClaims{}
		}
	}
	var raw map[string]any
	if err := json.Unmarshal(payload, &raw); err != nil || raw == nil {
		return ProfileClaims{}
	}
	claims := ProfileClaims{
		IsJWT:             true,
		Email:             stringClaim(raw, "email"),
		PreferredUsername: stringClaim(raw, "preferred_username", "username"),
		Name:              stringClaim(raw, "name"),
		GivenName:         stringClaim(raw, "given_name"),
		FamilyName:        stringClaim(raw, "family_name"),
		Subject:           stringClaim(raw, "sub"),
		Issuer:            stringClaim(raw, "iss"),
		ClientID:          stringClaim(raw, "azp", "client_id"),
		Scope:             stringClaim(raw, "scope"),
		Provider:          extractProvider(raw),
		AuthTime:          unixTimeClaim(raw, "auth_time"),
		IssuedAt:          unixTimeClaim(raw, "iat"),
		ExpiresAt:         unixTimeClaim(raw, "exp"),
	}
	if verified, ok := raw["email_verified"].(bool); ok {
		claims.EmailVerified = &verified
	}
	return claims
}

func (a *Auth) DetailMeta() DetailMeta {
	if a == nil {
		return DetailMeta{CredentialKind: "unknown"}
	}
	a.mu.Lock()
	token := a.AccessToken
	expiresAt := a.ExpiresAt
	domain := a.Domain
	realm := a.realmLocked()
	enterpriseID := strings.TrimSpace(a.EnterpriseID)
	filePath := a.FilePath
	hasRefresh := strings.TrimSpace(a.RefreshToken) != ""
	isAPIKey := a.isAPIKeyLocked()
	encrypted := len(a.wbSealed) > 0
	doc := a.wbDoc
	a.mu.Unlock()

	claims := DecodeJWTClaims(token)
	if claims.ExpiresAt.IsZero() && expiresAt > 0 {
		claims.ExpiresAt = time.Unix(expiresAt, 0).UTC()
	}

	kind := "token"
	switch {
	case isAPIKey:
		kind = "api_key"
	case encrypted:
		kind = "desktop_encrypted"
	case claims.IsJWT:
		kind = "oauth_jwt"
	}

	mergeDocMetadata(&claims, doc)
	if (claims.Email == "" || claims.Provider == "") && filePath != "" {
		if fileDoc := readAuthFileDoc(filePath); fileDoc != nil {
			mergeDocMetadata(&claims, fileDoc)
		}
	}

	fileName := ""
	if filePath != "" {
		fileName = filepath.Base(filePath)
	}
	return DetailMeta{
		ProfileClaims:  claims,
		CredentialKind: kind,
		Domain:         domain,
		Realm:          realm,
		EnterpriseID:   enterpriseID,
		FileName:       fileName,
		HasRefresh:     hasRefresh,
		EncryptedFile:  encrypted,
	}
}

func readAuthFileDoc(path string) map[string]any {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil
	}
	return doc
}

func mergeDocMetadata(claims *ProfileClaims, doc map[string]any) {
	if claims == nil || len(doc) == 0 {
		return
	}
	maps := []map[string]any{doc}
	for _, nestedKey := range []string{"account", "auth", "user", "profile"} {
		if sub, ok := doc[nestedKey].(map[string]any); ok {
			maps = append(maps, sub)
		}
	}
	for _, section := range maps {
		if claims.Email == "" {
			claims.Email = stringClaim(section, "email", "mail")
		}
		if claims.PreferredUsername == "" {
			claims.PreferredUsername = stringClaim(section, "preferred_username", "username", "login")
		}
		if claims.Provider == "" {
			claims.Provider = extractProvider(section)
		}
	}
}

func extractProvider(raw map[string]any) string {
	val := stringClaim(raw,
		"identity_provider",
		"idp",
		"provider",
		"login_provider",
		"auth_provider",
		"oauth_provider",
		"federated_identity_provider",
		"loginType",
		"login_type",
	)
	if val != "" {
		return normalizeProvider(val)
	}
	if amr, ok := raw["amr"].([]any); ok {
		for _, item := range amr {
			text, ok := item.(string)
			if !ok {
				continue
			}
			if norm := knownSocialProvider(text); norm != "" {
				return norm
			}
		}
	}
	return ""
}

func normalizeProvider(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if known := knownSocialProvider(trimmed); known != "" {
		return known
	}
	return trimmed
}

func knownSocialProvider(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "github", "gh":
		return "GitHub"
	case "x", "twitter", "twitter-oauth2", "x-oauth2":
		return "X (Twitter)"
	case "google", "google-oauth2":
		return "Google"
	case "wechat", "weixin":
		return "WeChat"
	case "qq":
		return "QQ"
	case "microsoft", "azure", "entra":
		return "Microsoft"
	case "apple":
		return "Apple"
	default:
		return ""
	}
}

func stringClaim(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		if val, ok := raw[key].(string); ok {
			trimmed := strings.TrimSpace(val)
			if trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func unixTimeClaim(raw map[string]any, key string) time.Time {
	val, ok := raw[key]
	if !ok || val == nil {
		return time.Time{}
	}
	switch num := val.(type) {
	case float64:
		return unixSecondsOrMillis(int64(num))
	case int64:
		return unixSecondsOrMillis(num)
	case json.Number:
		parsed, err := num.Int64()
		if err == nil {
			return unixSecondsOrMillis(parsed)
		}
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(num), 10, 64)
		if err == nil {
			return unixSecondsOrMillis(parsed)
		}
	}
	return time.Time{}
}

func unixSecondsOrMillis(raw int64) time.Time {
	if raw <= 0 {
		return time.Time{}
	}
	if raw > 1e12 {
		return time.UnixMilli(raw).UTC()
	}
	return time.Unix(raw, 0).UTC()
}

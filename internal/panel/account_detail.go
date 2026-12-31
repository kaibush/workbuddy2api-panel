package panel

import (
	"net/http"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/proxypool"
)

type accountDetailResponse struct {
	UID               string    `json:"uid"`
	Nickname          string    `json:"nickname,omitempty"`
	Remark            string    `json:"remark,omitempty"`
	Group             string    `json:"group,omitempty"`
	Realm             string    `json:"realm"`
	Domain            string    `json:"domain,omitempty"`
	Enterprise        bool      `json:"enterprise,omitempty"`
	EnterpriseID      string    `json:"enterprise_id,omitempty"`
	APIKey            bool      `json:"api_key,omitempty"`
	AuthState         string    `json:"auth_state"`
	Disabled          bool      `json:"disabled,omitempty"`
	DisabledAt        string    `json:"disabled_at,omitempty"`
	Paused            bool      `json:"paused,omitempty"`
	Reason            string    `json:"reason,omitempty"`
	ImportedAt        time.Time `json:"imported_at,omitempty"`
	LastSuccess       time.Time `json:"last_success,omitempty"`
	LastErr           time.Time `json:"last_err,omitempty"`
	SuccessCount      int64     `json:"success_count"`
	ErrTotal          int64     `json:"err_total"`
	Credits           int64     `json:"credits"`
	CreditsTotal      int64     `json:"credits_total,omitempty"`
	CreditsRaw        int64     `json:"credits_raw,omitempty"`
	CredentialKind    string    `json:"credential_kind"`
	EncryptedFile     bool      `json:"encrypted_file,omitempty"`
	HasRefresh        bool      `json:"has_refresh"`
	FileName          string    `json:"file_name,omitempty"`
	Email             string    `json:"email,omitempty"`
	EmailVerified     *bool     `json:"email_verified,omitempty"`
	PreferredUsername string    `json:"preferred_username,omitempty"`
	Name              string    `json:"name,omitempty"`
	Subject           string    `json:"subject,omitempty"`
	Issuer            string    `json:"issuer,omitempty"`
	ClientID          string    `json:"client_id,omitempty"`
	Scope             string    `json:"scope,omitempty"`
	AuthProvider      string    `json:"auth_provider,omitempty"`
	AuthProviderNote  string    `json:"auth_provider_note,omitempty"`
	AuthTime          time.Time `json:"auth_time,omitempty"`
	IssuedAt          time.Time `json:"issued_at,omitempty"`
	AccessExpires     time.Time `json:"access_expires,omitempty"`
	ProxyMode         string    `json:"proxy_mode,omitempty"`
	ProxyID           string    `json:"proxy_id,omitempty"`
	ProxyName         string    `json:"proxy_name,omitempty"`

	RecentExits      []proxypool.ExitRecord `json:"recent_exits,omitempty"`
	ExitHistoryError bool                   `json:"exit_history_error,omitempty"`
}

func (p *Panel) accountDetail(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Pool == nil {
		writeErr(w, http.StatusNotImplemented, "pool not configured")
		return
	}
	uid := strings.TrimSpace(r.PathValue("uid"))
	if uid == "" {
		writeErr(w, http.StatusBadRequest, "missing uid")
		return
	}
	status, ok := p.cfg.Pool.Status(uid)
	if !ok {
		writeErr(w, http.StatusNotFound, "account not found")
		return
	}
	account := p.cfg.Pool.AuthByUID(uid)
	meta := account.DetailMeta()

	expires := status.AccessExpires
	if expires.IsZero() {
		expires = meta.ExpiresAt
	}

	providerNote := ""
	if meta.Provider == "" {
		switch {
		case meta.CredentialKind == "api_key":
			providerNote = "静态 API Key（非 OAuth 第三方授权）"
		case meta.IsJWT:
			providerNote = "上游凭证与账号接口未暴露第三方授权来源（如 GitHub / X），当前仅能展示注册邮箱与登录用户名"
		default:
			providerNote = "当前凭证不含第三方授权来源信息"
		}
	}

	resp := accountDetailResponse{
		UID:               status.UID,
		Nickname:          status.Nickname,
		Remark:            status.Remark,
		Group:             status.Group,
		Realm:             status.Realm,
		Domain:            detailFirstNonEmpty(status.Domain, meta.Domain),
		Enterprise:        status.Enterprise,
		EnterpriseID:      meta.EnterpriseID,
		APIKey:            status.APIKey,
		AuthState:         status.AuthState,
		Disabled:          status.Disabled,
		DisabledAt:        status.DisabledAt,
		Paused:            status.Paused,
		Reason:            status.Reason,
		ImportedAt:        status.ImportedAt,
		LastSuccess:       status.LastSuccessTime,
		LastErr:           status.LastErrTime,
		SuccessCount:      status.SuccessCount,
		ErrTotal:          status.ErrTotal,
		Credits:           status.Credits,
		CreditsTotal:      status.CreditsTotal,
		CreditsRaw:        status.CreditsRaw,
		CredentialKind:    meta.CredentialKind,
		EncryptedFile:     meta.EncryptedFile,
		HasRefresh:        meta.HasRefresh,
		FileName:          meta.FileName,
		Email:             meta.Email,
		EmailVerified:     meta.EmailVerified,
		PreferredUsername: meta.PreferredUsername,
		Name:              meta.Name,
		Subject:           meta.Subject,
		Issuer:            meta.Issuer,
		ClientID:          meta.ClientID,
		Scope:             meta.Scope,
		AuthProvider:      meta.Provider,
		AuthProviderNote:  providerNote,
		AuthTime:          meta.AuthTime,
		IssuedAt:          meta.IssuedAt,
		AccessExpires:     expires,
	}

	if p.cfg.ProxyPool != nil {
		exits, err := p.cfg.ProxyPool.RecentExits(uid)
		resp.RecentExits = exits
		resp.ExitHistoryError = err != nil
		snap := p.cfg.ProxyPool.Snapshot()
		if binding, exists := snap.Bindings[uid]; exists && binding.Mode != "" {
			resp.ProxyMode = binding.Mode
			resp.ProxyID = binding.ProxyID
			if binding.ProxyID != "" {
				for _, node := range snap.Proxies {
					if node.ID == binding.ProxyID {
						resp.ProxyName = detailFirstNonEmpty(node.Name, node.URL)
						break
					}
				}
			}
		} else {
			resp.ProxyMode = "default"
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func detailFirstNonEmpty(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

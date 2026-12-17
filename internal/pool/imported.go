package pool

import (
	"os"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
)

func inferImportedAt(account *auth.Auth) time.Time {
	if account != nil && account.FilePath != "" {
		if info, err := os.Stat(account.FilePath); err == nil && !info.ModTime().IsZero() {
			return info.ModTime().UTC()
		}
	}
	return time.Now().UTC()
}

func ensureImportedAt(item *entry, account *auth.Auth) bool {
	if item == nil || !item.importedAt.IsZero() {
		return false
	}
	item.importedAt = inferImportedAt(account)
	return true
}

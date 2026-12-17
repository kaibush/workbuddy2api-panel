package pool

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
)

func TestImportedAtBackfillAndPersistenceAcrossRefresh(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	authPath := filepath.Join(dir, "u1.json")
	if err := os.WriteFile(authPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	originalModTime := time.Date(2026, 10, 26, 4, 15, 0, 0, time.UTC)
	if err := os.Chtimes(authPath, originalModTime, originalModTime); err != nil {
		t.Fatal(err)
	}

	pool1 := New(statePath)
	pool1.SyncToDir([]*auth.Auth{{UID: "u1", FilePath: authPath}})
	status1, ok := pool1.Status("u1")
	if !ok {
		t.Fatal("expected u1 in pool")
	}
	if !status1.ImportedAt.Equal(originalModTime) {
		t.Fatalf("imported_at=%v, want %v", status1.ImportedAt, originalModTime)
	}
	pool1.Flush()

	refreshedModTime := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	if err := os.Chtimes(authPath, refreshedModTime, refreshedModTime); err != nil {
		t.Fatal(err)
	}

	pool2 := New(statePath)
	pool2.SyncToDir([]*auth.Auth{{UID: "u1", FilePath: authPath}})
	status2, ok := pool2.Status("u1")
	if !ok {
		t.Fatal("expected u1 after reload")
	}
	if !status2.ImportedAt.Equal(originalModTime) {
		t.Fatalf("imported_at overwritten after token refresh: got %v, want %v", status2.ImportedAt, originalModTime)
	}
}

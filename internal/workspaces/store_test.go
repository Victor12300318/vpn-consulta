package workspaces

import (
	"path/filepath"
	"testing"
)

func TestStoreLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "workspaces.json")

	s, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	// Create workspace
	ws, err := s.Create(CreateInput{
		Name:   "GEAP Produção",
		APIKey: "sk_test_1234567890abcdef",
		Color:  "#142B4A",
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if ws.ID == "" {
		t.Fatal("expected generated workspace ID")
	}
	if ws.MaskedKey == "sk_test_1234567890abcdef" || ws.MaskedKey == "" {
		t.Fatalf("expected masked key, got %q", ws.MaskedKey)
	}

	// Reload from disk to verify atomic persistence
	s2, err := NewStore(path)
	if err != nil {
		t.Fatalf("reload NewStore failed: %v", err)
	}
	list := s2.ListPublic()
	if len(list) != 1 || list[0].Name != "GEAP Produção" || !list[0].Enabled {
		t.Fatalf("unexpected persisted list: %+v", list)
	}

	// Update workspace (toggle disabled + rename)
	disabled := false
	updated, err := s2.Update(ws.ID, UpdateInput{
		Name:    strPtr("GEAP Staging"),
		Enabled: &disabled,
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if updated.Name != "GEAP Staging" || updated.Enabled {
		t.Fatalf("unexpected updated workspace: %+v", updated)
	}

	// Duplicate APIKey prevention
	if _, err := s2.Create(CreateInput{
		Name:   "Duplicate",
		APIKey: "sk_test_1234567890abcdef",
	}); err == nil {
		t.Fatal("expected duplicate API key error, got nil")
	}

	// Delete workspace
	if err := s2.Delete(ws.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if got := len(s2.ListPublic()); got != 0 {
		t.Fatalf("expected 0 workspaces after delete, got %d", got)
	}
}

func strPtr(s string) *string { return &s }

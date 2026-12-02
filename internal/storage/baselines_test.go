package storage

import (
	"context"
	"path/filepath"
	"testing"
)

// Learned expected-status baselines: CRUD, upsert keeps learned_at, persistence
// across reopen (issue #5).
func TestCheckBaselinesCRUD(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir, Options{})
	ctx := context.Background()

	if _, found, err := s.GetCheckBaseline(ctx, "http-check"); err != nil || found {
		t.Fatalf("GetCheckBaseline on empty table = %v, %v; want not found", found, err)
	}

	if err := s.SetCheckBaseline(ctx, "http-check", 204); err != nil {
		t.Fatalf("SetCheckBaseline: %v", err)
	}
	st, found, err := s.GetCheckBaseline(ctx, "http-check")
	if err != nil || !found || st != 204 {
		t.Fatalf("GetCheckBaseline = %d, %v, %v; want 204, true, nil", st, found, err)
	}

	// Re-set (re-learn): value replaced, learned_at kept.
	if err := s.SetCheckBaseline(ctx, "http-check", 200); err != nil {
		t.Fatalf("SetCheckBaseline again: %v", err)
	}
	list, err := s.ListCheckBaselines(ctx)
	if err != nil {
		t.Fatalf("ListCheckBaselines: %v", err)
	}
	if len(list) != 1 || list[0].CheckID != "http-check" || list[0].ExpectedStatus != 200 {
		t.Fatalf("ListCheckBaselines = %+v; want one row http-check/200", list)
	}
	if !list[0].LearnedAt.Equal(t0) || !list[0].UpdatedAt.Equal(t0) {
		t.Fatalf("timestamps = %v/%v; want learned/updated at %v (fake clock)", list[0].LearnedAt, list[0].UpdatedAt, t0)
	}

	deleted, err := s.DeleteCheckBaseline(ctx, "http-check")
	if err != nil || !deleted {
		t.Fatalf("DeleteCheckBaseline = %v, %v; want true, nil", deleted, err)
	}
	if _, found, err := s.GetCheckBaseline(ctx, "http-check"); err != nil || found {
		t.Fatalf("GetCheckBaseline after delete = %v, %v; want not found", found, err)
	}
	deleted, err = s.DeleteCheckBaseline(ctx, "http-check")
	if err != nil || deleted {
		t.Fatalf("second DeleteCheckBaseline = %v, %v; want false, nil", deleted, err)
	}
}

func TestCheckBaselinesPersistAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vshm.db")
	ctx := context.Background()

	s, err := Open(ctx, path, newClock(), Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.SetCheckBaseline(ctx, "web", 301); err != nil {
		t.Fatalf("SetCheckBaseline: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s = openTest(t, dir, Options{})
	st, found, err := s.GetCheckBaseline(ctx, "web")
	if err != nil || !found || st != 301 {
		t.Fatalf("after reopen GetCheckBaseline = %d, %v, %v; want 301, true, nil", st, found, err)
	}
}

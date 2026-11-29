package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/obalunenko/fallout/internal/app"
	"github.com/obalunenko/fallout/internal/domain"
)

type memUpdateSettings struct{}

func (memUpdateSettings) GetUpdateSettings(context.Context) (domain.UpdateSettings, bool, error) {
	return domain.UpdateSettings{}, false, nil
}

func (memUpdateSettings) SaveUpdateSettings(context.Context, domain.UpdateSettings) error {
	return nil
}

// TestNewUpdateServiceUsesTheLinkedDatabase checks that an update backs up
// and restores the database file itself, not a link to it, so the link keeps
// pointing at the GM's data after a rollback.
func TestNewUpdateServiceUsesTheLinkedDatabase(t *testing.T) {
	config := t.TempDir()
	t.Setenv("HOME", config)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("APPDATA", config)
	dir := t.TempDir()
	target := filepath.Join(dir, "synced", "tracker.db")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
	require.NoError(t, os.WriteFile(target, []byte("db"), 0o600))
	link := filepath.Join(dir, "tracker.db")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	want, err := filepath.EvalSymlinks(target)
	require.NoError(t, err)
	build := app.InstalledBuild{Version: "v0.6.0", Official: true, OS: "linux", Arch: "amd64"}

	updates, opts, err := newUpdateService(t.Context(), build, link, memUpdateSettings{}, "")

	require.NoError(t, err)
	require.NotNil(t, updates)
	assert.Equal(t, want, opts.Database)
	assert.Equal(t, app.UpdateIdle, updates.Status().State)
}

// TestNewUpdateServiceKeepsADatabaseURI checks that a database that is not a
// plain file still gets a working update service. Accept then stops at
// prepare instead of updates being off for the whole launch (data-model
// §1.2).
func TestNewUpdateServiceKeepsADatabaseURI(t *testing.T) {
	config := t.TempDir()
	t.Setenv("HOME", config)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("APPDATA", config)
	build := app.InstalledBuild{Version: "v0.6.0", Official: true, OS: "linux", Arch: "amd64"}

	for _, db := range []string{":memory:", "file:tracker.db?mode=memory"} {
		updates, opts, err := newUpdateService(t.Context(), build, db, memUpdateSettings{}, "")

		require.NoError(t, err, db)
		assert.Equal(t, db, opts.Database)
		assert.Equal(t, app.UpdateIdle, updates.Status().State, db)
	}
}

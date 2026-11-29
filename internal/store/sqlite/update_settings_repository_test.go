package sqlite

import (
	"testing"

	"github.com/obalunenko/fallout/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateSettingsMissingRowIsNotFound(t *testing.T) {
	store := newTestStore(t)

	got, found, err := store.GetUpdateSettings(t.Context())
	require.NoError(t, err)

	assert.False(t, found)
	assert.Equal(t, domain.UpdateSettings{}, got)
}

func TestUpdateSettingsSaveAndLoadRoundTrip(t *testing.T) {
	store := newTestStore(t)

	for _, want := range []domain.UpdateSettings{{AutoCheck: false}, {AutoCheck: true}, {AutoCheck: false}} {
		require.NoError(t, store.SaveUpdateSettings(t.Context(), want))

		got, found, err := store.GetUpdateSettings(t.Context())
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, want, got)
	}

	assert.Equal(t, int64(1), queryInt64(t, store.db, `SELECT COUNT(*) FROM update_settings`), "upserts keep one row")
	fields := queryAuditFieldsBySQL(t, store.db, `SELECT created_at, updated_at, NULL FROM update_settings WHERE id = 1`)
	assert.True(t, fields.createdAt.Valid)
	assert.True(t, fields.updatedAt.Valid)
	assert.False(t, fields.updatedAt.Time.Before(fields.createdAt.Time))
}

func TestUpdateSettingsTableRejectsInvalidCheckValues(t *testing.T) {
	store := newTestStore(t)
	const insert = `INSERT INTO update_settings (id, auto_check) VALUES (?, ?)`

	for _, tc := range []struct {
		name      string
		id        int
		autoCheck int
	}{
		{name: "auto_check outside 0 and 1", id: 1, autoCheck: 2},
		{name: "second row", id: 2, autoCheck: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := store.db.ExecContext(t.Context(), insert, tc.id, tc.autoCheck)
			assert.ErrorContains(t, err, "CHECK constraint failed")
		})
	}
}

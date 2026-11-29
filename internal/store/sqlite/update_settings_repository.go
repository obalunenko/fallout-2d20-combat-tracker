package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/obalunenko/fallout/internal/domain"
)

// GetUpdateSettings loads the single update settings row. found is false,
// with no error, when the row has not been saved yet.
func (s *EncounterStore) GetUpdateSettings(ctx context.Context) (domain.UpdateSettings, bool, error) {
	ctx = normalizeContext(ctx)

	autoCheck, err := s.q.GetUpdateSettings(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.UpdateSettings{}, false, nil
		}
		return domain.UpdateSettings{}, false, fmt.Errorf("get update settings: %w", err)
	}
	return domain.UpdateSettings{AutoCheck: autoCheck == 1}, true, nil
}

// SaveUpdateSettings creates or replaces the single update settings row.
func (s *EncounterStore) SaveUpdateSettings(ctx context.Context, settings domain.UpdateSettings) error {
	ctx = normalizeContext(ctx)
	if err := s.q.UpsertUpdateSettings(ctx, boolToInt64(settings.AutoCheck)); err != nil {
		return fmt.Errorf("save update settings: %w", err)
	}
	return nil
}

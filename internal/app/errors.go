package app

import (
	"errors"
	"fmt"

	"github.com/obalunenko/fallout/internal/domain"
)

// invalidf returns a formatted error marked domain.ErrInvalidInput.
func invalidf(format string, args ...any) error {
	return domain.InvalidInput(fmt.Errorf(format, args...))
}

// notFoundf returns a formatted error marked domain.ErrNotFound.
func notFoundf(format string, args ...any) error {
	return domain.NotFound(fmt.Errorf(format, args...))
}

// ErrUpdateBusy reports that an update check or attempt is already running,
// so the request started nothing (FR-019).
var ErrUpdateBusy = errors.New("an update check or attempt is already running")

// ErrUpdateStaleDecision reports an update decision that does not match the
// current state or attempt, so it changed nothing.
var ErrUpdateStaleDecision = errors.New("update decision does not match the current attempt")

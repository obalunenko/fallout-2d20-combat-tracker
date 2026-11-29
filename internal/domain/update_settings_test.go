package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDefaultUpdateSettingsCheckAutomatically(t *testing.T) {
	require.Equal(t, UpdateSettings{AutoCheck: true}, DefaultUpdateSettings())
}

package domain

// UpdateSettings is the GM's self-update preference (FR-001, FR-002).
type UpdateSettings struct {
	// AutoCheck runs one update check at each launch.
	AutoCheck bool
}

// DefaultUpdateSettings returns the settings used before the GM saves any:
// automatic checks are on.
func DefaultUpdateSettings() UpdateSettings { return UpdateSettings{AutoCheck: true} }

-- +goose Up
CREATE TABLE update_settings (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    auto_check INTEGER NOT NULL DEFAULT 1 CHECK (auto_check IN (0, 1)),
    created_at DATETIME NOT NULL DEFAULT (STRFTIME('%Y-%m-%d %H:%M:%f', 'now')),
    updated_at DATETIME NOT NULL DEFAULT (STRFTIME('%Y-%m-%d %H:%M:%f', 'now'))
);

-- +goose Down
DROP TABLE IF EXISTS update_settings;

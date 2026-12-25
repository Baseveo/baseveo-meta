// Package migrations lists the project's own migrations that the database has applied, for
// Studio. The services record theirs in their own schemas, which it never reads.
package migrations

import (
	"context"
	"time"
)

// Migration is one applied migration, as the CLI's migration engine recorded it.
type Migration struct {
	// Version is the name of the migration's file.
	Version   string    `json:"version"`
	AppliedAt time.Time `json:"applied_at"`
	// SHA256 is the digest of the content that was applied, in lowercase hexadecimal; nil when
	// the engine recorded none, for a migration older than digests.
	SHA256 *string `json:"sha256"`
}

// Page is a part of the list.
type Page struct {
	Migrations []Migration
	// More is true when other migrations follow the last one.
	More bool
}

// Reader reads the applied migrations.
type Reader interface {
	// List returns at most limit migrations whose version sorts after the given one, by version
	// in byte order. An empty after starts from the first one. A database that never had a
	// migration gives an empty page.
	List(ctx context.Context, after string, limit int) (Page, error)
}

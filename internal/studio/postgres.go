package studio

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	folderColumns  = "id::text, name, parent_id::text, created_at, updated_at"
	summaryColumns = "id::text, folder_id::text, name, favorite, kind, created_by::text, created_at, updated_at"
)

// SQLSTATE codes of the constraints that answer for a change.
const (
	foreignKeyViolation = "23503"
	uniqueViolation     = "23505"
)

// Postgres keeps folders and scripts in the baseveo_studio schema.
type Postgres struct {
	pool *pgxpool.Pool
}

// NewPostgres returns a store on pool, whose migrations have run.
func NewPostgres(pool *pgxpool.Pool) *Postgres {
	return &Postgres{pool: pool}
}

// Folders implements Store.
func (postgres *Postgres) Folders(ctx context.Context) ([]Folder, error) {
	rows, err := postgres.pool.Query(ctx, "SELECT "+folderColumns+" FROM baseveo_studio.folders ORDER BY name, id")
	if err != nil {
		return nil, fmt.Errorf("query folders: %w", err)
	}
	folders, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Folder])
	if err != nil {
		return nil, fmt.Errorf("read folders: %w", err)
	}
	return folders, nil
}

// CreateFolder implements Store.
func (postgres *Postgres) CreateFolder(ctx context.Context, name string, parentID *string) (Folder, error) {
	return one[Folder](ctx, postgres.pool, "create folder",
		"INSERT INTO baseveo_studio.folders (name, parent_id) VALUES ($1, $2) RETURNING "+folderColumns, name, parentID)
}

// UpdateFolder implements Store.
func (postgres *Postgres) UpdateFolder(ctx context.Context, id string, change FolderChange) (Folder, error) {
	var folder Folder
	err := pgx.BeginFunc(ctx, postgres.pool, func(transaction pgx.Tx) error {
		if change.Move != nil && change.Move.FolderID != nil {
			if err := checkFolderMove(ctx, transaction, id, *change.Move.FolderID); err != nil {
				return err
			}
		}
		moves, target := change.Move.target()
		var err error
		folder, err = one[Folder](ctx, transaction, "update folder", `
			UPDATE baseveo_studio.folders
			SET name = coalesce($2, name),
			    parent_id = CASE WHEN $3 THEN $4::uuid ELSE parent_id END,
			    updated_at = now()
			WHERE id = $1 RETURNING `+folderColumns, id, change.Name, moves, target)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownFolder
		}
		return err
	})
	return folder, err
}

// checkFolderMove refuses to put the folder id into itself or into a folder it holds, which
// would cut both from the tree.
func checkFolderMove(ctx context.Context, transaction pgx.Tx, id, parentID string) error {
	// Two moves at once, each right alone, could make a cycle together: one waits for the other.
	if _, err := transaction.Exec(ctx, "LOCK TABLE baseveo_studio.folders IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return fmt.Errorf("lock folders: %w", err)
	}
	var exists, cycle bool
	// UNION, not UNION ALL, ends even on a cycle written by hand.
	if err := transaction.QueryRow(ctx, `
		WITH RECURSIVE ancestors AS (
			SELECT id, parent_id FROM baseveo_studio.folders WHERE id = $2
			UNION
			SELECT folder.id, folder.parent_id
			FROM baseveo_studio.folders AS folder JOIN ancestors ON folder.id = ancestors.parent_id
		)
		SELECT EXISTS (SELECT FROM baseveo_studio.folders WHERE id = $1),
		       EXISTS (SELECT FROM ancestors WHERE id = $1)`, id, parentID,
	).Scan(&exists, &cycle); err != nil {
		return fmt.Errorf("read the folder's new parents: %w", err)
	}
	switch {
	case !exists:
		return ErrUnknownFolder
	case cycle:
		return ErrFolderCycle
	default:
		return nil
	}
}

// DeleteFolder implements Store.
func (postgres *Postgres) DeleteFolder(ctx context.Context, id string) error {
	deleted, err := postgres.pool.Exec(ctx, "DELETE FROM baseveo_studio.folders WHERE id = $1", id)
	switch {
	case violates(err, foreignKeyViolation):
		return ErrFolderNotEmpty
	case err != nil:
		return fmt.Errorf("delete folder: %w", err)
	case deleted.RowsAffected() == 0:
		return ErrUnknownFolder
	default:
		return nil
	}
}

// Scripts implements Store.
func (postgres *Postgres) Scripts(ctx context.Context, filter ScriptFilter) ([]ScriptSummary, error) {
	rows, err := postgres.pool.Query(ctx, "SELECT "+summaryColumns+` FROM baseveo_studio.scripts
		WHERE ($1::uuid IS NULL OR folder_id = $1) AND ($2::boolean IS NULL OR favorite = $2)
		ORDER BY name, id`, filter.FolderID, filter.Favorite)
	if err != nil {
		return nil, fmt.Errorf("query scripts: %w", err)
	}
	scripts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ScriptSummary])
	if err != nil {
		return nil, fmt.Errorf("read scripts: %w", err)
	}
	return scripts, nil
}

// Script implements Store.
func (postgres *Postgres) Script(ctx context.Context, id string) (Script, error) {
	script, err := one[Script](ctx, postgres.pool, "read script",
		"SELECT "+summaryColumns+", content FROM baseveo_studio.scripts WHERE id = $1", id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Script{}, ErrUnknownScript
	}
	return script, err
}

// CreateScript implements Store.
func (postgres *Postgres) CreateScript(ctx context.Context, script NewScript) (Script, error) {
	var created Script
	err := pgx.BeginFunc(ctx, postgres.pool, func(transaction pgx.Tx) error {
		// Scripts saved at once are counted one after the other.
		if _, err := transaction.Exec(ctx, "LOCK TABLE baseveo_studio.scripts IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return fmt.Errorf("lock scripts: %w", err)
		}
		var count int
		if err := transaction.QueryRow(ctx, "SELECT count(*) FROM baseveo_studio.scripts").Scan(&count); err != nil {
			return fmt.Errorf("count scripts: %w", err)
		}
		if count >= MaxScripts {
			return ErrTooManyScripts
		}
		var err error
		created, err = one[Script](ctx, transaction, "create script", `
			INSERT INTO baseveo_studio.scripts (name, folder_id, content, favorite)
			VALUES ($1, $2, $3, $4) RETURNING `+summaryColumns+", content",
			script.Name, script.FolderID, script.Content, script.Favorite)
		return err
	})
	return created, err
}

// UpdateScript implements Store.
func (postgres *Postgres) UpdateScript(ctx context.Context, id string, change ScriptChange) (Script, error) {
	moves, target := change.Move.target()
	script, err := one[Script](ctx, postgres.pool, "update script", `
		UPDATE baseveo_studio.scripts
		SET name = coalesce($2, name),
		    folder_id = CASE WHEN $3 THEN $4::uuid ELSE folder_id END,
		    content = coalesce($5, content),
		    favorite = coalesce($6, favorite),
		    updated_at = now()
		WHERE id = $1 RETURNING `+summaryColumns+", content",
		id, change.Name, moves, target, change.Content, change.Favorite)
	if errors.Is(err, pgx.ErrNoRows) {
		return Script{}, ErrUnknownScript
	}
	return script, err
}

// DeleteScript implements Store.
func (postgres *Postgres) DeleteScript(ctx context.Context, id string) error {
	deleted, err := postgres.pool.Exec(ctx, "DELETE FROM baseveo_studio.scripts WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("delete script: %w", err)
	}
	if deleted.RowsAffected() == 0 {
		return ErrUnknownScript
	}
	return nil
}

// target tells whether something moves, and to which folder.
func (move *Move) target() (moves bool, folderID *string) {
	if move == nil {
		return false, nil
	}
	return true, move.FolderID
}

// querier is a pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// one runs a statement that gives one row, read as a Row. A row written with a folder that does
// not exist fails with ErrUnknownParent, and a folder name in use with ErrNameTaken; no row
// is pgx.ErrNoRows. action describes the statement in other errors.
func one[Row any](ctx context.Context, database querier, action, sql string, arguments ...any) (Row, error) {
	var none Row
	rows, err := database.Query(ctx, sql, arguments...)
	if err != nil {
		return none, fmt.Errorf("%s: %w", action, err)
	}
	row, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Row])
	switch {
	case violates(err, foreignKeyViolation):
		return none, ErrUnknownParent
	case violates(err, uniqueViolation):
		return none, ErrNameTaken
	case err != nil:
		return none, fmt.Errorf("%s: %w", action, err)
	default:
		return row, nil
	}
}

func violates(err error, code string) bool {
	postgresError, found := errors.AsType[*pgconn.PgError](err)
	return found && postgresError.Code == code
}

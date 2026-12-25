//go:build integration

package studio_test

import (
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-meta/internal/postgres"
	"github.com/baseveo/baseveo-meta/internal/studio"
)

const unknownID = "99999999-9999-4999-8999-999999999999"

func connectEmpty(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("BASEVEO_META_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BASEVEO_META_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = pool.Exec(t.Context(), "DROP SCHEMA IF EXISTS baseveo_studio CASCADE")
	require.NoError(t, err)
	return pool
}

func newStore(t *testing.T) (*studio.Postgres, *pgxpool.Pool) {
	t.Helper()
	pool := connectEmpty(t)
	require.NoError(t, postgres.Migrate(t.Context(), pool))
	return studio.NewPostgres(pool), pool
}

func folder(t *testing.T, store *studio.Postgres, name string, parentID *string) studio.Folder {
	t.Helper()
	created, err := store.CreateFolder(t.Context(), name, parentID)
	require.NoError(t, err)
	return created
}

func TestServicesStartingTogetherMigrateOnce(t *testing.T) {
	pool := connectEmpty(t)
	errs := make([]error, 4)
	var starts sync.WaitGroup
	for index := range errs {
		starts.Go(func() { errs[index] = postgres.Migrate(t.Context(), pool) })
	}
	starts.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	saved, err := studio.NewPostgres(pool).CreateScript(t.Context(), studio.NewScript{Name: "kept"})
	require.NoError(t, err)

	require.NoError(t, postgres.Migrate(t.Context(), pool))

	var migrations int
	require.NoError(t, pool.QueryRow(t.Context(), "SELECT count(*) FROM baseveo_studio.schema_migrations").Scan(&migrations))
	assert.Equal(t, 1, migrations)
	_, err = studio.NewPostgres(pool).Script(t.Context(), saved.ID)
	assert.NoError(t, err)
}

func TestRequestRolesHaveNoPrivilege(t *testing.T) {
	_, pool := newStore(t)
	for _, role := range []string{"anon", "authenticated", "service_role"} {
		_, err := pool.Exec(t.Context(), `DO $$ BEGIN
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '`+role+`') THEN CREATE ROLE `+role+` NOLOGIN; END IF;
		END $$`)
		require.NoError(t, err)
		var schema, tables bool
		require.NoError(t, pool.QueryRow(t.Context(), `
			SELECT has_schema_privilege($1, 'baseveo_studio', 'USAGE') OR has_schema_privilege($1, 'baseveo_studio', 'CREATE'),
			       bool_or(has_table_privilege($1, oid, 'SELECT, INSERT, UPDATE, DELETE'))
			FROM pg_class WHERE relnamespace = 'baseveo_studio'::regnamespace AND relkind = 'r'`, role).Scan(&schema, &tables))
		assert.False(t, schema, role)
		assert.False(t, tables, role)
	}
}

func TestFoldersMakeATree(t *testing.T) {
	store, _ := newStore(t)
	reports := folder(t, store, "Reports", nil)
	monthly := folder(t, store, "Monthly", &reports.ID)
	// The same name is free elsewhere in the tree.
	other := folder(t, store, "Monthly", nil)

	folders, err := store.Folders(t.Context())
	require.NoError(t, err)
	assert.ElementsMatch(t, []studio.Folder{reports, monthly, other}, folders)
	assert.Equal(t, &reports.ID, monthly.ParentID)

	_, err = store.CreateFolder(t.Context(), "Reports", nil)
	require.ErrorIs(t, err, studio.ErrNameTaken)
	_, err = store.UpdateFolder(t.Context(), other.ID, studio.FolderChange{Move: &studio.Move{FolderID: &reports.ID}})
	require.ErrorIs(t, err, studio.ErrNameTaken)
	unknown := unknownID
	_, err = store.CreateFolder(t.Context(), "Lost", &unknown)
	require.ErrorIs(t, err, studio.ErrUnknownParent)
	_, err = store.UpdateFolder(t.Context(), other.ID, studio.FolderChange{Move: &studio.Move{FolderID: &unknown}})
	require.ErrorIs(t, err, studio.ErrUnknownParent)
	_, err = store.UpdateFolder(t.Context(), unknownID, studio.FolderChange{Move: &studio.Move{FolderID: &reports.ID}})
	require.ErrorIs(t, err, studio.ErrUnknownFolder)
	_, err = store.UpdateFolder(t.Context(), unknownID, studio.FolderChange{Name: &reports.Name})
	require.ErrorIs(t, err, studio.ErrUnknownFolder)

	name := "Archive"
	renamed, err := store.UpdateFolder(t.Context(), monthly.ID, studio.FolderChange{Name: &name})
	require.NoError(t, err)
	assert.Equal(t, "Archive", renamed.Name)
	assert.Equal(t, &reports.ID, renamed.ParentID)
	moved, err := store.UpdateFolder(t.Context(), monthly.ID, studio.FolderChange{Move: &studio.Move{}})
	require.NoError(t, err)
	assert.Nil(t, moved.ParentID)
	assert.True(t, moved.UpdatedAt.After(monthly.UpdatedAt))
}

func TestAFolderDoesNotGoIntoItself(t *testing.T) {
	store, _ := newStore(t)
	top := folder(t, store, "top", nil)
	middle := folder(t, store, "middle", &top.ID)
	bottom := folder(t, store, "bottom", &middle.ID)

	for _, target := range []string{top.ID, middle.ID, bottom.ID} {
		_, err := store.UpdateFolder(t.Context(), top.ID, studio.FolderChange{Move: &studio.Move{FolderID: &target}})
		require.ErrorIs(t, err, studio.ErrFolderCycle)
	}
	_, err := store.UpdateFolder(t.Context(), bottom.ID, studio.FolderChange{Move: &studio.Move{FolderID: &top.ID}})
	assert.NoError(t, err)
}

func TestMovesAtTheSameTimeMakeNoCycle(t *testing.T) {
	store, _ := newStore(t)
	for range 20 {
		left, right := folder(t, store, "left", nil), folder(t, store, "right", nil)
		var errs [2]error
		var moves sync.WaitGroup
		moves.Go(func() {
			_, errs[0] = store.UpdateFolder(t.Context(), left.ID, studio.FolderChange{Move: &studio.Move{FolderID: &right.ID}})
		})
		moves.Go(func() {
			_, errs[1] = store.UpdateFolder(t.Context(), right.ID, studio.FolderChange{Move: &studio.Move{FolderID: &left.ID}})
		})
		moves.Wait()

		first, last := left.ID, right.ID
		if errs[0] != nil {
			errs[0], errs[1] = errs[1], errs[0]
			first, last = last, first
		}
		require.NoError(t, errs[0])
		require.ErrorIs(t, errs[1], studio.ErrFolderCycle)
		require.NoError(t, store.DeleteFolder(t.Context(), first))
		require.NoError(t, store.DeleteFolder(t.Context(), last))
	}
}

func TestOnlyAnEmptyFolderIsDeleted(t *testing.T) {
	store, _ := newStore(t)
	parent := folder(t, store, "parent", nil)
	child := folder(t, store, "child", &parent.ID)
	script, err := store.CreateScript(t.Context(), studio.NewScript{Name: "a", FolderID: &child.ID})
	require.NoError(t, err)

	require.ErrorIs(t, store.DeleteFolder(t.Context(), parent.ID), studio.ErrFolderNotEmpty)
	require.ErrorIs(t, store.DeleteFolder(t.Context(), child.ID), studio.ErrFolderNotEmpty)
	require.NoError(t, store.DeleteScript(t.Context(), script.ID))
	require.NoError(t, store.DeleteFolder(t.Context(), child.ID))
	require.NoError(t, store.DeleteFolder(t.Context(), parent.ID))
	assert.ErrorIs(t, store.DeleteFolder(t.Context(), parent.ID), studio.ErrUnknownFolder)
}

func TestScriptsAreSavedFilteredAndChanged(t *testing.T) {
	store, _ := newStore(t)
	reports := folder(t, store, "Reports", nil)
	content := "SELECT 'it''s';\n-- é\n" + strings.Repeat("x", 1000)
	inFolder, err := store.CreateScript(t.Context(), studio.NewScript{Name: "b", FolderID: &reports.ID, Content: content, Favorite: true})
	require.NoError(t, err)
	atTop, err := store.CreateScript(t.Context(), studio.NewScript{Name: "a"})
	require.NoError(t, err)
	assert.Equal(t, "sql", inFolder.Kind)
	assert.Nil(t, inFolder.CreatedBy)

	read, err := store.Script(t.Context(), inFolder.ID)
	require.NoError(t, err)
	assert.Equal(t, inFolder, read)
	assert.Equal(t, content, read.Content)

	yes, no := true, false
	for _, test := range []struct {
		filter   studio.ScriptFilter
		expected []studio.ScriptSummary
	}{
		{studio.ScriptFilter{}, []studio.ScriptSummary{atTop.ScriptSummary, inFolder.ScriptSummary}},
		{studio.ScriptFilter{FolderID: &reports.ID}, []studio.ScriptSummary{inFolder.ScriptSummary}},
		{studio.ScriptFilter{Favorite: &no}, []studio.ScriptSummary{atTop.ScriptSummary}},
		{studio.ScriptFilter{FolderID: &reports.ID, Favorite: &no}, []studio.ScriptSummary{}},
	} {
		scripts, err := store.Scripts(t.Context(), test.filter)
		require.NoError(t, err)
		assert.Equal(t, test.expected, scripts)
	}

	changed, err := store.UpdateScript(t.Context(), atTop.ID, studio.ScriptChange{Favorite: &yes, Move: &studio.Move{FolderID: &reports.ID}})
	require.NoError(t, err)
	assert.True(t, changed.Favorite)
	assert.Equal(t, &reports.ID, changed.FolderID)
	assert.Equal(t, "a", changed.Name)
	empty := ""
	changed, err = store.UpdateScript(t.Context(), inFolder.ID, studio.ScriptChange{Content: &empty, Move: &studio.Move{}})
	require.NoError(t, err)
	assert.Empty(t, changed.Content)
	assert.Nil(t, changed.FolderID)

	unknown := unknownID
	_, err = store.UpdateScript(t.Context(), atTop.ID, studio.ScriptChange{Move: &studio.Move{FolderID: &unknown}})
	require.ErrorIs(t, err, studio.ErrUnknownParent)
	_, err = store.CreateScript(t.Context(), studio.NewScript{Name: "c", FolderID: &unknown})
	require.ErrorIs(t, err, studio.ErrUnknownParent)
	_, err = store.UpdateScript(t.Context(), unknownID, studio.ScriptChange{Favorite: &yes})
	require.ErrorIs(t, err, studio.ErrUnknownScript)
	_, err = store.Script(t.Context(), unknownID)
	require.ErrorIs(t, err, studio.ErrUnknownScript)
	assert.ErrorIs(t, store.DeleteScript(t.Context(), unknownID), studio.ErrUnknownScript)
}

func TestScriptsStopAtTheLimit(t *testing.T) {
	store, pool := newStore(t)
	_, err := pool.Exec(t.Context(), `INSERT INTO baseveo_studio.scripts (name, content)
		SELECT 'script ' || number, '' FROM generate_series(1, $1::int - 1) AS number`, studio.MaxScripts)
	require.NoError(t, err)

	// Of two scripts saved at once, only one takes the last place.
	var errs [2]error
	var saves sync.WaitGroup
	for index := range errs {
		saves.Go(func() {
			_, errs[index] = store.CreateScript(t.Context(), studio.NewScript{Name: "last"})
		})
	}
	saves.Wait()

	if errs[0] != nil {
		errs[0], errs[1] = errs[1], errs[0]
	}
	require.NoError(t, errs[0])
	assert.ErrorIs(t, errs[1], studio.ErrTooManyScripts)
}

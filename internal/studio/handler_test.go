package studio_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-meta/internal/studio"
)

const (
	folderID = "11111111-1111-4111-8111-111111111111"
	parentID = "22222222-2222-4222-8222-222222222222"
	scriptID = "33333333-3333-4333-8333-333333333333"
)

var savedAt = time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

// fakeStore answers every call with err, or with what it was given, and records the call.
type fakeStore struct {
	err error

	calls        int
	id           string
	folderName   string
	parentID     *string
	folderChange studio.FolderChange
	filter       studio.ScriptFilter
	newScript    studio.NewScript
	scriptChange studio.ScriptChange
}

func (store *fakeStore) folder() studio.Folder {
	return studio.Folder{ID: folderID, Name: "Reports", CreatedAt: savedAt, UpdatedAt: savedAt}
}

func (store *fakeStore) script() studio.Script {
	return studio.Script{
		ScriptSummary: studio.ScriptSummary{ID: scriptID, Name: "Sales", Kind: "sql", CreatedAt: savedAt, UpdatedAt: savedAt},
		Content:       "SELECT 1",
	}
}

func (store *fakeStore) Folders(context.Context) ([]studio.Folder, error) {
	store.calls++
	return []studio.Folder{store.folder()}, store.err
}

func (store *fakeStore) CreateFolder(_ context.Context, name string, parentID *string) (studio.Folder, error) {
	store.calls++
	store.folderName, store.parentID = name, parentID
	return store.folder(), store.err
}

func (store *fakeStore) UpdateFolder(_ context.Context, id string, change studio.FolderChange) (studio.Folder, error) {
	store.calls++
	store.id, store.folderChange = id, change
	return store.folder(), store.err
}

func (store *fakeStore) DeleteFolder(_ context.Context, id string) error {
	store.calls++
	store.id = id
	return store.err
}

func (store *fakeStore) Scripts(_ context.Context, filter studio.ScriptFilter) ([]studio.ScriptSummary, error) {
	store.calls++
	store.filter = filter
	return []studio.ScriptSummary{store.script().ScriptSummary}, store.err
}

func (store *fakeStore) Script(_ context.Context, id string) (studio.Script, error) {
	store.calls++
	store.id = id
	return store.script(), store.err
}

func (store *fakeStore) CreateScript(_ context.Context, script studio.NewScript) (studio.Script, error) {
	store.calls++
	store.newScript = script
	return store.script(), store.err
}

func (store *fakeStore) UpdateScript(_ context.Context, id string, change studio.ScriptChange) (studio.Script, error) {
	store.calls++
	store.id, store.scriptChange = id, change
	return store.script(), store.err
}

func (store *fakeStore) DeleteScript(_ context.Context, id string) error {
	store.calls++
	store.id = id
	return store.err
}

func serve(t *testing.T, store studio.Store, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	router := http.NewServeMux()
	studio.NewHandler(store).Register(router, func(next http.Handler) http.Handler { return next })
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), method, "/studio"+path, strings.NewReader(body)))
	return recorder
}

const (
	folderJSON  = `{"id":"` + folderID + `","name":"Reports","parent_id":null,"created_at":"2026-12-25T10:00:00Z","updated_at":"2026-12-25T10:00:00Z"}`
	summaryJSON = `"id":"` + scriptID + `","folder_id":null,"name":"Sales","favorite":false,"kind":"sql","created_by":null,"created_at":"2026-12-25T10:00:00Z","updated_at":"2026-12-25T10:00:00Z"`
	scriptJSON  = `{` + summaryJSON + `,"content":"SELECT 1"}`
)

func TestRoutesAnswerWithWhatIsSaved(t *testing.T) {
	tests := []struct {
		method, path, body string
		status             int
		expected           string
	}{
		{http.MethodGet, "/folders", "", 200, `{"folders":[` + folderJSON + `]}`},
		{http.MethodPost, "/folders", `{"name":"Reports"}`, 201, folderJSON},
		{http.MethodPatch, "/folders/" + folderID, `{"name":"Reports"}`, 200, folderJSON},
		{http.MethodDelete, "/folders/" + folderID, "", 204, ""},
		{http.MethodGet, "/scripts", "", 200, `{"scripts":[{` + summaryJSON + `}]}`},
		{http.MethodGet, "/scripts/" + scriptID, "", 200, scriptJSON},
		{http.MethodPost, "/scripts", `{"name":"Sales"}`, 201, scriptJSON},
		{http.MethodPatch, "/scripts/" + scriptID, `{"favorite":false}`, 200, scriptJSON},
		{http.MethodDelete, "/scripts/" + scriptID, "", 204, ""},
	}
	for _, test := range tests {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			store := &fakeStore{}

			recorder := serve(t, store, test.method, test.path, test.body)

			assert.Equal(t, test.status, recorder.Code)
			assert.Equal(t, 1, store.calls)
			if test.expected == "" {
				assert.Empty(t, recorder.Body.String())
			} else {
				assert.JSONEq(t, test.expected, recorder.Body.String())
			}
		})
	}
}

func TestBodiesReachTheStore(t *testing.T) {
	parent := parentID
	name, content, favorite := "Sales", "SELECT 2", true

	t.Run("a new folder", func(t *testing.T) {
		store := &fakeStore{}
		serve(t, store, http.MethodPost, "/folders", `{"name":"Sales","parent_id":"`+parentID+`"}`)
		assert.Equal(t, "Sales", store.folderName)
		assert.Equal(t, &parent, store.parentID)
	})
	t.Run("a new script", func(t *testing.T) {
		store := &fakeStore{}
		serve(t, store, http.MethodPost, "/scripts", `{"name":"Sales","folder_id":"`+parentID+`","content":"SELECT 2","favorite":true}`)
		assert.Equal(t, studio.NewScript{Name: name, FolderID: &parent, Content: content, Favorite: true}, store.newScript)
	})
	t.Run("a move to the top is not an absent field", func(t *testing.T) {
		store := &fakeStore{}
		serve(t, store, http.MethodPatch, "/folders/"+folderID, `{"parent_id":null}`)
		assert.Equal(t, studio.FolderChange{Move: &studio.Move{}}, store.folderChange)
		serve(t, store, http.MethodPatch, "/folders/"+folderID, `{"name":"Sales"}`)
		assert.Equal(t, studio.FolderChange{Name: &name}, store.folderChange)
	})
	t.Run("a script's changes", func(t *testing.T) {
		store := &fakeStore{}
		serve(t, store, http.MethodPatch, "/scripts/"+scriptID, `{"name":"Sales","folder_id":"`+parentID+`","content":"SELECT 2","favorite":true}`)
		assert.Equal(t, scriptID, store.id)
		assert.Equal(t, studio.ScriptChange{
			Name: &name, Move: &studio.Move{FolderID: &parent}, Content: &content, Favorite: &favorite,
		}, store.scriptChange)
	})
	t.Run("the filters", func(t *testing.T) {
		store := &fakeStore{}
		serve(t, store, http.MethodGet, "/scripts?folder_id="+parentID+"&favorite=true", "")
		assert.Equal(t, studio.ScriptFilter{FolderID: &parent, Favorite: &favorite}, store.filter)
		serve(t, store, http.MethodGet, "/scripts?folder_id=&favorite=", "")
		assert.Equal(t, studio.ScriptFilter{}, store.filter)
	})
}

func TestTheLongestNameAndTheLargestScriptAreAccepted(t *testing.T) {
	store := &fakeStore{}
	name := strings.Repeat("é", studio.MaxNameLength)
	// Each line break takes two bytes in JSON.
	content := strings.Repeat("SELECT 1;\n", studio.MaxContentBytes/10)

	recorder := serve(t, store, http.MethodPost, "/scripts",
		`{"name":"`+name+`","content":"`+strings.ReplaceAll(content, "\n", `\n`)+`"}`)

	assert.Equal(t, http.StatusCreated, recorder.Code)
	assert.Equal(t, content, store.newScript.Content)
}

func TestInvalidInputIsRefusedBeforeTheStore(t *testing.T) {
	const newScript, script, newFolder, folder = "POST /scripts", "PATCH /scripts/" + scriptID, "POST /folders", "PATCH /folders/" + folderID
	tests := []struct {
		name, route, body string
		status            int
		reason, parameter string
	}{
		{"no name", newScript, `{"content":""}`, 400, "empty_name", "name"},
		{"no name for a folder", newFolder, `{}`, 400, "empty_name", "name"},
		{"blank name", folder, `{"name":" "}`, 400, "empty_name", "name"},
		{"null name", script, `{"name":null}`, 400, "invalid_field_type", "name"},
		{"long name", newFolder, `{"name":"` + strings.Repeat("a", 256) + `"}`, 400, "name_too_long", "name"},
		{"name with U+0000", newFolder, `{"name":"a\u0000"}`, 400, "invalid_character", "name"},
		{"content with U+0000", script, `{"content":"\u0000"}`, 400, "invalid_character", "content"},
		{"large content", script, `{"content":"` + strings.Repeat("a", studio.MaxContentBytes+1) + `"}`, 400, "content_too_large", "content"},
		{"null content", script, `{"content":null}`, 400, "invalid_field_type", "content"},
		{"favorite as text", script, `{"favorite":"yes"}`, 400, "invalid_field_type", "favorite"},
		{"number as a folder", script, `{"folder_id":7}`, 400, "invalid_field_type", "folder_id"},
		{"number as a parent", folder, `{"parent_id":7}`, 400, "invalid_field_type", "parent_id"},
		{"nothing to change in a script", script, `{}`, 400, "empty_update", "body"},
		{"nothing to change in a folder", folder, `{}`, 400, "empty_update", "body"},
		{"reserved field", newScript, `{"name":"a","kind":"logs"}`, 400, "unknown_field", "kind"},
		{"not JSON", newScript, `{`, 400, "", ""},
		{"large body", newScript, `{"content":"` + strings.Repeat("a", 2<<20) + `"}`, 413, "body_too_large", "body"},
		{"unknown favorite", "GET /scripts?favorite=yes", "", 400, "invalid_boolean", "favorite"},
		{"folder that is no UUID", newScript, `{"name":"a","folder_id":"x"}`, 404, "unknown_folder", "folder_id"},
		{"target that is no UUID", script, `{"folder_id":"x"}`, 404, "unknown_folder", "folder_id"},
		{"parent that is no UUID", newFolder, `{"name":"a","parent_id":"x"}`, 404, "unknown_folder", "parent_id"},
		{"new parent that is no UUID", folder, `{"parent_id":""}`, 404, "unknown_folder", "parent_id"},
		{"changed folder that is no UUID", "PATCH /folders/x", `{"name":"a"}`, 404, "unknown_folder", "id"},
		{"deleted folder that is no UUID", "DELETE /folders/x", "", 404, "unknown_folder", "id"},
		{"script that is no UUID", "GET /scripts/x", "", 404, "unknown_script", "id"},
		{"changed script that is no UUID", "PATCH /scripts/x", `{"name":"a"}`, 404, "unknown_script", "id"},
		{"deleted script that is no UUID", "DELETE /scripts/x", "", 404, "unknown_script", "id"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &fakeStore{}
			method, path, _ := strings.Cut(test.route, " ")

			recorder := serve(t, store, method, path, test.body)

			assert.Equal(t, test.status, recorder.Code)
			code := `"error":"invalid_input"`
			if test.status == http.StatusNotFound {
				code = `"error":"not_found"`
			}
			assert.Contains(t, recorder.Body.String(), code)
			if test.reason != "" {
				assert.Contains(t, recorder.Body.String(), `"reason":"`+test.reason+`"`)
				assert.Contains(t, recorder.Body.String(), `"parameter":"`+test.parameter+`"`)
			}
			assert.Zero(t, store.calls)
		})
	}
}

func TestAFolderFilterThatIsNoUUIDKeepsNothing(t *testing.T) {
	recorder := serve(t, &fakeStore{}, http.MethodGet, "/scripts?folder_id=x", "")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"scripts":[]}`, recorder.Body.String())
}

func TestStoreErrorsAreAnswered(t *testing.T) {
	tests := []struct {
		route, body string
		err         error
		status      int
		expected    []string
	}{
		{"PATCH /folders/" + folderID, `{"name":"a"}`, studio.ErrUnknownFolder, 404, []string{"not_found", "unknown_folder", `"parameter":"id"`}},
		{"POST /folders", `{"name":"a"}`, studio.ErrUnknownParent, 404, []string{"not_found", "unknown_folder", `"parameter":"parent_id"`}},
		{"POST /folders", `{"name":"a"}`, studio.ErrNameTaken, 409, []string{"conflict", "name_taken"}},
		{"PATCH /folders/" + folderID, `{"parent_id":null}`, studio.ErrFolderCycle, 400, []string{"invalid_input", "folder_cycle", `"parameter":"parent_id"`}},
		{"DELETE /folders/" + folderID, "", studio.ErrFolderNotEmpty, 409, []string{"conflict", "folder_not_empty"}},
		{"DELETE /folders/" + folderID, "", studio.ErrUnknownFolder, 404, []string{"not_found", "unknown_folder"}},
		{"GET /scripts/" + scriptID, "", studio.ErrUnknownScript, 404, []string{"not_found", "unknown_script"}},
		{"DELETE /scripts/" + scriptID, "", studio.ErrUnknownScript, 404, []string{"not_found", "unknown_script"}},
		{"PATCH /scripts/" + scriptID, `{"favorite":true}`, studio.ErrUnknownScript, 404, []string{"not_found", "unknown_script"}},
		{"POST /scripts", `{"name":"a"}`, studio.ErrUnknownParent, 404, []string{"not_found", "unknown_folder", `"parameter":"folder_id"`}},
		{"POST /scripts", `{"name":"a"}`, studio.ErrTooManyScripts, 422, []string{"limit_reached", "10000"}},
		{"GET /folders", "", errors.New("secret detail"), 500, []string{"internal_error"}},
		{"GET /scripts", "", errors.New("secret detail"), 500, []string{"internal_error"}},
	}
	for _, test := range tests {
		t.Run(test.route+" "+test.err.Error(), func(t *testing.T) {
			method, path, _ := strings.Cut(test.route, " ")

			recorder := serve(t, &fakeStore{err: test.err}, method, path, test.body)

			require.Equal(t, test.status, recorder.Code)
			for _, expected := range test.expected {
				assert.Contains(t, recorder.Body.String(), expected)
			}
			assert.NotContains(t, recorder.Body.String(), "secret detail")
		})
	}
}

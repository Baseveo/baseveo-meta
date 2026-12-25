package studio

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"

	"github.com/baseveo/baseveo-go/httperror"
	"github.com/baseveo/baseveo-meta/internal/response"
)

// uuidPattern keeps from Postgres an ID that it could not read, and that names nothing.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// Handler serves the folders and scripts that Studio saves.
type Handler struct {
	store Store
}

// NewHandler returns the API of saved scripts.
func NewHandler(store Store) *Handler {
	return &Handler{store: store}
}

// Register mounts the routes. They have no /meta/v1 prefix: the gateway strips it before forwarding.
func (handler *Handler) Register(router *http.ServeMux, wrap func(http.Handler) http.Handler) {
	for pattern, serve := range map[string]http.HandlerFunc{
		"GET /studio/folders":         handler.listFolders,
		"POST /studio/folders":        handler.createFolder,
		"PATCH /studio/folders/{id}":  handler.updateFolder,
		"DELETE /studio/folders/{id}": handler.deleteFolder,
		"GET /studio/scripts":         handler.listScripts,
		"POST /studio/scripts":        handler.createScript,
		"GET /studio/scripts/{id}":    handler.getScript,
		"PATCH /studio/scripts/{id}":  handler.updateScript,
		"DELETE /studio/scripts/{id}": handler.deleteScript,
	} {
		router.Handle(pattern, wrap(serve))
	}
}

type foldersResponse struct {
	Folders []Folder `json:"folders"`
}

type scriptsResponse struct {
	Scripts []ScriptSummary `json:"scripts"`
}

func (handler *Handler) listFolders(writer http.ResponseWriter, request *http.Request) {
	folders, err := handler.store.Folders(request.Context())
	answer(writer, request, http.StatusOK, foldersResponse{Folders: folders}, err, "")
}

func (handler *Handler) createFolder(writer http.ResponseWriter, request *http.Request) {
	var body folderBody
	if !bodyDecoder.Decode(writer, request, &body) || refused(writer, body.check(true)) {
		return
	}
	if !isFolderID(body.ParentID.value) {
		writeError(writer, request, ErrUnknownParent, "parent_id")
		return
	}
	folder, err := handler.store.CreateFolder(request.Context(), *body.Name.value, body.ParentID.value)
	answer(writer, request, http.StatusCreated, folder, err, "parent_id")
}

func (handler *Handler) updateFolder(writer http.ResponseWriter, request *http.Request) {
	var body folderBody
	if !bodyDecoder.Decode(writer, request, &body) || refused(writer, body.check(false)) {
		return
	}
	id := request.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(writer, request, ErrUnknownFolder, "parent_id")
		return
	}
	if !isFolderID(body.ParentID.value) {
		writeError(writer, request, ErrUnknownParent, "parent_id")
		return
	}
	folder, err := handler.store.UpdateFolder(request.Context(), id, FolderChange{Name: body.Name.value, Move: move(body.ParentID)})
	answer(writer, request, http.StatusOK, folder, err, "parent_id")
}

func (handler *Handler) deleteFolder(writer http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	err := ErrUnknownFolder
	if uuidPattern.MatchString(id) {
		err = handler.store.DeleteFolder(request.Context(), id)
	}
	answerDeleted(writer, request, err)
}

func (handler *Handler) listScripts(writer http.ResponseWriter, request *http.Request) {
	var filter ScriptFilter
	query := request.URL.Query()
	// An empty parameter filters nothing, like an absent one.
	if folderID := query.Get("folder_id"); folderID != "" {
		if !uuidPattern.MatchString(folderID) {
			answer(writer, request, http.StatusOK, scriptsResponse{Scripts: []ScriptSummary{}}, nil, "")
			return
		}
		filter.FolderID = &folderID
	}
	switch favorite := query.Get("favorite"); favorite {
	case "":
	case "true", "false":
		wanted := favorite == "true"
		filter.Favorite = &wanted
	default:
		refusal := invalidInput("invalid_boolean", "favorite", `"favorite" must be true or false`)
		refusal.Expected = []string{"true", "false"}
		httperror.Write(writer, http.StatusBadRequest, *refusal)
		return
	}
	scripts, err := handler.store.Scripts(request.Context(), filter)
	answer(writer, request, http.StatusOK, scriptsResponse{Scripts: scripts}, err, "")
}

func (handler *Handler) getScript(writer http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(writer, request, ErrUnknownScript, "")
		return
	}
	script, err := handler.store.Script(request.Context(), id)
	answer(writer, request, http.StatusOK, script, err, "")
}

func (handler *Handler) createScript(writer http.ResponseWriter, request *http.Request) {
	var body scriptBody
	if !bodyDecoder.Decode(writer, request, &body) || refused(writer, body.check(true)) {
		return
	}
	if !isFolderID(body.FolderID.value) {
		writeError(writer, request, ErrUnknownParent, "folder_id")
		return
	}
	script, err := handler.store.CreateScript(request.Context(), NewScript{
		Name:     *body.Name.value,
		FolderID: body.FolderID.value,
		Content:  valueOr(body.Content, ""),
		Favorite: valueOr(body.Favorite, false),
	})
	answer(writer, request, http.StatusCreated, script, err, "folder_id")
}

func (handler *Handler) updateScript(writer http.ResponseWriter, request *http.Request) {
	var body scriptBody
	if !bodyDecoder.Decode(writer, request, &body) || refused(writer, body.check(false)) {
		return
	}
	id := request.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(writer, request, ErrUnknownScript, "")
		return
	}
	if !isFolderID(body.FolderID.value) {
		writeError(writer, request, ErrUnknownParent, "folder_id")
		return
	}
	script, err := handler.store.UpdateScript(request.Context(), id, ScriptChange{
		Name: body.Name.value, Move: move(body.FolderID), Content: body.Content.value, Favorite: body.Favorite.value,
	})
	answer(writer, request, http.StatusOK, script, err, "folder_id")
}

func (handler *Handler) deleteScript(writer http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	err := ErrUnknownScript
	if uuidPattern.MatchString(id) {
		err = handler.store.DeleteScript(request.Context(), id)
	}
	answerDeleted(writer, request, err)
}

// isFolderID tells whether id can name a folder; nil is the top.
func isFolderID(id *string) bool {
	return id == nil || uuidPattern.MatchString(*id)
}

// refused answers with refusal when there is one.
func refused(writer http.ResponseWriter, refusal *httperror.Response) bool {
	if refusal == nil {
		return false
	}
	httperror.Write(writer, http.StatusBadRequest, *refusal)
	return true
}

// answer sends value, or the error of the store. parentField is the body's field that names the
// folder to put something in.
func answer(writer http.ResponseWriter, request *http.Request, status int, value any, err error, parentField string) {
	if err != nil {
		writeError(writer, request, err, parentField)
		return
	}
	response.WriteJSON(writer, status, value)
}

func answerDeleted(writer http.ResponseWriter, request *http.Request, err error) {
	if err != nil {
		writeError(writer, request, err, "")
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

func writeError(writer http.ResponseWriter, request *http.Request, err error, parentField string) {
	switch {
	case errors.Is(err, ErrUnknownFolder):
		httperror.Write(writer, http.StatusNotFound, httperror.Response{
			Error: "not_found", Reason: "unknown_folder", Message: "this folder does not exist", Parameter: "id",
		})
	case errors.Is(err, ErrUnknownParent):
		httperror.Write(writer, http.StatusNotFound, httperror.Response{
			Error: "not_found", Reason: "unknown_folder", Message: "the folder to put it in does not exist", Parameter: parentField,
		})
	case errors.Is(err, ErrUnknownScript):
		httperror.Write(writer, http.StatusNotFound, httperror.Response{
			Error: "not_found", Reason: "unknown_script", Message: "this script does not exist", Parameter: "id",
		})
	case errors.Is(err, ErrNameTaken):
		httperror.Write(writer, http.StatusConflict, httperror.Response{
			Error: "conflict", Reason: "name_taken", Message: "a folder beside it already has this name", Parameter: "name",
		})
	case errors.Is(err, ErrFolderNotEmpty):
		httperror.Write(writer, http.StatusConflict, httperror.Response{
			Error: "conflict", Reason: "folder_not_empty", Message: "the folder is not empty: move or delete what it holds first", Parameter: "id",
		})
	case errors.Is(err, ErrFolderCycle):
		httperror.Write(writer, http.StatusBadRequest, *invalidInput("folder_cycle", parentField, "a folder cannot go into itself or into a folder it holds"))
	case errors.Is(err, ErrTooManyScripts):
		httperror.Write(writer, http.StatusUnprocessableEntity, httperror.Response{
			Error: "limit_reached", Message: fmt.Sprintf("a project holds at most %d scripts: delete some first", MaxScripts),
		})
	default:
		slog.ErrorContext(request.Context(), "saved scripts not reached", "error", err)
		response.WriteError(writer, http.StatusInternalServerError, "internal_error", "the saved scripts could not be reached")
	}
}

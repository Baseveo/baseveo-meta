package sqlrunner

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/baseveo/baseveo-meta/internal/response"
)

const maximumScriptBytes = 1 << 20

// Handler serves the SQL API.
type Handler struct {
	runner Runner
}

// NewHandler returns the SQL API.
func NewHandler(runner Runner) *Handler {
	return &Handler{runner: runner}
}

// Register mounts the route. It has no /meta/v1 prefix: the gateway strips it before forwarding.
func (handler *Handler) Register(router *http.ServeMux, wrap func(http.Handler) http.Handler) {
	router.Handle("POST /query", wrap(http.HandlerFunc(handler.query)))
}

type queryRequest struct {
	Query string `json:"query"`
}

type queryResponse struct {
	Results []Result `json:"results"`
}

type queryErrorResponse struct {
	Error string `json:"error"`
	QueryError
}

func (handler *Handler) query(writer http.ResponseWriter, request *http.Request) {
	var body queryRequest
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, maximumScriptBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			response.WriteError(writer, http.StatusRequestEntityTooLarge, "body_too_large", "the script is over 1 MiB")
			return
		}
		response.WriteError(writer, http.StatusBadRequest, "invalid_query", `the body must be {"query": "..."}`)
		return
	}

	results, err := handler.runner.Run(request.Context(), body.Query)
	var queryError *QueryError
	switch {
	case errors.Is(err, ErrEmptyScript):
		response.WriteError(writer, http.StatusBadRequest, "invalid_query", "the query is empty")
	case errors.As(err, &queryError) && queryError.TimedOut():
		response.WriteJSON(writer, http.StatusServiceUnavailable, queryErrorResponse{Error: "statement_timeout", QueryError: *queryError})
	case errors.As(err, &queryError):
		response.WriteJSON(writer, http.StatusBadRequest, queryErrorResponse{Error: "query_failed", QueryError: *queryError})
	case err != nil:
		slog.ErrorContext(request.Context(), "script not run", "error", err)
		response.WriteError(writer, http.StatusServiceUnavailable, "database_unavailable", "the database could not run the query")
	default:
		response.WriteJSON(writer, http.StatusOK, queryResponse{Results: results})
	}
}

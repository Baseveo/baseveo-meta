package sqlrunner

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/baseveo/baseveo-go/httperror"
	"github.com/baseveo/baseveo-meta/internal/response"
)

// bodyDecoder reads the request, whose script is capped at 1 MiB.
var bodyDecoder = httperror.BodyDecoder{ErrorCode: "invalid_query", MaxBytes: 1 << 20}

// statusClientClosedRequest is the status nginx made common for a request its client gave up on.
const statusClientClosedRequest = 499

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
	if !bodyDecoder.Decode(writer, request, &body) {
		return
	}

	results, err := handler.runner.Run(request.Context(), body.Query)
	var queryError *QueryError
	switch {
	case errors.Is(err, ErrEmptyScript):
		httperror.Write(writer, http.StatusBadRequest, httperror.Response{
			Error: "invalid_query", Reason: "empty_query", Message: "the query is empty", Parameter: "query",
		})
	case errors.Is(err, ErrCancelled):
		// Nobody reads this answer; 499 (client closed request) tells the access logs why it ended.
		slog.InfoContext(request.Context(), "script cancelled by the client")
		response.WriteError(writer, statusClientClosedRequest, "query_cancelled", "the query was cancelled")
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

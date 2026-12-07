package sqlrunner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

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
	if !decodeBody(writer, request, &body) {
		return
	}

	results, err := handler.runner.Run(request.Context(), body.Query)
	var queryError *QueryError
	switch {
	case errors.Is(err, ErrEmptyScript):
		response.WriteJSON(writer, http.StatusBadRequest, response.Error{
			Error: "invalid_query", Reason: "empty_query", Message: "the query is empty", Parameter: "query",
		})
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

// decodeBody reads the JSON body into body, or answers why it cannot.
func decodeBody(writer http.ResponseWriter, request *http.Request, body *queryRequest) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, maximumScriptBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		response.WriteJSON(writer, http.StatusRequestEntityTooLarge, response.Error{
			Error: "body_too_large", Message: "the script is over 1 MiB", Parameter: "body",
		})
		return false
	}
	if err != nil {
		response.WriteError(writer, http.StatusBadRequest, "invalid_query", "request body could not be read")
		return false
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(body); err != nil {
		response.WriteJSON(writer, http.StatusBadRequest, bodyError(raw, err))
		return false
	}
	return true
}

func bodyError(raw []byte, err error) response.Error {
	invalidJSON := response.Error{Error: "invalid_query", Reason: "invalid_json", Message: "request body must be a JSON object", Parameter: "body"}
	var syntaxError *json.SyntaxError
	var typeError *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntaxError):
		if syntaxError.Offset > 0 && int(syntaxError.Offset) <= len(raw) {
			invalidJSON.Position = utf8.RuneCount(raw[:syntaxError.Offset])
		}
		return invalidJSON
	case errors.As(err, &typeError) && typeError.Field != "":
		// query is the only field, and it is a string.
		return response.Error{
			Error: "invalid_query", Reason: "invalid_field_type", Parameter: typeError.Field,
			Message: fmt.Sprintf("field %q must be a string", typeError.Field),
		}
	}
	// encoding/json has no typed error for an unknown field, only this stable message.
	if quoted, found := strings.CutPrefix(err.Error(), "json: unknown field "); found {
		name, unquoteErr := strconv.Unquote(quoted)
		if unquoteErr == nil {
			return response.Error{
				Error: "invalid_query", Reason: "unknown_field", Message: fmt.Sprintf("unknown field %q", name), Parameter: name, Expected: []string{"query"},
			}
		}
	}
	// An empty body, an array or a string: not an object at all.
	return invalidJSON
}

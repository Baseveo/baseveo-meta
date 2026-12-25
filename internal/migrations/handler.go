package migrations

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/baseveo/baseveo-go/httperror"
	"github.com/baseveo/baseveo-meta/internal/response"
)

const (
	defaultLimit = 100
	maxLimit     = 1000
)

// Handler serves the list of applied migrations.
type Handler struct {
	reader Reader
}

// NewHandler returns the migrations API.
func NewHandler(reader Reader) *Handler {
	return &Handler{reader: reader}
}

// Register mounts the route. It has no /meta/v1 prefix: the gateway strips it before forwarding.
func (handler *Handler) Register(router *http.ServeMux, wrap func(http.Handler) http.Handler) {
	router.Handle("GET /migrations", wrap(http.HandlerFunc(handler.list)))
}

type listResponse struct {
	Migrations []Migration `json:"migrations"`
	// NextAfter is the after parameter of the next page, nil on the last one.
	NextAfter *string `json:"next_after"`
}

func (handler *Handler) list(writer http.ResponseWriter, request *http.Request) {
	parameters := request.URL.Query()
	limit, refusal := parseLimit(parameters.Get("limit"))
	if refusal != nil {
		httperror.Write(writer, http.StatusBadRequest, *refusal)
		return
	}
	after := parameters.Get("after")
	// Postgres takes neither in a text value.
	if !utf8.ValidString(after) || strings.ContainsRune(after, 0) {
		httperror.Write(writer, http.StatusBadRequest, httperror.Response{
			Error: "invalid_input", Reason: "invalid_version", Message: "after must be the version of a migration", Parameter: "after",
		})
		return
	}

	page, err := handler.reader.List(request.Context(), after, limit)
	if err != nil {
		slog.ErrorContext(request.Context(), "migrations not read", "error", err)
		response.WriteError(writer, http.StatusInternalServerError, "internal_error", "the applied migrations could not be read")
		return
	}
	body := listResponse{Migrations: page.Migrations}
	if page.More {
		body.NextAfter = &page.Migrations[len(page.Migrations)-1].Version
	}
	response.WriteJSON(writer, http.StatusOK, body)
}

// parseLimit reads the limit parameter, or returns the refusal to answer.
func parseLimit(value string) (int, *httperror.Response) {
	if value == "" {
		return defaultLimit, nil
	}
	limit, err := strconv.Atoi(value)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, &httperror.Response{
			Error: "invalid_input", Reason: "invalid_integer", Message: fmt.Sprintf("limit %q is not an integer", value), Parameter: "limit",
		}
	}
	if err != nil || limit < 1 || limit > maxLimit {
		return 0, &httperror.Response{
			Error: "invalid_input", Reason: "out_of_range", Message: fmt.Sprintf("limit must be between 1 and %d", maxLimit), Parameter: "limit",
		}
	}
	return limit, nil
}

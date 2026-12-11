package catalog

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/baseveo/baseveo-go/httperror"
	"github.com/baseveo/baseveo-meta/internal/response"
)

// Handler serves the catalog API.
type Handler struct {
	reader Reader
}

// NewHandler returns the catalog API.
func NewHandler(reader Reader) *Handler {
	return &Handler{reader: reader}
}

// Register mounts the routes. They have no /meta/v1 prefix: the gateway strips it before forwarding.
func (handler *Handler) Register(router *http.ServeMux, wrap func(http.Handler) http.Handler) {
	router.Handle("GET /schemas", wrap(http.HandlerFunc(handler.schemas)))
	router.Handle("GET /schemas/{schema}/tables", wrap(http.HandlerFunc(handler.tables)))
	router.Handle("GET /schemas/{schema}/policies", wrap(http.HandlerFunc(handler.policies)))
}

type schemasResponse struct {
	Schemas []string `json:"schemas"`
}

type tablesResponse struct {
	Tables []Table `json:"tables"`
}

type policiesResponse struct {
	Policies []Policy `json:"policies"`
}

func (handler *Handler) schemas(writer http.ResponseWriter, request *http.Request) {
	schemas, err := handler.reader.Schemas(request.Context())
	if err != nil {
		slog.ErrorContext(request.Context(), "schemas not read", "error", err)
		response.WriteError(writer, http.StatusInternalServerError, "internal_error", "the catalog could not be read")
		return
	}
	response.WriteJSON(writer, http.StatusOK, schemasResponse{Schemas: schemas})
}

func (handler *Handler) tables(writer http.ResponseWriter, request *http.Request) {
	schema := request.PathValue("schema")
	tables, err := handler.reader.Tables(request.Context(), schema)
	switch {
	case errors.Is(err, ErrSchemaNotFound):
		handler.writeUnknownSchema(writer, request, schema)
	case err != nil:
		slog.ErrorContext(request.Context(), "tables not read", "error", err)
		response.WriteError(writer, http.StatusInternalServerError, "internal_error", "the catalog could not be read")
	default:
		response.WriteJSON(writer, http.StatusOK, tablesResponse{Tables: tables})
	}
}

func (handler *Handler) policies(writer http.ResponseWriter, request *http.Request) {
	schema := request.PathValue("schema")
	policies, err := handler.reader.Policies(request.Context(), schema)
	switch {
	case errors.Is(err, ErrSchemaNotFound):
		handler.writeUnknownSchema(writer, request, schema)
	case err != nil:
		slog.ErrorContext(request.Context(), "policies not read", "error", err)
		response.WriteError(writer, http.StatusInternalServerError, "internal_error", "the catalog could not be read")
	default:
		response.WriteJSON(writer, http.StatusOK, policiesResponse{Policies: policies})
	}
}

// writeUnknownSchema answers 404 for schema, with the existing schemas when they can be listed.
func (handler *Handler) writeUnknownSchema(writer http.ResponseWriter, request *http.Request, schema string) {
	refusal := httperror.Response{Error: "not_found", Reason: "unknown_schema", Message: fmt.Sprintf("no schema %q", schema), Parameter: "schema"}
	// The list only helps: without it the answer is still right.
	schemas, err := handler.reader.Schemas(request.Context())
	if err != nil {
		slog.WarnContext(request.Context(), "schemas not listed for a not found error", "error", err)
	} else {
		refusal.Expected = schemas
	}
	httperror.Write(writer, http.StatusNotFound, refusal)
}

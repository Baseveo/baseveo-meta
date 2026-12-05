package catalog

import (
	"errors"
	"log/slog"
	"net/http"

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
}

type schemasResponse struct {
	Schemas []string `json:"schemas"`
}

type tablesResponse struct {
	Tables []Table `json:"tables"`
}

func (handler *Handler) schemas(writer http.ResponseWriter, request *http.Request) {
	schemas, err := handler.reader.Schemas(request.Context())
	if err != nil {
		slog.ErrorContext(request.Context(), "schemas not read", "error", err)
		response.WriteError(writer, http.StatusInternalServerError, "internal", "the catalog could not be read")
		return
	}
	response.WriteJSON(writer, http.StatusOK, schemasResponse{Schemas: schemas})
}

func (handler *Handler) tables(writer http.ResponseWriter, request *http.Request) {
	tables, err := handler.reader.Tables(request.Context(), request.PathValue("schema"))
	switch {
	case errors.Is(err, ErrSchemaNotFound):
		response.WriteError(writer, http.StatusNotFound, "not_found", "no schema with this name")
	case err != nil:
		slog.ErrorContext(request.Context(), "tables not read", "error", err)
		response.WriteError(writer, http.StatusInternalServerError, "internal", "the catalog could not be read")
	default:
		response.WriteJSON(writer, http.StatusOK, tablesResponse{Tables: tables})
	}
}

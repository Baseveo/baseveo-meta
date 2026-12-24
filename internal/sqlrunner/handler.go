package sqlrunner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/baseveo/baseveo-go/httperror"
	"github.com/baseveo/baseveo-meta/internal/response"
)

// bodyDecoder reads the request, whose script is capped at 1 MiB.
var bodyDecoder = httperror.BodyDecoder{ErrorCode: "invalid_query", MaxBytes: 1 << 20}

// maxStatements caps a batch, which holds one transaction open while it runs.
const maxStatements = 1000

// statusClientClosedRequest is the status nginx made common for a request its client gave up on.
const statusClientClosedRequest = 499

// uncommittedOnly tells what a stopped query leaves behind, without promising more.
const uncommittedOnly = "What it had not committed is rolled back; check what it had already committed."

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

// queryRequest holds either Query or Statements. A nil Params means Query is a script; a list,
// even empty, makes it a single parameterized statement.
type queryRequest struct {
	Query      *string            `json:"query"`
	Params     []*string          `json:"params"`
	Statements []statementRequest `json:"statements"`
}

type statementRequest struct {
	Query  string    `json:"query"`
	Params []*string `json:"params"`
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

	if refusal := body.validate(); refusal != nil {
		httperror.Write(writer, http.StatusBadRequest, *refusal)
		return
	}

	results, err := handler.run(request.Context(), body)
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
	case errors.Is(err, ErrTooManyQueries):
		slog.WarnContext(request.Context(), "query refused: too many are running")
		writer.Header().Set("Retry-After", "1")
		response.WriteError(writer, http.StatusServiceUnavailable, "too_many_queries", "too many queries are running: nothing was run, try again")
	case errors.Is(err, ErrQueryTimeout):
		slog.WarnContext(request.Context(), "query stopped by QUERY_TIMEOUT")
		response.WriteError(writer, http.StatusServiceUnavailable, "query_timeout", "the query took too long in all and was stopped. "+uncommittedOnly)
	case errors.Is(err, ErrRowTooLarge):
		response.WriteError(writer, http.StatusBadRequest, "row_too_large", "a row is larger than 64 MB, and the query was stopped: select fewer or shorter columns. "+uncommittedOnly)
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

// run picks the protocol the body asks for; validate has accepted it.
func (handler *Handler) run(ctx context.Context, body queryRequest) ([]Result, error) {
	switch {
	case body.Statements != nil:
		statements := make([]Statement, len(body.Statements))
		for index, statement := range body.Statements {
			statements[index] = Statement(statement)
		}
		return handler.runner.RunBatch(ctx, statements)
	case body.Params != nil:
		result, err := handler.runner.RunStatement(ctx, Statement{Query: *body.Query, Params: body.Params})
		if err != nil {
			return nil, err
		}
		return []Result{result}, nil
	default:
		return handler.runner.Run(ctx, *body.Query)
	}
}

// validate returns the answer to a body that cannot run, or nil. An empty script is left to the
// runner.
func (body queryRequest) validate() *httperror.Response {
	switch {
	case (body.Query == nil) == (body.Statements == nil):
		return invalidQuery("query_and_statements", "body", `give either "query" or "statements"`)
	case body.Statements != nil && body.Params != nil:
		return invalidQuery("query_and_statements", "params", `"params" goes with "query": each of the "statements" has its own`)
	case body.Params != nil:
		return validateStatement(statementRequest{Query: *body.Query, Params: body.Params}, "", "the query")
	case body.Statements == nil:
		return nil
	case len(body.Statements) == 0:
		return invalidQuery("empty_query", "statements", `"statements" is empty`)
	case len(body.Statements) > maxStatements:
		refusal := invalidQuery("too_many_statements", "statements", fmt.Sprintf("a batch holds at most %d statements", maxStatements))
		refusal.Expected = []string{fmt.Sprintf("1 to %d statements", maxStatements)}
		return refusal
	}
	for index, statement := range body.Statements {
		if refusal := validateStatement(statement, fmt.Sprintf("statements.%d.", index), fmt.Sprintf("statement %d", index)); refusal != nil {
			return refusal
		}
	}
	return nil
}

// validateStatement checks one parameterized statement. parent prefixes the path of the field at fault,
// as the body decoder writes it, and name is what the message calls the statement.
func validateStatement(statement statementRequest, parent, name string) *httperror.Response {
	switch {
	case strings.TrimSpace(statement.Query) == "":
		return invalidQuery("empty_query", parent+"query", name+" is empty")
	case len(statement.Params) > MaxParams:
		return invalidQuery("too_many_params", parent+"params", fmt.Sprintf("%s has more than %d parameters", name, MaxParams))
	default:
		return nil
	}
}

func invalidQuery(reason, parameter, message string) *httperror.Response {
	return &httperror.Response{Error: "invalid_query", Reason: reason, Message: message, Parameter: parameter}
}

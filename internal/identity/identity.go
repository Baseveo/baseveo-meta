// Package identity lets only service_role callers through. The meta service reads the whole
// catalog and runs any SQL, so the service_role key is the only credential it accepts.
package identity

import (
	"net/http"

	"github.com/baseveo/baseveo-go/httperror"
	"github.com/baseveo/baseveo-meta/internal/response"
)

// RoleHeader is set by the gateway, which removes any value a client sends.
const RoleHeader = "X-Baseveo-Role"

// ServiceRole is the only role allowed to call the meta service.
const ServiceRole = "service_role"

// RequireServiceRole wraps next so that it only runs for service_role callers. The gateway
// already refuses other callers on /meta/v1; this check keeps the service safe on its own.
func RequireServiceRole(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.Header.Get(RoleHeader) {
		case "":
			response.WriteError(writer, http.StatusUnauthorized, "missing_identity", "requests must come through the gateway")
		case ServiceRole:
			next.ServeHTTP(writer, request)
		default:
			httperror.Write(writer, http.StatusForbidden, httperror.Response{
				Error: "forbidden", Reason: "role_not_allowed", Message: "the meta API needs the service_role key",
				Parameter: "apikey", Expected: []string{ServiceRole},
			})
		}
	})
}

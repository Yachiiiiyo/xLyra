package admin

import (
	"net/http"
	"testing"
)

func TestListAuditLogsRejectsInvalidSuccessFilterBeforeAuthService(t *testing.T) {
	t.Parallel()

	handler := Handler{}
	rec := adminPerform(
		handler.ListAuditLogs,
		adminTestRequest(http.MethodGet, "/api/v1/audit-logs?success=not-bool", ""),
	)

	assertAdminErrorCode(t, rec, http.StatusBadRequest, "invalid_success")
}

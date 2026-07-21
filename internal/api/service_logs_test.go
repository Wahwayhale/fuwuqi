package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestServiceLogHistorySearchAndCursorPagination(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertUpdateTestService(t, db, "container-1")
	for index, message := range []string{"server started", "request failed", "request recovered"} {
		_, err := db.Exec(`INSERT INTO service_logs
			(service_id, container_id, source_key, message, logged_at, logged_at_unix_nano)
			VALUES ('svc-update', 'container-1', ?, ?, ?, ?)`,
			fmt.Sprintf("key-%d", index), message,
			fmt.Sprintf("2026-07-17T12:00:0%dZ", index), int64(index+1),
		)
		if err != nil {
			t.Fatal(err)
		}
	}

	res := performAuthorizedRequest(t, server, http.MethodGet, "/api/v1/services/svc-update/logs/history?q=request&limit=1")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", res.Code, res.Body.String())
	}
	var first struct {
		Code int `json:"code"`
		Data struct {
			Items        []serviceLogItem `json:"items"`
			HasMore      bool             `json:"has_more"`
			NextBeforeID int64            `json:"next_before_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Data.Items) != 1 || first.Data.Items[0].Message != "request recovered" || !first.Data.HasMore {
		t.Fatalf("first page = %+v", first.Data)
	}

	path := fmt.Sprintf("/api/v1/services/svc-update/logs/history?q=request&limit=1&before_id=%d", first.Data.NextBeforeID)
	res = performAuthorizedRequest(t, server, http.MethodGet, path)
	if res.Code != http.StatusOK || !containsResponse(res.Body.String(), "request failed") {
		t.Fatalf("second page status/body = %d %s", res.Code, res.Body.String())
	}
}

func TestServiceLogHistoryRejectsInvalidCursorAndUnknownService(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	res := performAuthorizedRequest(t, server, http.MethodGet, "/api/v1/services/missing/logs/history")
	if res.Code != http.StatusNotFound {
		t.Fatalf("unknown service status = %d", res.Code)
	}
	insertUpdateTestService(t, db, "")
	res = performAuthorizedRequest(t, server, http.MethodGet, "/api/v1/services/svc-update/logs/history?before_id=bad")
	if res.Code != http.StatusBadRequest {
		t.Fatalf("invalid cursor status = %d", res.Code)
	}
}

func containsResponse(body, text string) bool {
	for index := 0; index+len(text) <= len(body); index++ {
		if body[index:index+len(text)] == text {
			return true
		}
	}
	return false
}

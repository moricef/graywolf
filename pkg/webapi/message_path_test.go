package webapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chrissnell/graywolf/pkg/webapi/dto"
)

func TestMessageRFPathPersistence(t *testing.T) {
	_, mux, _ := newMessagesTestServer(t, &fakeMessagesSvc{})
	for _, path := range []string{"WIDE1-1,WIDE2-2", "SOMTNP,PINAL,GRNSPK", ""} {
		body, _ := json.Marshal(dto.MessagePreferencesRequest{FallbackPolicy: "rf_only", DefaultPath: path, RetryMaxAttempts: 5, RetentionDays: 17, MaxMessageTextOverride: 200})
		put := httptest.NewRecorder()
		mux.ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/messages/preferences", strings.NewReader(string(body))))
		if put.Code != http.StatusOK {
			t.Fatalf("PUT %q: %d %s", path, put.Code, put.Body.String())
		}
		get := httptest.NewRecorder()
		mux.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/messages/preferences", nil))
		var prefs dto.MessagePreferencesResponse
		if err := json.Unmarshal(get.Body.Bytes(), &prefs); err != nil {
			t.Fatal(err)
		}
		if prefs.DefaultPath != path || prefs.RetryMaxAttempts != 5 || prefs.RetentionDays != 17 || prefs.MaxMessageTextOverride != 200 || prefs.FallbackPolicy != "rf_only" {
			t.Fatalf("preferences changed: %+v", prefs)
		}
	}
	bad := httptest.NewRecorder()
	mux.ServeHTTP(bad, httptest.NewRequest(http.MethodPut, "/api/messages/preferences", strings.NewReader(`{"default_path":"WIDE2-2*"}`)))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid path status %d", bad.Code)
	}
}

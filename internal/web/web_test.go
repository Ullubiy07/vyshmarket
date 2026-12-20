package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRegisterServesDashboard(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux)

	cases := []struct {
		path        string
		contentType string
		content     string
	}{
		{"/", "text/html", "Личный кабинет"},
		{"/assets/styles.css", "text/css", ".dashboard"},
		{"/assets/app.js", "javascript", "X-User-ID"},
	}

	for _, test := range cases {
		t.Run(test.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
			if response.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", response.Code)
			}
			if !strings.Contains(response.Header().Get("Content-Type"), test.contentType) {
				t.Fatalf("unexpected content type %q", response.Header().Get("Content-Type"))
			}
			if !strings.Contains(response.Body.String(), test.content) {
				t.Fatalf("expected content %q", test.content)
			}
		})
	}

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/unknown", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown route, got %d", response.Code)
	}
}

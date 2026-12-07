package folo

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/csh0101/loopback/server/internal/sources"
)

func TestAM041MockFetchContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/favorites" || r.URL.Query().Get("cursor") != "" || r.URL.Query().Get("limit") != "2" {
			t.Errorf("unexpected request: %s %s", r.URL.Path, r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"favorites":[{"folo_ref":"ref_1","title":"合成收藏","author_label":"示例","url":"https://example.test/a","favorited_at":"2026-12-06T01:30:00Z"}],"next_cursor":"page-2","has_more":true}`))
	}))
	defer server.Close()
	mock := NewMock(Options{BaseURL: server.URL})
	if err := mock.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mock.Status().Status != "ok" {
		t.Fatalf("status = %+v", mock.Status())
	}
	page, err := mock.Fetch(context.Background(), "", 2)
	if err != nil || len(page.Favorites) != 1 || page.Favorites[0].FoloRef != "ref_1" || page.NextCursor != "page-2" || !page.HasMore {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if err := mock.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestAM041MockErrorsAndNoNetworkWithoutURL(t *testing.T) {
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	if _, err := NewMock(Options{BaseURL: unauthorized.URL}).Fetch(context.Background(), "", 1); !errors.Is(err, sources.ErrCandidateAuthFailed) {
		t.Fatalf("auth error = %v", err)
	}
	invalid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`not-json`))
	}))
	defer invalid.Close()
	if _, err := NewMock(Options{BaseURL: invalid.URL}).Fetch(context.Background(), "", 1); !errors.Is(err, sources.ErrCandidateInvalidResponse) {
		t.Fatalf("invalid error = %v", err)
	}
	empty := NewMock(Options{})
	if err := empty.Start(context.Background()); err != nil || empty.Status().Status != "unconfigured" {
		t.Fatalf("empty mock = %+v, %v", empty.Status(), err)
	}
	if _, err := empty.Fetch(context.Background(), "", 1); !errors.Is(err, sources.ErrUnavailable) {
		t.Fatalf("empty fetch = %v", err)
	}
}

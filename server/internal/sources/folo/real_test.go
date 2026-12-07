package folo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
)

type fakeCLIRunner struct {
	out  []byte
	err  error
	args []string
}

func (f *fakeCLIRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.args = args
	return f.out, f.err
}

func newRealForTest(t *testing.T, runner CLIRunner) *Real {
	t.Helper()
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	if err := os.WriteFile(config, []byte("{\"token\":\"synthetic-not-read\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	npx := filepath.Join(dir, "npx")
	if err := os.WriteFile(npx, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := NewReal(RealOptions{Runner: runner, NpxPath: npx, ConfigPath: config})
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRealFetchMapsOfficialCollectionSchema(t *testing.T) {
	runner := &fakeCLIRunner{out: []byte(`{"ok":true,"data":{"entries":[{"collections":{"createdAt":"2026-12-07T01:00:00.000Z"},"entries":{"id":"e1","title":"Synthetic favorite","url":"https://example.test/entry","author":"Synthetic Author","publishedAt":"2026-12-06T01:00:00.000Z","insertedAt":"2026-12-06T02:00:00.000Z"}}],"nextCursor":"cursor-2","hasNext":true},"error":null}`)}
	r := newRealForTest(t, runner)
	page, err := r.Fetch(context.Background(), "cursor-1", 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Favorites) != 1 || page.NextCursor != "cursor-2" || !page.HasMore {
		t.Fatalf("page = %+v", page)
	}
	favorite := page.Favorites[0]
	if favorite.FoloRef != "e1" || favorite.Title != "Synthetic favorite" || favorite.URL != "https://example.test/entry" || favorite.AuthorLabel != "Synthetic Author" {
		t.Fatalf("favorite = %+v", favorite)
	}
	if favorite.PublishedAt == nil || favorite.FavoritedAt == nil || favorite.FavoritedAt.Equal(*favorite.PublishedAt) {
		t.Fatalf("times = %+v", favorite)
	}
	if got := r.Status().Status; got != protocol.SourceOK || r.Status().LastEventAt == nil {
		t.Fatalf("status = %+v", r.Status())
	}
	if len(runner.args) < 8 || runner.args[len(runner.args)-2] != "--cursor" || runner.args[len(runner.args)-1] != "cursor-1" {
		t.Fatalf("cursor args = %v", runner.args)
	}
	for i, arg := range runner.args {
		if arg == "--limit" && runner.args[i+1] != "100" {
			t.Fatalf("limit not clamped: %v", runner.args)
		}
	}
}

func TestRealFetchErrorsAreSanitized(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantError  error
		wantStatus protocol.SourceStatus
	}{
		{"unauthorized", `{"ok":false,"error":{"code":"UNAUTHORIZED","message":"secret token"}}`, sources.ErrCandidateAuthFailed, protocol.SourceAuthFailed},
		{"network", `{"ok":false,"error":{"code":"NETWORK_ERROR","message":"secret token"}}`, nil, protocol.SourceError},
		{"unknown", `{"ok":false,"error":{"code":"UNKNOWN_ERROR","message":"secret token"}}`, nil, protocol.SourceError},
		{"timeout", `{"ok":false,"error":{"code":"TIMEOUT_ERROR","message":"secret token"}}`, nil, protocol.SourceError},
		{"rate_limit", `{"ok":false,"error":{"code":"HTTP_429","message":"secret token"}}`, nil, protocol.SourceError},
		{"server_error", `{"ok":false,"error":{"code":"HTTP_5XX","message":"secret token"}}`, nil, protocol.SourceError},
		{"invalid", `not-json-with-secret-token`, sources.ErrCandidateInvalidResponse, protocol.SourceError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRealForTest(t, &fakeCLIRunner{out: []byte(tc.body)})
			_, err := r.Fetch(context.Background(), "", 1)
			if tc.wantError != nil && !errors.Is(err, tc.wantError) {
				t.Fatalf("error = %v, want %v", err, tc.wantError)
			}
			if tc.wantError == nil && err == nil {
				t.Fatal("expected temporary error")
			}
			if strings.Contains(err.Error(), "secret token") {
				t.Fatalf("error leaked content: %v", err)
			}
			if got := r.Status().Status; got != tc.wantStatus {
				t.Fatalf("status = %s, want %s", got, tc.wantStatus)
			}
		})
	}
}

func TestRealStartDoesNotReadConfigContents(t *testing.T) {
	runner := &fakeCLIRunner{}
	r := newRealForTest(t, runner)
	if len(runner.args) != 0 {
		t.Fatalf("Start must not run CLI: %v", runner.args)
	}
	if err := r.Stop(); err != nil {
		t.Fatal(err)
	}
	if got := r.Status().Status; got != protocol.SourceDisconnected {
		t.Fatalf("status = %s", got)
	}
	if _, err := r.Fetch(context.Background(), "", 1); !errors.Is(err, sources.ErrUnavailable) {
		t.Fatalf("stopped Fetch error = %v", err)
	}
}

func TestRealMissingConfigIsSecretUnavailable(t *testing.T) {
	r := NewReal(RealOptions{Runner: &fakeCLIRunner{}, NpxPath: "/synthetic/npx", ConfigPath: filepath.Join(t.TempDir(), "missing.json")})
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.Status().Status; got != protocol.SourceSecretUnavailable {
		t.Fatalf("status = %s", got)
	}
	if _, err := r.Fetch(context.Background(), "", 1); !errors.Is(err, sources.ErrUnavailable) {
		t.Fatalf("Fetch error = %v", err)
	}
}

func TestAM041RealFoloReadOnly(t *testing.T) {
	if os.Getenv("LOOPBACK_FOLO_REAL_READONLY") != "1" {
		t.Skip("set LOOPBACK_FOLO_REAL_READONLY=1 to run the live read-only CLI check")
	}
	r := NewReal(RealOptions{})
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.Status().Status != protocol.SourceOK {
		t.Fatalf("status = %s", r.Status().Status)
	}
	page, err := r.Fetch(context.Background(), "", 1)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(page.Favorites) == 0 {
		t.Fatal("live collection returned no favorites")
	}
	t.Logf("live_favorites=%d nextCursor_present=%t hasNext=%t", len(page.Favorites), page.NextCursor != "", page.HasMore)
}

func TestExecCLIRunnerUsesStderrEnvelope(t *testing.T) {
	out, err := execCLIRunner{}.Run(context.Background(), "sh", "-c", "printf '%s' '{\"ok\":false,\"error\":{\"code\":\"UNAUTHORIZED\",\"message\":\"secret\"}}' >&2; exit 1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseCLIPage(out); !errors.Is(err, sources.ErrCandidateAuthFailed) {
		t.Fatalf("stderr envelope error = %v", err)
	}
}

func TestRealRejectsEntriesWithNoMappableFavorite(t *testing.T) {
	r := newRealForTest(t, &fakeCLIRunner{out: []byte(`{"ok":true,"data":{"entries":[{"collections":{"createdAt":"2026-12-07T01:00:00.000Z"},"entries":{"title":"missing id"}}],"nextCursor":"cursor-2","hasNext":true}}`)})
	if _, err := r.Fetch(context.Background(), "", 1); !errors.Is(err, sources.ErrCandidateInvalidResponse) {
		t.Fatalf("empty mapping error = %v", err)
	}
}

func TestRealCLIArgsAndEnvironment(t *testing.T) {
	t.Setenv("FOLO_TOKEN", "do-not-pass")
	runner := &fakeCLIRunner{out: []byte(`{"ok":true,"data":{"entries":[],"nextCursor":"","hasNext":false}}`)}
	r := newRealForTest(t, runner)
	if _, err := r.Fetch(context.Background(), "", 1); err != nil {
		t.Fatal(err)
	}
	wantPrefix := []string{"--yes", "folocli@latest", "collection", "list", "--limit", "1", "--format", "json"}
	if len(runner.args) < len(wantPrefix) {
		t.Fatalf("args = %v", runner.args)
	}
	for i, want := range wantPrefix {
		if runner.args[i] != want {
			t.Fatalf("args[%d] = %q, want %q (full %v)", i, runner.args[i], want, runner.args)
		}
	}
	out, err := execCLIRunner{}.Run(context.Background(), "sh", "-c", "printf '%s' \"${FOLO_TOKEN+x}\"")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Fatalf("child process saw FOLO_TOKEN: %q", out)
	}
}

func TestRealNonExecutableNpxIsSecretUnavailable(t *testing.T) {
	dir := t.TempDir()
	npx := filepath.Join(dir, "npx")
	if err := os.WriteFile(npx, []byte("not executable\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "config.json")
	if err := os.WriteFile(config, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewReal(RealOptions{Runner: &fakeCLIRunner{}, NpxPath: npx, ConfigPath: config})
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.Status().Status; got != protocol.SourceSecretUnavailable {
		t.Fatalf("status = %s", got)
	}
}

func TestWithoutFoloToken(t *testing.T) {
	got := withoutFoloToken([]string{"PATH=/synthetic/runtime", "FOLO_TOKEN=do-not-pass", "HOME=/tmp"})
	if len(got) != 2 || strings.Contains(strings.Join(got, "\n"), "FOLO_TOKEN") {
		t.Fatalf("env = %v", got)
	}
}

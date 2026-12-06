package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"reflect"
	"testing"
	"time"
)

// TestAM041SyntheticFoloFetchContract 只验证合成样例与 CandidateSource 签名。
// 它不访问网络或真实账号，也不代表 W1 适配器已经实现。
func TestAM041SyntheticFoloFetchContract(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/sources/folo/fetch-page.json")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Favorites []struct {
			FoloRef     string     `json:"folo_ref"`
			Title       string     `json:"title"`
			AuthorLabel string     `json:"author_label"`
			URL         string     `json:"url"`
			PublishedAt *time.Time `json:"published_at"`
			FavoritedAt *time.Time `json:"favorited_at"`
		} `json:"favorites"`
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&page); err != nil {
		t.Fatalf("decode synthetic contract: %v", err)
	}
	if len(page.Favorites) != 2 || page.NextCursor != "opaque:page-2" || !page.HasMore {
		t.Fatalf("unexpected page shape: %+v", page)
	}
	seen := map[string]bool{}
	for _, favorite := range page.Favorites {
		if favorite.FoloRef == "" || seen[favorite.FoloRef] {
			t.Fatalf("empty or duplicate folo_ref: %q", favorite.FoloRef)
		}
		seen[favorite.FoloRef] = true
		if favorite.URL != "" {
			u, err := url.Parse(favorite.URL)
			if err != nil || u.Scheme != "https" || u.Hostname() != "example.test" {
				t.Fatalf("synthetic URL must stay on example.test: %q", favorite.URL)
			}
		}
		if favorite.FavoritedAt == nil {
			t.Fatalf("sample favorited_at missing for %s", favorite.FoloRef)
		}
		mapped := RawFavorite{
			FoloRef: favorite.FoloRef, Title: favorite.Title, AuthorLabel: favorite.AuthorLabel,
			URL: favorite.URL, PublishedAt: favorite.PublishedAt, FavoritedAt: favorite.FavoritedAt,
		}
		if mapped.FoloRef == "" || mapped.Title == "" {
			t.Fatalf("mapping lost required raw fields: %+v", mapped)
		}
	}

	// 编译期固定 Start/Stop/Status/Fetch(ctx, cursor, limit) 与 FetchResult 形状。
	var _ CandidateSource = contractSource{}
	got, err := contractSource{}.Fetch(context.Background(), "", 2)
	if err != nil || len(got.Favorites) != 2 || got.NextCursor != "opaque:page-2" || !got.HasMore {
		t.Fatalf("FetchResult mapping failed: %+v, %v", got, err)
	}
	field, ok := reflect.TypeOf(got).FieldByName("Favorites")
	if !ok || field.Type.Kind() != reflect.Slice {
		t.Fatal("FetchResult.Favorites must be a slice")
	}
	_, invalid := contractSource{}.Fetch(context.Background(), "", 0)
	if invalid == nil {
		t.Fatal("test fake rejects non-positive limit")
	}
}

type contractSource struct{}

func (contractSource) Start(context.Context) error { return nil }
func (contractSource) Stop() error                 { return nil }
func (contractSource) Status() Status              { return Status{} }
func (contractSource) Fetch(_ context.Context, cursor string, limit int) (FetchResult, error) {
	if limit <= 0 {
		return FetchResult{}, errors.New("non-positive limit")
	}
	raw, err := os.ReadFile("../../testdata/sources/folo/fetch-page.json")
	if err != nil {
		return FetchResult{}, err
	}
	var page struct {
		Favorites []struct {
			FoloRef     string     `json:"folo_ref"`
			Title       string     `json:"title"`
			AuthorLabel string     `json:"author_label"`
			URL         string     `json:"url"`
			PublishedAt *time.Time `json:"published_at"`
			FavoritedAt *time.Time `json:"favorited_at"`
		} `json:"favorites"`
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return FetchResult{}, err
	}
	out := FetchResult{NextCursor: page.NextCursor, HasMore: page.HasMore}
	for _, favorite := range page.Favorites {
		out.Favorites = append(out.Favorites, RawFavorite{
			FoloRef: favorite.FoloRef, Title: favorite.Title, AuthorLabel: favorite.AuthorLabel,
			URL: favorite.URL, PublishedAt: favorite.PublishedAt, FavoritedAt: favorite.FavoritedAt,
		})
	}
	return out, nil
}

// Package folo 提供 AM-041 的 mock CandidateSource。它只实现合成合同，不代表真实 Folo API。
package folo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

// Options 是 mock 适配器选项。BaseURL 为空时保持 unconfigured，不访问网络。
type Options struct {
	Core    *core.Core
	BaseURL string
}

// Mock 是只读假事件源。它只解码 FetchResult 和映射 RawFavorite，不规范化、不聚合、不写库。
type Mock struct {
	core    *core.Core
	baseURL string
	client  *http.Client

	mu      sync.Mutex
	status  sources.Status
	started bool
}

// NewMock 构造合成适配器；真实 Folo 端点、鉴权、分页与限流仍是 OPEN。
func NewMock(opts Options) *Mock {
	return &Mock{core: opts.Core, baseURL: strings.TrimRight(opts.BaseURL, "/"),
		client: &http.Client{Transport: &http.Transport{Proxy: nil}},
		status: sources.Status{Status: protocol.SourceUnconfigured}}
}

// Start 在配置了 mock 地址时标记 ok；没有地址时不访问网络并保持 unconfigured。
func (m *Mock) Start(ctx context.Context) error {
	m.mu.Lock()
	m.started = m.baseURL != ""
	status := protocol.SourceUnconfigured
	if m.started {
		status = protocol.SourceOK
	}
	m.status.Status = status
	m.mu.Unlock()
	if m.core != nil {
		_, err := m.core.Write(ctx, func(tx store.WriteTx) error {
			return m.core.Sources.SetStatus(ctx, tx, protocol.SourceIDFolo, status, "")
		})
		return err
	}
	return nil
}

// Stop 停止 mock；不访问真实账号，也不清除候选。
func (m *Mock) Stop() error {
	m.mu.Lock()
	m.started = false
	m.status.Status = protocol.SourceDisconnected
	m.mu.Unlock()
	return nil
}

// Status 返回 mock 的内存状态。
func (m *Mock) Status() sources.Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// Fetch 按 ctx、cursor 和 limit 请求一页合成收藏。
func (m *Mock) Fetch(ctx context.Context, cursor string, limit int) (sources.FetchResult, error) {
	if limit <= 0 {
		return sources.FetchResult{}, errors.New("folo mock: limit must be positive")
	}
	if m.baseURL == "" {
		return sources.FetchResult{}, sources.ErrUnavailable
	}
	endpoint := m.baseURL + "/favorites?cursor=" + url.QueryEscape(cursor) + "&limit=" + fmt.Sprint(limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return sources.FetchResult{}, err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return sources.FetchResult{}, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return sources.FetchResult{}, sources.ErrCandidateAuthFailed
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return sources.FetchResult{}, errors.New("folo mock: temporary failure")
	case resp.StatusCode != http.StatusOK:
		return sources.FetchResult{}, sources.ErrCandidateInvalidResponse
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return sources.FetchResult{}, err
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
	if err := json.Unmarshal(body, &page); err != nil {
		return sources.FetchResult{}, sources.ErrCandidateInvalidResponse
	}
	out := sources.FetchResult{NextCursor: page.NextCursor, HasMore: page.HasMore}
	for _, favorite := range page.Favorites {
		out.Favorites = append(out.Favorites, sources.RawFavorite{FoloRef: favorite.FoloRef, Title: favorite.Title,
			AuthorLabel: favorite.AuthorLabel, URL: favorite.URL, PublishedAt: favorite.PublishedAt, FavoritedAt: favorite.FavoritedAt})
	}
	return out, nil
}

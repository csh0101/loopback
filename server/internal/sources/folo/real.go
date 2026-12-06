package folo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

// CLIRunner 执行官方 Folo CLI。测试注入合成 JSON，不访问真实账号。
type CLIRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type execCLIRunner struct{}

func (execCLIRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// 只使用 CLI 自己的 ~/.folo/config.json，不把 FOLO_TOKEN 传给子进程，也不记录 argv 里的内容。
	cmd.Env = append(withoutFoloToken(os.Environ()), "NO_COLOR=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	// 官方 CLI 在业务错误时也把稳定的 JSON envelope 写到 stdout 或 stderr，并以非零状态退出。
	// 有 JSON 时交给 parseCLIPage 分类，避免把 NETWORK_ERROR/UNAUTHORIZED 笼统成命令失败。
	if len(out) > 0 {
		return out, nil
	}
	if stderr.Len() > 0 {
		return stderr.Bytes(), nil
	}
	return out, err
}

func withoutFoloToken(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if !strings.HasPrefix(entry, "FOLO_TOKEN=") {
			out = append(out, entry)
		}
	}
	return out
}

// RealOptions 是真实 Folo CLI 适配器选项。默认不读取凭据内容，也不访问网络。
type RealOptions struct {
	Core       *core.Core
	Runner     CLIRunner
	NpxPath    string
	ConfigPath string
}

// Real 是官方 Folo CLI 的只读 CandidateSource。它不直接调用未核实端点，不读取正文，
// 不改变账号状态；所有输出只用于映射 RawFavorite，不写日志。
type Real struct {
	core       *core.Core
	runner     CLIRunner
	npxPath    string
	configPath string

	mu           sync.Mutex
	started      bool
	status       sources.Status
	lastEventAt  *time.Time
	lastFetchErr error
}

// NewReal 构造真实适配器。ConfigPath 只做存在/权限预检，不读取内容。
func NewReal(opts RealOptions) *Real {
	runner := opts.Runner
	if runner == nil {
		runner = execCLIRunner{}
	}
	npxPath := opts.NpxPath
	if npxPath == "" {
		npxPath, _ = exec.LookPath("npx")
	}
	configPath := opts.ConfigPath
	if configPath == "" {
		if home, err := os.UserHomeDir(); err == nil {
			configPath = home + "/.folo/config.json"
		}
	}
	return &Real{core: opts.Core, runner: runner, npxPath: npxPath, configPath: configPath,
		status: sources.Status{Status: protocol.SourceUnconfigured}}
}

// Start 只做本地预检：npx 与登录配置文件是否存在。不访问网络，不读取配置内容。
func (r *Real) Start(ctx context.Context) error {
	r.mu.Lock()
	r.started = false
	status := protocol.SourceSecretUnavailable
	message := "Folo CLI 或登录配置不可用"
	npxAvailable := false
	if r.npxPath != "" {
		if info, err := os.Stat(r.npxPath); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			npxAvailable = true
		}
	}
	if npxAvailable && r.configPath != "" {
		if info, err := os.Stat(r.configPath); err == nil && info.Mode().IsRegular() && info.Mode().Perm() == 0o600 {
			r.started = true
			status = protocol.SourceOK
			message = ""
		}
	}
	r.status = sources.Status{Status: status, Message: message}
	r.mu.Unlock()
	if r.core != nil {
		_, err := r.core.Write(ctx, func(tx store.WriteTx) error {
			return r.core.Sources.SetStatus(ctx, tx, protocol.SourceIDFolo, status, message)
		})
		return err
	}
	return nil
}

// Stop 停止适配器；不访问真实账号，也不清除候选。
func (r *Real) Stop() error {
	r.mu.Lock()
	r.started = false
	r.status.Status = protocol.SourceDisconnected
	r.mu.Unlock()
	return nil
}

// Status 返回内存状态，不包含任何收藏或凭据内容。
func (r *Real) Status() sources.Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return sources.Status{Status: r.status.Status, Message: r.status.Message, LastEventAt: r.lastEventAt}
}

// Fetch 调用官方 CLI 的 collection list，按 cursor/limit 读取一页收藏。
func (r *Real) Fetch(ctx context.Context, cursor string, limit int) (sources.FetchResult, error) {
	if limit <= 0 {
		return sources.FetchResult{}, errors.New("folo real: limit must be positive")
	}
	if limit > 100 {
		limit = 100
	}
	r.mu.Lock()
	started := r.started
	r.mu.Unlock()
	if !started {
		return sources.FetchResult{}, sources.ErrUnavailable
	}
	args := []string{"--yes", "folocli@latest", "collection", "list", "--limit", fmt.Sprint(limit), "--format", "json"}
	if cursor != "" {
		args = append(args, "--cursor", cursor)
	}
	out, err := r.runner.Run(ctx, r.npxPath, args...)
	if err != nil {
		r.noteFetchError(errors.New("folo cli: command failed"))
		return sources.FetchResult{}, errors.New("folo cli: command failed")
	}
	page, err := parseCLIPage(out)
	if err != nil {
		r.noteFetchError(err)
		return sources.FetchResult{}, err
	}
	r.noteFetchSuccess()
	return page, nil
}

func (r *Real) noteFetchSuccess() {
	now := time.Now()
	r.mu.Lock()
	r.status = sources.Status{Status: protocol.SourceOK}
	r.lastEventAt = &now
	r.lastFetchErr = nil
	r.mu.Unlock()
}

func (r *Real) noteFetchError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastFetchErr = err
	status := protocol.SourceError
	if errors.Is(err, sources.ErrCandidateAuthFailed) {
		status = protocol.SourceAuthFailed
	} else if errors.Is(err, sources.ErrCandidateSecretUnavailable) {
		status = protocol.SourceSecretUnavailable
	}
	r.status = sources.Status{Status: status, Message: "Folo CLI 读取失败"}
}

type cliEntry struct {
	Collections map[string]any `json:"collections"`
	Entries     map[string]any `json:"entries"`
	Feeds       map[string]any `json:"feeds"`
}

type cliPage struct {
	OK    bool          `json:"ok"`
	Data  *cliPageData  `json:"data"`
	Error *cliPageError `json:"error"`
}

type cliPageData struct {
	Entries    []cliEntry `json:"entries"`
	NextCursor string     `json:"nextCursor"`
	HasNext    bool       `json:"hasNext"`
}

type cliPageError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func parseCLIPage(out []byte) (sources.FetchResult, error) {
	var page cliPage
	if err := json.Unmarshal(out, &page); err != nil {
		return sources.FetchResult{}, sources.ErrCandidateInvalidResponse
	}
	if !page.OK {
		if page.Error == nil {
			return sources.FetchResult{}, sources.ErrCandidateInvalidResponse
		}
		switch strings.ToUpper(page.Error.Code) {
		case "UNAUTHORIZED":
			return sources.FetchResult{}, sources.ErrCandidateAuthFailed
		case "SECRET_UNAVAILABLE":
			return sources.FetchResult{}, sources.ErrCandidateSecretUnavailable
		case "NETWORK_ERROR", "TIMEOUT_ERROR", "UNKNOWN_ERROR", "HTTP_429", "HTTP_5XX":
			return sources.FetchResult{}, errors.New("folo cli: temporary failure")
		default:
			return sources.FetchResult{}, sources.ErrCandidateInvalidResponse
		}
	}
	if page.Data == nil {
		return sources.FetchResult{}, sources.ErrCandidateInvalidResponse
	}
	result := sources.FetchResult{NextCursor: page.Data.NextCursor, HasMore: page.Data.HasNext}
	for _, entry := range page.Data.Entries {
		favorite, ok := mapCLIFavorite(entry)
		if ok {
			result.Favorites = append(result.Favorites, favorite)
		}
	}
	if len(page.Data.Entries) > 0 && len(result.Favorites) == 0 {
		return sources.FetchResult{}, sources.ErrCandidateInvalidResponse
	}
	return result, nil
}

func mapCLIFavorite(entry cliEntry) (sources.RawFavorite, bool) {
	id, _ := entry.Entries["id"].(string)
	title, _ := entry.Entries["title"].(string)
	if id == "" || title == "" {
		return sources.RawFavorite{}, false
	}
	url, _ := entry.Entries["url"].(string)
	author, _ := entry.Entries["author"].(string)
	published, _ := entry.Entries["publishedAt"].(string)
	inserted, _ := entry.Entries["insertedAt"].(string)
	favorited, _ := entry.Collections["createdAt"].(string)
	if favorited == "" {
		favorited = inserted
	}
	return sources.RawFavorite{
		FoloRef: id, Title: title, AuthorLabel: author, URL: url,
		PublishedAt: parseCLITime(published), FavoritedAt: parseCLITime(favorited),
	}, true
}

func parseCLITime(value string) *time.Time {
	if value == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z"} {
		if t, err := time.Parse(layout, value); err == nil {
			return &t
		}
	}
	return nil
}

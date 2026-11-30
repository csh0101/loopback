package rpc

import (
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
)

// 限速与连接数（SPEC §17.8、§5.10 第 4 级）：每个客户端按令牌桶限速 rate.per_client_rps、突发 rate.burst；
// 每个客户端最多 MaxConnsPerClient 个并发连接。

// 默认值（SPEC §14.1）。配置为 0 时使用。
const (
	DefaultRatePerClientRPS = 20
	DefaultRateBurst        = 40
)

// MaxConnsTotal 是服务同时保持的连接总数上限（文件描述符保护；按客户端的上限见 MaxConnsPerClient）。
const MaxConnsTotal = 1024

// LimitKey 返回限速与连接计数的“客户端”维度（SPEC §17.8）：已注册客户端（含 pending）按 client_id，
// UI 为 "ui"，匿名调用方按对端 pid 区分（与连接建立时的计数键相同，见 PeerLimitKey）。
func LimitKey(p core.Principal, peerPID int32) string {
	switch {
	case p.Client != nil:
		return "client:" + p.Client.ID
	case p.Role == protocol.RoleUI:
		return "ui"
	default:
		return PeerLimitKey(peerPID)
	}
}

// PeerLimitKey 是尚未认证（含匿名）的连接按对端进程计数的键（SPEC §17.8）。
func PeerLimitKey(peerPID int32) string { return "peer:" + strconv.FormatInt(int64(peerPID), 10) }

// RateLimiter 是按键的令牌桶（SPEC §17.8）。并发安全；时间由 now 注入（测试用假时钟）。
type RateLimiter struct {
	mu      sync.Mutex
	rate    float64 // 令牌/秒
	burst   float64
	now     func() time.Time
	buckets map[string]*bucket
	calls   int
}

type bucket struct {
	tokens float64
	last   time.Time
}

// NewRateLimiter 返回每键 rps 令牌/秒、容量 burst 的限速器（SPEC §17.8）。rps、burst ≤ 0 时取默认值；now 为 nil 时用 time.Now。
func NewRateLimiter(rps, burst int, now func() time.Time) *RateLimiter {
	if rps <= 0 {
		rps = DefaultRatePerClientRPS
	}
	if burst <= 0 {
		burst = DefaultRateBurst
	}
	if now == nil {
		now = time.Now
	}
	return &RateLimiter{rate: float64(rps), burst: float64(burst), now: now, buckets: map[string]*bucket{}}
}

// Allow 为 key 取一个令牌。没有令牌时返回 false 与建议等待时间（RATE_LIMITED 的 details.retry_after_ms）。
func (l *RateLimiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.calls++
	if l.calls%1024 == 0 {
		l.sweep(now)
	}
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration(math.Ceil((1 - b.tokens) / l.rate * float64(time.Second)))
	return false, wait
}

// sweep 删掉已经回满的桶（与新建的桶等价），控制内存。调用方持有 l.mu。
func (l *RateLimiter) sweep(now time.Time) {
	full := time.Duration(l.burst / l.rate * float64(time.Second))
	for k, b := range l.buckets {
		if now.Sub(b.last) >= full {
			delete(l.buckets, k)
		}
	}
}

// RateLimited 构造 RATE_LIMITED（SPEC §6.8：details.retry_after_ms 给出建议等待时间）。
func RateLimited(retryAfter time.Duration) *protocol.Error {
	ms := retryAfter.Milliseconds()
	if retryAfter%time.Millisecond > 0 {
		ms++
	}
	return protocol.NewError(protocol.CodeRateLimited, "").WithDetail(protocol.DetailRetryAfterMS, ms)
}

// connLimiter 统计每个客户端的并发连接数（SPEC §17.8：最多 MaxConnsPerClient 个）。
type connLimiter struct {
	mu     sync.Mutex
	max    int
	counts map[string]int
}

func newConnLimiter(max int) *connLimiter {
	return &connLimiter{max: max, counts: map[string]int{}}
}

func (c *connLimiter) acquire(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counts[key] >= c.max {
		return false
	}
	c.counts[key]++
	return true
}

func (c *connLimiter) release(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counts[key] <= 1 {
		delete(c.counts, key)
		return
	}
	c.counts[key]--
}

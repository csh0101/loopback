package rpc

import (
	"testing"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 令牌桶（SPEC §17.8 rate.per_client_rps、rate.burst）。
func TestRateLimiter_BurstAndRefill(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	l := NewRateLimiter(10, 3, func() time.Time { return now })
	for i := 0; i < 3; i++ {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("burst token %d refused", i)
		}
	}
	ok, wait := l.Allow("a")
	if ok || wait != 100*time.Millisecond {
		t.Fatalf("4th: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatalf("keys are independent")
	}
	now = now.Add(100 * time.Millisecond)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatalf("refill after 100ms")
	}
	now = now.Add(time.Hour)
	for i := 0; i < 3; i++ {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("refill capped at burst: token %d refused", i)
		}
	}
	if ok, _ := l.Allow("a"); ok {
		t.Fatalf("refill exceeded burst")
	}
	// 默认值（§14.1）。
	d := NewRateLimiter(0, 0, func() time.Time { return now })
	for i := 0; i < DefaultRateBurst; i++ {
		if ok, _ := d.Allow("x"); !ok {
			t.Fatalf("default burst %d", i)
		}
	}
	if ok, w := d.Allow("x"); ok || w != time.Second/DefaultRatePerClientRPS {
		t.Fatalf("default rate: ok=%v wait=%v", ok, w)
	}
	// 清理回满的桶后行为不变。
	for i := 0; i < 2048; i++ {
		l.Allow("k")
	}
	if len(l.buckets) > 3 {
		t.Fatalf("sweep kept %d buckets", len(l.buckets))
	}
}

func TestRateLimited_Details(t *testing.T) {
	e := RateLimited(1500 * time.Microsecond)
	if e.Code != protocol.CodeRateLimited || !e.Retryable || e.Details[protocol.DetailRetryAfterMS] != int64(1) {
		t.Fatalf("%+v", e)
	}
}

func TestLimitKey(t *testing.T) {
	c := &store.Client{ID: "cli_1"}
	if LimitKey(core.Principal{Role: protocol.RoleAgent, Client: c}, 9) != "client:cli_1" ||
		LimitKey(core.Principal{Role: protocol.RolePending, Client: c}, 9) != "client:cli_1" ||
		LimitKey(core.Principal{Role: protocol.RoleUI}, 9) != "ui" ||
		LimitKey(core.Principal{Role: protocol.RoleAnonymous}, 9) != "anon:9" {
		t.Fatal("LimitKey")
	}
	cl := newConnLimiter(2)
	if !cl.acquire("a") || !cl.acquire("a") || cl.acquire("a") {
		t.Fatal("conn limit")
	}
	cl.release("a")
	if !cl.acquire("a") {
		t.Fatal("release")
	}
}

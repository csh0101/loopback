package feishu

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/csh0101/loopback/server/internal/core"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

type feishuPairing struct {
	code      string
	expiresAt time.Time
	failures  int
}

// PairingCode keeps the one-time code in memory and only publishes its active flag.
func (a *Adapter) PairingCode(ctx context.Context) (*protocol.CodeResult, error) {
	a.pairingMu.Lock()
	defer a.pairingMu.Unlock()
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return nil, protocol.NewError(protocol.CodeInternal, "无法创建配对码")
	}
	next := feishuPairing{code: fmt.Sprintf("%06d", n.Int64()), expiresAt: a.opts.Core.Clock.Now().Add(PairingCodeTTL)}
	commit, err := a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		if paused, _ := src.Config["paused"].(bool); paused {
			return protocol.NewError(protocol.CodeSourcePaused, "飞书同步已暂停")
		}
		if configured, _ := src.Config["secret_set"].(bool); !configured {
			return protocol.NewError(protocol.CodeSourceUnavailable, "请先配置飞书")
		}
		src.Config["pairing_active"] = true
		if err := feishuRememberPairingWindow(src, next.expiresAt.Add(-PairingCodeTTL), next.expiresAt); err != nil {
			return err
		}
		delete(src.Config, "pending_owner_open_id")
		delete(src.Config, "pending_owner_label")
		return tx.UpsertSource(src)
	})
	if err != nil {
		return nil, err
	}
	a.pairing = next
	if a.pairingTimer != nil {
		a.pairingTimer.Stop()
	}
	a.pairingTimer = time.AfterFunc(PairingCodeTTL, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		a.feishuResetExpiredPairing(ctx)
	})
	return &protocol.CodeResult{Code: next.code, ExpiresAt: protocol.NewTime(next.expiresAt),
		MutationResult: protocol.MutationResult{Cursor: commit.Cursor}}, nil
}

func (a *Adapter) feishuResetExpiredPairing(ctx context.Context) {
	a.pairingMu.Lock()
	defer a.pairingMu.Unlock()
	if a.pairing.code != "" && a.opts.Core.Clock.Now().Before(a.pairing.expiresAt) {
		return
	}
	a.pairing = feishuPairing{}
	src, err := a.feishuReadSource(ctx)
	if err != nil || src.Config["pairing_active"] != true {
		return
	}
	_, _ = a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		src.Config["pairing_active"] = false
		return tx.UpsertSource(src)
	})
}

func (a *Adapter) feishuTryPairing(ctx context.Context, session *feishuSession, m sources.InboundMessage) (bool, error) {
	if m.SenderType != sources.SenderUser || m.MessageSenderID == "" || m.Trigger == sources.TriggerReaction {
		return false, nil
	}
	a.pairingMu.Lock()
	defer a.pairingMu.Unlock()
	src, err := a.feishuReadSource(ctx)
	if err != nil {
		return true, err
	}
	if slices.Contains(feishuPairingRefs(src), m.RefKey) {
		return true, nil
	}
	next := a.pairing
	now := a.opts.Core.Clock.Now()
	if next.code == "" {
		// A queued DM may arrive after the expiration timer or a daemon
		// restart. Preserve only the time window so late codes are discarded
		// without retaining the code or permitting a late binding.
		return feishuPairingWindow(src, m.At), nil
	}
	if !now.Before(next.expiresAt) {
		_, err = a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
			row, err := tx.Source(src.ID)
			if err != nil {
				return err
			}
			row.Config["pairing_active"] = false
			return tx.UpsertSource(row)
		})
		if err == nil {
			a.pairing = feishuPairing{}
		}
		return true, err
	}
	if m.At.Before(next.expiresAt.Add(-PairingCodeTTL)) {
		return feishuPairingWindow(src, m.At), nil
	}
	matched := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(m.Text)), []byte(next.code)) == 1
	label := m.MessageSenderLabel
	if matched && label == "" {
		label = session.feishuSenderName(ctx, m.MessageSenderID, m.SenderType)
	}
	label = core.NormalizeTruncate(label, 60, false)
	if matched {
		next = feishuPairing{}
	} else {
		next.failures++
		if next.failures >= PairingMaxFailures {
			next = feishuPairing{}
		}
	}
	_, err = a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
		row, err := tx.Source(src.ID)
		if err != nil {
			return err
		}
		if paused, _ := row.Config["paused"].(bool); paused {
			return protocol.NewError(protocol.CodeSourcePaused, "飞书同步已暂停")
		}
		refs := append(feishuPairingRefs(row), m.RefKey)
		if len(refs) > 64 {
			refs = refs[len(refs)-64:]
		}
		row.Config["pairing_event_ids"] = refs
		row.Config["pairing_active"] = next.code != ""
		if matched {
			owner, _ := row.Config["owner_open_id"].(string)
			if owner == "" || owner == m.MessageSenderID {
				row.Config["owner_open_id"], row.Config["owner_label"] = m.MessageSenderID, label
				if err := tx.AppendEventLog(now, "已绑定飞书账号："+label); err != nil {
					return err
				}
			} else {
				row.Config["pending_owner_open_id"], row.Config["pending_owner_label"] = m.MessageSenderID, label
			}
		}
		row.LastEventAt = &now
		return tx.UpsertSource(row)
	})
	if err == nil {
		a.pairing = next
		a.feishuSetLastEvent(now)
	}
	return true, err
}

type feishuPairWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

func feishuPairingWindows(src *store.Source) []feishuPairWindow {
	encoded, _ := src.Config["pairing_windows"].(string)
	var windows []feishuPairWindow
	_ = json.Unmarshal([]byte(encoded), &windows)
	return windows
}

func feishuRememberPairingWindow(src *store.Source, start, end time.Time) error {
	windows := feishuPairingWindows(src)
	if n := len(windows); n > 0 && !start.After(windows[n-1].End) {
		windows[n-1].End = end
	} else {
		windows = append(windows, feishuPairWindow{Start: start, End: end})
	}
	if len(windows) > 64 {
		windows = windows[len(windows)-64:]
	}
	encoded, err := json.Marshal(windows)
	if err != nil {
		return err
	}
	src.Config["pairing_windows"] = string(encoded)
	return nil
}

func feishuPairingWindow(src *store.Source, at time.Time) bool {
	return slices.ContainsFunc(feishuPairingWindows(src), func(window feishuPairWindow) bool {
		return !at.Before(window.Start) && at.Before(window.End)
	})
}

func feishuPairingRefs(src *store.Source) []string {
	values, _ := src.Config["pairing_event_ids"].([]any)
	refs := make([]string, 0, len(values))
	for _, value := range values {
		if id, ok := value.(string); ok {
			refs = append(refs, id)
		}
	}
	return refs
}

func (a *Adapter) ConfirmOwner(ctx context.Context, in *protocol.FeishuConfirmOwnerParams) error {
	_, err := a.ConfirmOwnerResult(ctx, in)
	return err
}

// ConfirmOwnerResult returns the cursor of the owner confirmation commit.
func (a *Adapter) ConfirmOwnerResult(ctx context.Context, in *protocol.FeishuConfirmOwnerParams) (*protocol.MutationResult, error) {
	if in.OpenID == "" {
		return nil, protocol.BadRequest("open_id", "缺少待绑定的飞书账号")
	}
	if in.Accept == nil {
		return nil, protocol.BadRequest("accept", "请选择是否同意更换账号")
	}
	return a.feishuOwnerWrite(ctx, protocol.MethodFeishuConfirmOwner, in, func(tx store.WriteTx, src *store.Source) error {
		if pending, _ := src.Config["pending_owner_open_id"].(string); pending != in.OpenID {
			return protocol.BadRequest("open_id", "飞书账号绑定请求已失效")
		}
		if *in.Accept {
			label, _ := src.Config["pending_owner_label"].(string)
			src.Config["owner_open_id"], src.Config["owner_label"] = in.OpenID, label
			if err := tx.AppendEventLog(a.opts.Core.Clock.Now(), "已绑定飞书账号："+label); err != nil {
				return err
			}
		}
		delete(src.Config, "pending_owner_open_id")
		delete(src.Config, "pending_owner_label")
		return nil
	})
}

func (a *Adapter) Unbind(ctx context.Context) error {
	_, err := a.UnbindResult(ctx, &protocol.MutationParams{})
	return err
}

// UnbindResult returns the cursor of the owner removal commit.
func (a *Adapter) UnbindResult(ctx context.Context, in *protocol.MutationParams) (*protocol.MutationResult, error) {
	return a.feishuOwnerWrite(ctx, protocol.MethodFeishuUnbind, in, func(_ store.WriteTx, src *store.Source) error {
		for _, key := range []string{"owner_open_id", "owner_label", "pending_owner_open_id", "pending_owner_label"} {
			delete(src.Config, key)
		}
		src.Config["pairing_active"] = false
		return nil
	})
}

func (a *Adapter) feishuOwnerWrite(ctx context.Context, method protocol.Method, params feishuMutationParams, apply func(store.WriteTx, *store.Source) error) (*protocol.MutationResult, error) {
	a.pairingMu.Lock()
	defer a.pairingMu.Unlock()
	clear := false
	result, applied, err := a.feishuMutate(ctx, method, params, func(tx store.WriteTx) error {
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		if err = apply(tx, src); err != nil {
			return err
		}
		clear = src.Config["pairing_active"] != true
		return tx.UpsertSource(src)
	})
	if err != nil {
		return nil, err
	}
	if applied && clear {
		a.pairing = feishuPairing{}
	}
	return result, nil
}

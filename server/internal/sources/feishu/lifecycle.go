package feishu

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/csh0101/loopback/server/internal/platform"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/sources"
	"github.com/csh0101/loopback/server/internal/store"
)

const (
	feishuNoSecret       = "无法读取本机保存的密钥"
	feishuBadSecret      = "App ID 或 App Secret 不正确"
	feishuOffline        = "飞书连接已断开，正在重连"
	feishuOfflineWarning = "飞书连接已断开超过 2 分钟，正在重连"
)

// 卡片「所属企业」用的 config 键（AM-037）。tenant_name 是企业名；读不到时保留旧名并记原因：
// permission_missing 表示应用缺少 tenant:tenant:readonly 权限（99991672 / 403），unavailable 表示其他失败。
const (
	feishuConfigTenantName        = "tenant_name"
	feishuConfigTenantStatus      = "tenant_name_status"
	feishuTenantPermissionMissing = "permission_missing"
	feishuTenantUnavailable       = "unavailable"
	feishuTenantPermissionLog     = "飞书企业名称未显示：应用缺少「获取企业基本信息」权限，或新增权限的版本尚未发布（tenant:tenant:readonly）"
)

// Start binds the adapter to the daemon lifecycle and starts its connection loop.
func (a *Adapter) Start(ctx context.Context) error {
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	if a.done != nil {
		return nil
	}
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	a.cancel, a.done = cancel, done
	go func() {
		defer close(done)
		a.feishuLoop(run)
	}()
	return nil
}

func (a *Adapter) Stop() error {
	a.lifecycle.Lock()
	cancel, done := a.cancel, a.done
	a.lifecycle.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	<-done
	a.lifecycle.Lock()
	if a.done == done {
		a.cancel, a.done = nil, nil
	}
	a.lifecycle.Unlock()
	a.pairingMu.Lock()
	if a.pairingTimer != nil {
		a.pairingTimer.Stop()
	}
	a.pairingMu.Unlock()
	return nil
}

func (a *Adapter) Status() sources.Status {
	a.mu.RLock()
	defer a.mu.RUnlock()
	status := a.status
	if status.LastEventAt != nil {
		at := *status.LastEventAt
		status.LastEventAt = &at
	}
	return status
}

func (a *Adapter) feishuReadSource(ctx context.Context) (*store.Source, error) {
	var src *store.Source
	err := a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		src, err = tx.Source(protocol.SourceIDFeishu)
		return err
	})
	return src, err
}

func (a *Adapter) feishuStoreStatus(ctx context.Context, status protocol.SourceStatus, message, bot string, session *feishuSession) error {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		if bot != "" && src.Config["bot_name"] != bot {
			src.Config["bot_name"] = bot
			if err = tx.UpsertSource(src); err != nil {
				return err
			}
		}
		return a.opts.Core.Sources.SetStatus(ctx, tx, src.ID, status, message)
	})
	if err == nil {
		a.mu.Lock()
		if ctx.Err() == nil {
			a.status.Status, a.status.Message = status, message
			a.session = session
		}
		a.mu.Unlock()
	}
	return err
}

// feishuStoreTenant 把企业名称写进 src_feishu 的 config（AM-037）。读到名称时记下并清除失败状态；
// 读不到时保留之前的名称，只记原因；从其他状态首次变为「缺少权限」时记一条活动记录，之后不重复，
// 直到某次读取成功清掉这个状态。
func (a *Adapter) feishuStoreTenant(ctx context.Context, tenant string, tenantErr error) error {
	status := ""
	switch {
	case tenantErr == nil && tenant != "":
	case tenantErr == nil || !feishuTenantDenied(tenantErr):
		status = feishuTenantUnavailable
	default:
		status = feishuTenantPermissionMissing
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := a.opts.Core.Write(ctx, func(tx store.WriteTx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		if src.Config == nil {
			src.Config = protocol.Object{}
		}
		previous, _ := src.Config[feishuConfigTenantStatus].(string)
		changed := false
		if tenant != "" && src.Config[feishuConfigTenantName] != tenant {
			src.Config[feishuConfigTenantName] = tenant
			changed = true
		}
		if status == "" {
			if _, ok := src.Config[feishuConfigTenantStatus]; ok {
				delete(src.Config, feishuConfigTenantStatus)
				changed = true
			}
		} else if previous != status {
			src.Config[feishuConfigTenantStatus] = status
			changed = true
		}
		if !changed {
			return nil
		}
		if status == feishuTenantPermissionMissing && previous != feishuTenantPermissionMissing {
			if err := tx.AppendEventLog(a.opts.Core.Clock.Now(), feishuTenantPermissionLog); err != nil {
				return err
			}
		}
		return tx.UpsertSource(src)
	})
	return err
}

func (a *Adapter) feishuWake(status sources.Status) {
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	if a.reconnect != nil {
		a.reconnect()
	}
	a.mu.Lock()
	a.status = status
	a.session = nil
	a.mu.Unlock()
	select {
	case a.change <- struct{}{}:
	default:
	}
}

func (a *Adapter) feishuWait(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return false
		case <-a.change:
			return true
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-a.change:
	case <-timer.C:
	}
	return true
}

func (a *Adapter) feishuLoop(ctx context.Context) {
	backoff := ReconnectMin
	var disconnectedAt time.Time
	a.feishuResetExpiredPairing(ctx)
	defer func() {
		a.mu.Lock()
		a.session = nil
		if a.status.Status == protocol.SourceOK {
			a.status.Status = protocol.SourceDisconnected
			a.status.Message = feishuOffline
		}
		a.mu.Unlock()
	}()
	for ctx.Err() == nil {
		a.lifecycle.Lock()
		select {
		case <-a.change:
		default:
		}
		attempt, cancel := context.WithCancel(ctx)
		a.reconnect = cancel
		a.lifecycle.Unlock()

		src, err := a.feishuReadSource(attempt)
		if err != nil {
			cancel()
			if !a.feishuWait(ctx, ReconnectMin) {
				return
			}
			continue
		}
		a.mu.Lock()
		a.status.LastEventAt = src.LastEventAt
		a.mu.Unlock()
		appID, _ := src.Config["app_id"].(string)
		configured, _ := src.Config["secret_set"].(bool)
		paused, _ := src.Config["paused"].(bool)
		if paused || appID == "" || !configured {
			status := protocol.SourceUnconfigured
			if paused && configured {
				status = protocol.SourcePaused
			}
			err = a.feishuStoreStatus(attempt, status, "", "", nil)
			cancel()
			disconnectedAt = time.Time{}
			backoff = ReconnectMin
			delay := time.Duration(0)
			if err != nil {
				delay = ReconnectMin
			}
			if !a.feishuWait(ctx, delay) {
				return
			}
			continue
		}
		session, err := a.feishuCredentials(attempt, appID)
		if err != nil {
			err = a.feishuStoreStatus(attempt, protocol.SourceSecretUnavailable, feishuNoSecret, "", nil)
			cancel()
			delay := time.Duration(0)
			if err != nil {
				delay = ReconnectMin
			}
			if !a.feishuWait(ctx, delay) {
				return
			}
			continue
		}
		if disconnectedAt.IsZero() {
			disconnectedAt = a.opts.Core.Clock.Now()
			if src.Status == protocol.SourceDisconnected && !src.StatusSince.IsZero() {
				disconnectedAt = src.StatusSince
			}
		}
		ready, err := a.feishuConnect(attempt, session)
		if attempt.Err() != nil {
			cancel()
			backoff = ReconnectMin
			disconnectedAt = time.Time{}
			continue
		}
		if ready {
			backoff = ReconnectMin
			disconnectedAt = a.opts.Core.Clock.Now()
		}
		status, message, delay := protocol.SourceDisconnected, feishuOffline, backoff
		if feishuAuthError(err) || errors.Is(err, feishuSocketAuth) {
			status, message, delay = protocol.SourceAuthFailed, feishuBadSecret, AuthRetryInterval
		} else {
			if errors.Is(err, feishuBotUnavailable) {
				// 应用未开启机器人能力是配置问题：按退避继续重试，用户在开放平台开启后自动恢复；状态栏直接显示原因。
				message = feishuBotUnavailable.Error()
			} else if a.opts.Core.Clock.Now().Sub(disconnectedAt) >= DisconnectWarnAfter {
				message = feishuOfflineWarning
			}
			backoff = min(2*backoff, ReconnectMax)
		}
		_ = a.feishuStoreStatus(attempt, status, message, "", nil)
		if status == protocol.SourceDisconnected && message == feishuOffline {
			a.feishuWaitReconnect(attempt, delay, disconnectedAt)
		} else {
			a.feishuWait(attempt, delay)
		}
		cancel()
	}
}

// Report the prolonged outage during backoff even when the next dial is
// scheduled after the warning threshold.
func (a *Adapter) feishuWaitReconnect(ctx context.Context, delay time.Duration, since time.Time) {
	warnAfter := DisconnectWarnAfter - a.opts.Core.Clock.Now().Sub(since)
	if warnAfter <= 0 || warnAfter >= delay {
		a.feishuWait(ctx, delay)
		return
	}
	timer := time.NewTimer(warnAfter)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-a.change:
		return
	case <-timer.C:
	}
	_ = a.feishuStoreStatus(ctx, protocol.SourceDisconnected, feishuOfflineWarning, "", nil)
	a.feishuWait(ctx, delay-warnAfter)
}

func (a *Adapter) feishuCredentials(ctx context.Context, appID string) (*feishuSession, error) {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	if a.opts.Secrets == nil || ctx.Err() != nil {
		return nil, platform.ErrSecretUnavailable
	}
	secret, err := a.opts.Secrets.Get(ctx, SecretAccount)
	if err != nil || secret == "" {
		return nil, platform.ErrSecretUnavailable
	}
	return &feishuSession{adapter: a, appID: appID, secret: secret}, nil
}

func (a *Adapter) feishuConnect(ctx context.Context, session *feishuSession) (bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	bot, err := session.feishuBot(ctx)
	if err != nil {
		return false, err
	}
	// 企业名称只用于卡片显示（AM-037）：读取失败不影响连接，由 onReady 记进 config。
	tenant, tenantErr := session.feishuTenant(ctx)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	gate := make(chan struct{})
	var once sync.Once
	var ingress sync.Mutex
	recovered := false
	var recoveryErr error
	onReady := func() {
		once.Do(func() {
			defer close(gate)
			upper := a.opts.Core.Clock.Now()
			count, truncated, err := a.feishuBackfill(ctx, session, upper, bot)
			if err != nil {
				recoveryErr = err
				cancel()
				return
			}
			message := ""
			if count > 0 || truncated || a.Status().Status == protocol.SourceDisconnected || a.Status().Status == protocol.SourceAuthFailed {
				message = fmt.Sprintf("飞书连接器已恢复，已补齐 %d 条消息", count)
				if truncated {
					message += "，更早的消息未补齐"
				}
			}
			recoveryErr = a.feishuStoreStatus(ctx, protocol.SourceOK, message, bot, session)
			if recoveryErr == nil {
				recoveryErr = a.feishuStoreTenant(ctx, tenant, tenantErr)
			}
			if recoveryErr != nil {
				cancel()
				return
			}
			recovered = true
		})
	}
	handle := func(eventCtx context.Context, m feishuEvent) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-eventCtx.Done():
			return eventCtx.Err()
		case <-gate:
		}
		// The SDK dispatches frames concurrently. Serialize admission through
		// enrichment and commit so a later frame cannot jump over an unfinished
		// write and leave its watermark ahead of an error.
		ingress.Lock()
		defer ingress.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		err := a.feishuProtectLateEvent(ctx, m)
		if err == nil {
			err = a.feishuInbound(ctx, session, m, bot)
		}
		if err != nil {
			// SDK reports an opaque error. Cancel only after the failed write left the
			// message and its watermark unchanged.
			cancel()
			return errors.New("处理飞书消息失败")
		}
		return nil
	}
	if a.opts.Events != nil {
		onReady()
		if recoveryErr == nil {
			err = a.opts.Events.Run(ctx, func(m sources.InboundMessage) { _ = handle(ctx, feishuEvent{InboundMessage: m}) })
		}
	} else {
		err = session.feishuSocket(ctx, onReady, handle)
	}
	if recoveryErr != nil {
		err = recoveryErr
	}
	return recovered, err
}

func (a *Adapter) Test(ctx context.Context) (*protocol.FeishuTestResult, error) {
	start := time.Now()
	src, err := a.feishuReadSource(ctx)
	if err != nil {
		return nil, err
	}
	appID, _ := src.Config["app_id"].(string)
	if appID == "" {
		return &protocol.FeishuTestResult{Message: "请先配置飞书"}, nil
	}
	session, err := a.feishuCredentials(ctx, appID)
	if err != nil {
		return &protocol.FeishuTestResult{Message: feishuNoSecret}, nil
	}
	_, err = session.feishuBot(ctx)
	if err != nil {
		message := "无法读取机器人信息，请检查网络和机器人能力"
		switch {
		case feishuAuthError(err):
			message = feishuBadSecret
		case errors.Is(err, feishuBotUnavailable):
			message = feishuBotUnavailable.Error()
		}
		return &protocol.FeishuTestResult{Message: message}, nil
	}
	latency := time.Since(start).Milliseconds()
	return &protocol.FeishuTestResult{OK: true, LatencyMS: &latency, Message: fmt.Sprintf("连接正常 · 延迟 %d ms", latency)}, nil
}

func (a *Adapter) Configure(ctx context.Context, in *protocol.FeishuConfigureParams) error {
	_, err := a.ConfigureResult(ctx, in)
	return err
}

// ConfigureResult returns the cursor of the configuration commit.
func (a *Adapter) ConfigureResult(ctx context.Context, in *protocol.FeishuConfigureParams) (*protocol.MutationResult, error) {
	appID := strings.TrimSpace(in.AppID)
	if appID == "" || len(appID) > 128 {
		return nil, protocol.BadRequest("app_id", "请填写 App ID")
	}
	// 粘贴带来的首尾空白不应成为密钥的一部分：校验与保存都用去掉首尾空白后的值。
	var appSecret *string
	if in.AppSecret != nil {
		trimmed := strings.TrimSpace(*in.AppSecret)
		if trimmed == "" || len(trimmed) > 4096 || strings.ContainsAny(*in.AppSecret, "\r\n\x00") {
			return nil, protocol.BadRequest("app_secret", "App Secret 无效")
		}
		appSecret = &trimmed
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	// Check for replay before touching the credential store. The actual
	// commit still runs through Mutator to detect any request-key race.
	src, err := a.feishuReadSource(ctx)
	if err != nil {
		return nil, err
	}
	var replay bool
	if in.RequestID != "" {
		err = a.opts.Core.Store.Read(ctx, func(tx store.ReadTx) error {
			_, err := tx.Idempotency("ui", in.RequestID)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			replay = err == nil
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	secretSet, _ := src.Config["secret_set"].(bool)
	var saved bool
	var oldSecret string
	if !replay && appSecret != nil {
		if a.opts.Secrets == nil {
			return nil, protocol.NewError(protocol.CodeSourceUnavailable, feishuNoSecret)
		}
		if secretSet {
			oldSecret, _ = a.opts.Secrets.Get(ctx, SecretAccount)
		}
		if a.opts.Secrets.Set(ctx, SecretAccount, *appSecret) != nil {
			return nil, protocol.NewError(protocol.CodeSourceUnavailable, "无法保存飞书密钥")
		}
		saved = true
	}
	useFallback := false
	if saved {
		if fallback, ok := a.opts.Secrets.(interface{ UsesFallback(string) bool }); ok {
			useFallback = fallback.UsesFallback(SecretAccount)
		}
	}
	ret, err := a.feishuConfigWrite(context.WithoutCancel(ctx), protocol.MethodFeishuConfigure, in, func(tx store.WriteTx, src *store.Source) error {
		if replay {
			// An idempotency entry may expire between the initial check and this
			// transaction. Require a fresh call rather than publish unstaged state.
			return protocol.NewError(protocol.CodeSourceUnavailable, "请重新提交飞书配置")
		}
		if appSecret == nil && !secretSet {
			return protocol.BadRequest("app_secret", "请填写 App Secret")
		}
		if useFallback {
			if e := tx.AppendEventLog(a.opts.Core.Clock.Now(), "飞书密钥已保存到受限的本机文件"); e != nil {
				return e
			}
		}

		if src.Config["app_id"] != appID {
			delete(src.Config, "bot_name")
			delete(src.Config, feishuConfigTenantName)
			delete(src.Config, feishuConfigTenantStatus)
		}
		src.Config["app_id"], src.Config["secret_set"] = appID, true
		if e := tx.UpsertSource(src); e != nil {
			return e
		}
		if paused, _ := src.Config["paused"].(bool); paused {
			return nil
		}
		return a.opts.Core.Sources.SetStatus(ctx, tx, src.ID, protocol.SourceDisconnected, feishuOffline)
	})
	if err != nil && saved {
		recoverCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*platform.SecurityTimeout)
		defer cancel()
		if oldSecret != "" {
			_ = a.opts.Secrets.Set(recoverCtx, SecretAccount, oldSecret)
		} else {
			_ = a.opts.Secrets.Delete(recoverCtx, SecretAccount)
		}
	}
	return ret, err
}

func (a *Adapter) Pause(ctx context.Context, paused bool) error {
	_, err := a.PauseResult(ctx, &protocol.FeishuPauseParams{Paused: &paused})
	return err
}

// PauseResult returns the cursor of the pause commit.
func (a *Adapter) PauseResult(ctx context.Context, in *protocol.FeishuPauseParams) (*protocol.MutationResult, error) {
	if in.Paused == nil {
		return nil, protocol.BadRequest("paused", "缺少 paused")
	}
	paused := *in.Paused
	a.configMu.Lock()
	defer a.configMu.Unlock()
	return a.feishuConfigWrite(ctx, protocol.MethodFeishuPause, in, func(tx store.WriteTx, src *store.Source) error {
		src.Config["paused"] = paused
		if err := tx.UpsertSource(src); err != nil {
			return err
		}
		configured, _ := src.Config["secret_set"].(bool)
		status, message := protocol.SourceUnconfigured, ""
		if configured {
			if paused {
				status = protocol.SourcePaused
			} else {
				status, message = protocol.SourceDisconnected, feishuOffline
			}
		}
		return a.opts.Core.Sources.SetStatus(ctx, tx, src.ID, status, message)
	})
}

func (a *Adapter) feishuConfigWrite(ctx context.Context, method protocol.Method, params feishuMutationParams, apply func(store.WriteTx, *store.Source) error) (*protocol.MutationResult, error) {
	var status sources.Status
	result, applied, err := a.feishuMutate(ctx, method, params, func(tx store.WriteTx) error {
		src, err := tx.Source(protocol.SourceIDFeishu)
		if err != nil {
			return err
		}
		if src.Config == nil {
			src.Config = protocol.Object{}
		}
		if err = apply(tx, src); err != nil {
			return err
		}
		src, err = tx.Source(src.ID)
		if err != nil {
			return err
		}
		status = sources.Status{Status: src.Status, Message: src.StatusMessage, LastEventAt: src.LastEventAt}
		return nil
	})
	if err == nil && applied {
		a.feishuWake(status)
	}
	return result, err
}

package rpc

import (
	"context"
	"encoding/json"
	"time"

	"github.com/csh0101/loopback/server/internal/config"
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// 公共方法 hello、status（SPEC §6.5.5、§6.9、§15、AM-002 P00-02）。

func init() { RegisterCommon(Default) }

// RegisterCommon 把 hello、status 登记到 r（SPEC §6.5.5）。生产登记表在 init() 里登记；测试用的新登记表需要自行调用。
func RegisterCommon(r *Registry) {
	RegisterCall(r, protocol.MethodHello, handleHello, validateHello)
	RegisterCall(r, protocol.MethodStatus, handleStatus)
}

// HelloClientKinds 是 hello.client.kind 的取值（AM-002 P00-07）：只说明是哪种客户端，不决定身份。
var HelloClientKinds = []string{"app", "cli"}

func validateHello(_ *Env, p *protocol.HelloParams) error {
	for _, k := range HelloClientKinds {
		if p.Client.Kind == k {
			return nil
		}
	}
	return protocol.BadRequest("client.kind", "client.kind 应为 app 或 cli")
}

// handleHello 返回服务版本、实例与协议范围（SPEC §6.5.5、§6.9）。降级模式下 mode=degraded、accepting=false，
// instance_id 读不到时为 null（AM-002；线上的 null 由 helloWire 写出）。
func handleHello(ctx context.Context, env *Env, _ *protocol.HelloParams) (*protocol.HelloResult, error) {
	res := &protocol.HelloResult{
		Protocol: protocol.ProtocolRange{Min: protocol.ProtocolMin, Max: protocol.ProtocolMax},
		Service:  protocol.HelloService{Mode: protocol.ModeDegraded},
	}
	if env.Server != nil {
		res.ServerVersion = env.Server.ServerVersion
		res.InstanceID = env.Server.InstanceID
	}
	if env.Core != nil {
		accepting, err := readAccepting(ctx, env)
		if err != nil {
			return nil, err
		}
		res.Service = protocol.HelloService{Accepting: accepting, Mode: protocol.ModeNormal}
	}
	return res, nil
}

// helloWire 把空的 instance_id 写成 null（AM-002：降级模式下读不到实例时为 null，MUST NOT 以空串作为实例）。
// protocol.HelloResult.InstanceID 是 string，无法表达 null，见回报里的变更申请。
func helloWire(raw json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return raw
	}
	if id, ok := fields["instance_id"]; !ok || string(id) != `""` {
		return raw
	}
	fields["instance_id"] = json.RawMessage("null")
	out, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return out
}

// readAccepting 读取用户设置 service.accepting（§14.2，缺省为 true）。
func readAccepting(ctx context.Context, env *Env) (bool, error) {
	if env.Core == nil || env.Core.Store == nil {
		return false, nil
	}
	var settings protocol.Settings
	if err := env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		settings, err = tx.Settings()
		return err
	}); err != nil {
		return false, err
	}
	return settingBool(settings, protocol.SettingServiceAccepting), nil
}

func settingBool(s protocol.Settings, key string) bool {
	if v, ok := s[key].(bool); ok {
		return v
	}
	v, _ := config.DefaultSettings()[key].(bool)
	return v
}

// handleStatus 实现 status（SPEC §6.5.5、§15）：匿名调用只返回健康状态、模式、降级原因、版本、运行时长；
// 带 agent、source 或 ui 身份且服务正常时，另含是否接受新任务、socket、数据目录、各分组计数、智能体在线情况、来源状态。
func handleStatus(ctx context.Context, env *Env, _ *protocol.StatusParams) (*protocol.StatusResult, error) {
	res := &protocol.StatusResult{Healthy: env.Core != nil, Mode: protocol.ModeNormal}
	if env.Server != nil {
		res.ServerVersion = env.Server.ServerVersion
		if !env.Server.StartedAt.IsZero() {
			if up := time.Since(env.Server.StartedAt); up > 0 {
				res.UptimeS = int64(up / time.Second)
			}
		}
	}
	if env.Core == nil {
		res.Mode = protocol.ModeDegraded
		reason := "服务处于降级模式"
		if env.Server != nil && env.Server.DegradedReason != "" {
			reason = env.Server.DegradedReason
		}
		res.DegradedReason = &reason
		return res, nil
	}
	switch env.Principal.Role {
	case protocol.RoleAgent, protocol.RoleSource, protocol.RoleUI:
	default:
		return res, nil
	}
	if env.Core.Store == nil {
		return res, nil
	}
	var (
		settings protocol.Settings
		counts   protocol.Counts
		agents   []*store.Client
		sources  []*store.Source
	)
	err := env.Core.Store.Read(ctx, func(tx store.ReadTx) error {
		var err error
		if settings, err = tx.Settings(); err != nil {
			return err
		}
		if counts, err = tx.CountGroups(); err != nil {
			return err
		}
		if agents, err = tx.ListClients(store.ClientQuery{Kinds: []protocol.ClientKind{protocol.ClientAgent},
			States: []protocol.ClientState{protocol.ClientApproved}}); err != nil {
			return err
		}
		sources, err = tx.ListSources()
		return err
	})
	if err != nil {
		return nil, err
	}
	accepting := settingBool(settings, protocol.SettingServiceAccepting)
	socket, dataDir := env.Config.Paths.Socket, env.Config.Paths.DataDir
	res.Accepting, res.Socket, res.DataDir, res.Counts = &accepting, &socket, &dataDir, &counts
	agentList := protocol.List[protocol.StatusAgent]{}
	for _, a := range agents {
		online := env.Core.Presence != nil && env.Core.Presence.Online(a.ID)
		agentList = append(agentList, protocol.StatusAgent{Name: a.Name, Online: online})
	}
	sourceList := protocol.List[protocol.StatusSource]{}
	for _, src := range sources {
		if src.Status == protocol.SourceRemoved {
			continue
		}
		sourceList = append(sourceList, protocol.StatusSource{ID: src.ID, Status: src.Status})
	}
	res.Agents, res.Sources = &agentList, &sourceList
	return res, nil
}

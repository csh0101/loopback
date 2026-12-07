package core

import (
	"github.com/csh0101/loopback/server/internal/protocol"
	"github.com/csh0101/loopback/server/internal/store"
)

// ValidateResearchLaunchParams 是 research.launch 的第 5 级纯参数校验（AM-041）。
func ValidateResearchLaunchParams(in *protocol.ResearchLaunchParams) error {
	if in == nil {
		return protocol.BadRequest("candidate_id", "缺少参数")
	}
	if in.ExpectedVersion == nil || *in.ExpectedVersion < 1 {
		return protocol.BadRequest("expected_version", "缺少 expected_version")
	}
	if !researchCandidateIDPattern.MatchString(in.CandidateID) {
		return protocol.BadRequest("candidate_id", "候选编号不合法")
	}
	if _, err := checkText("question", in.Question, 1, 120, true); err != nil {
		return err
	}
	if _, err := checkText("decision", in.Decision, 1, 80, false); err != nil {
		return err
	}
	if in.Skill != protocol.ResearchSkillDeepMemo {
		return protocol.BadRequest("skill", "skill 不合法")
	}
	if in.AssignTo.Kind != protocol.AssignToAgent || in.AssignTo.ClientID == nil || *in.AssignTo.ClientID == "" {
		return protocol.BadRequest("assign_to", "执行 Agent 不合法")
	}
	return nil
}

// ValidateResearchIgnoreParams 是 research.ignore 的第 5 级纯参数校验（AM-041）。
func ValidateResearchIgnoreParams(in *protocol.ResearchIgnoreParams) error {
	if in == nil {
		return protocol.BadRequest("candidate_id", "缺少参数")
	}
	if in.ExpectedVersion == nil || *in.ExpectedVersion < 1 {
		return protocol.BadRequest("expected_version", "缺少 expected_version")
	}
	if !researchCandidateIDPattern.MatchString(in.CandidateID) {
		return protocol.BadRequest("candidate_id", "候选编号不合法")
	}
	return nil
}

// ResearchLaunchCandidateCheck 是 research.launch 在候选存在后的纯检查输入（AM-041）。
// 纯参数格式与幂等检查已在此之前完成；Agent 资格检查在之后执行。
type ResearchLaunchCandidateCheck struct {
	Exists                 bool
	State                  store.ResearchCandidateState
	ItemID                 protocol.Id
	Version                int64
	ExpectedVersion        int64
	FavoriteCount          int
	MaxSources             int
	AcknowledgeSourceLimit bool
}

// CheckResearchLaunchCandidate 固定 AM-041 / SPEC §8.6 的唯一优先级扩展：
// NOT_FOUND → 来源上限 BAD_REQUEST → INVALID_STATE → VERSION_CONFLICT。
// 它不证明候选或配置来自真实存储；W1 handler 负责提供已读取的数据。
func CheckResearchLaunchCandidate(in ResearchLaunchCandidateCheck) *protocol.Error {
	if !in.Exists {
		return errNotFound()
	}
	if in.FavoriteCount < 0 || in.MaxSources <= 0 {
		return protocol.NewError(protocol.CodeInternal, "invalid research source limits")
	}
	if in.FavoriteCount > in.MaxSources && !in.AcknowledgeSourceLimit {
		return protocol.BadRequest("acknowledge_source_limit", "来源超过本次研究上限").
			WithDetail(protocol.DetailReason, protocol.ResearchReasonSourceLimit)
	}
	if in.State != store.ResearchCandidateNew {
		e := protocol.NewError(protocol.CodeInvalidState, "").WithDetail(protocol.DetailState, string(in.State))
		if in.State == store.ResearchCandidateLaunched && in.ItemID != "" {
			e = e.WithDetail(protocol.DetailItemID, in.ItemID)
		}
		return e
	}
	if in.Version != in.ExpectedVersion {
		return protocol.NewError(protocol.CodeVersionConflict, "")
	}
	return nil
}

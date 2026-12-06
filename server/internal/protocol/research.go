package protocol

// Folo 研究流程的协议增量（docs/specs/folo-research-workflow/SPEC.md §4、§8；AM-041）。
// 本轮只冻结线上形状；research.* / folo.* 的 handler、候选存储和按连接过滤在 W1 接入。

import (
	"context"
	"errors"
	"slices"
	"time"
)

// CandidateStatus 是候选适配器的健康状态（AM-041）。与 sources.Status 保持同一类型身份。
type CandidateStatus struct {
	Status      SourceStatus
	Message     string
	LastEventAt *time.Time
}

// RawFavorite 是未规范化的收藏字段（AM-041）。
type RawFavorite struct {
	FoloRef     string
	Title       string
	AuthorLabel string
	URL         string
	PublishedAt *time.Time
	FavoritedAt *time.Time
}

// FetchResult 是一页原始收藏。
type FetchResult struct {
	Favorites  []RawFavorite
	NextCursor string
	HasMore    bool
}

// CandidateSource 是按游标拉取收藏的合同（AM-041）。
type CandidateSource interface {
	Start(ctx context.Context) error
	Stop() error
	Status() CandidateStatus
	Fetch(ctx context.Context, cursor string, limit int) (FetchResult, error)
}

// 候选适配器错误分类（AM-041）。
var (
	ErrCandidateAuthFailed        = errors.New("sources: candidate authentication failed")
	ErrCandidateSecretUnavailable = errors.New("sources: candidate secret unavailable")
	ErrCandidateInvalidResponse   = errors.New("sources: candidate invalid response")
)

// FeatureResearch 是研究能力的唯一协议标识。连接有效能力为
// hello.client.features ∩ hello.result.features；订阅连接再与 subscribe.features 求交（SPEC §8.5、§9.6）。
const FeatureResearch = "research"

// IntersectFeatures 计算连接或订阅的有效能力（AM-041）。任一输入缺省（nil）即视为未声明；
// 结果去重并保持 declared 的顺序。订阅再与 subscribe.features 调用一次，不能跨连接补齐。
func IntersectFeatures(declared, supported []string) []string {
	if declared == nil || supported == nil {
		return nil
	}
	out := make([]string, 0, len(declared))
	for _, feature := range declared {
		if slices.Contains(supported, feature) && !slices.Contains(out, feature) {
			out = append(out, feature)
		}
	}
	return out
}

// ResearchSchemaVersion 是 items.research_json 的当前结构版本（SPEC §4.3）。
const ResearchSchemaVersion = 1

// ResearchSkillDeepMemo 是 v1 唯一的研究 Skill 标识（SPEC §5.6、§8.3）。
const ResearchSkillDeepMemo = "deep-research-memo"

// SourceIDFolo 是内置 Folo 来源的固定 ID（SPEC §4.5）。
const SourceIDFolo = "src_folo"

// 研究方法名（SPEC §8.1）。research.list 只读；其余三个为 UI 幂等变更。
const (
	MethodResearchList   Method = "research.list"
	MethodResearchLaunch Method = "research.launch"
	MethodResearchIgnore Method = "research.ignore"
	MethodFoloPause      Method = "folo.pause"
)

// ResearchSourceView 是发起时冻结的一条 Folo 收藏来源（SPEC §4.2）。
// key 为 F1…Fn；url、author_label、published_at 是必填但可为 null 的字段。
type ResearchSourceView struct {
	Key         string  `json:"key"`
	Title       string  `json:"title"`
	URL         *string `json:"url"`
	AuthorLabel *string `json:"author_label"`
	PublishedAt *Time   `json:"published_at"`
	FavoritedAt Time    `json:"favorited_at"`
}

// ResearchCandidateSummary 是候选组摘要（SPEC §4.2）。摘要不带收藏成员。
type ResearchCandidateSummary struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Version        int64  `json:"version"`
	FavoriteCount  int    `json:"favorite_count"`
	DuplicateCount int    `json:"duplicate_count"`
	FirstSeenAt    Time   `json:"first_seen_at"`
	LastAddedAt    Time   `json:"last_added_at"`
}

// ResearchCandidateDetail 是单组详情（SPEC §4.2）。匿名嵌入使摘要字段在线上平铺。
// favorites 只投影发起时会冻结的最早来源；sources_omitted = favorite_count - len(favorites)。
type ResearchCandidateDetail struct {
	ResearchCandidateSummary
	Favorites      List[ResearchSourceView] `json:"favorites"`
	SourcesOmitted int                      `json:"sources_omitted"`
}

// ResearchBriefView 是 items.research_json 的线上投影（SPEC §4.3）。
type ResearchBriefView struct {
	SchemaVersion   int                      `json:"schema_version"`
	Question        string                   `json:"question"`
	Decision        string                   `json:"decision"`
	Skill           string                   `json:"skill"`
	ExternalSources bool                     `json:"external_sources"`
	CandidateID     string                   `json:"candidate_id"`
	Sources         List[ResearchSourceView] `json:"sources"`
	SourcesOmitted  int                      `json:"sources_omitted"`
}

// ResearchCandidatesSnapshot 是 research.list 摘要、snapshot.meta 可选字段和 research.changed 共用的形状。
// candidates 只含 state=new 的组，按 last_added_at 降序；total_count 是真实总数，裁剪不改变它。
type ResearchCandidatesSnapshot struct {
	Candidates List[ResearchCandidateSummary] `json:"candidates"`
	TotalCount int                            `json:"total_count"`
	Truncated  bool                           `json:"truncated"`
}

// ResearchListParams 通过 candidate_id 是否存在区分摘要与详情两种调用（SPEC §8.1）。
type ResearchListParams struct {
	CandidateID string `json:"candidate_id,omitempty"`
}

// ResearchListResult 是 research.list 的两种结果形态：摘要时只有 candidates，详情时只有 candidate。
// handler 必须按参数选择其一，不得同时填写；W1 的合同测试覆盖两种形态。
type ResearchListResult struct {
	Candidates *List[ResearchCandidateSummary] `json:"candidates,omitempty"`
	Candidate  *ResearchCandidateDetail        `json:"candidate,omitempty"`
	TotalCount int                             `json:"total_count"`
	Truncated  bool                            `json:"truncated"`
}

// ResearchLaunchParams 是显式发起研究的参数（SPEC §5.7）。
// expected_version 与 request_id 必填语义由 handler 校验；external_sources 缺省 true，
// acknowledge_source_limit 缺省 false；两个布尔字段保留“是否出现”的区别。
type ResearchLaunchParams struct {
	MutationParams
	CandidateID            string   `json:"candidate_id"`
	ExpectedVersion        *int64   `json:"expected_version" wire:"nonnull"`
	Question               string   `json:"question"`
	Decision               string   `json:"decision"`
	AssignTo               AssignTo `json:"assign_to"`
	Skill                  string   `json:"skill"`
	ExternalSources        *bool    `json:"external_sources,omitempty"`
	AcknowledgeSourceLimit *bool    `json:"acknowledge_source_limit,omitempty"`
}

// ResearchLaunchResult 是 research.launch 的结果（SPEC §5.7）。
type ResearchLaunchResult struct {
	ItemID Id `json:"item_id"`
	MutationResult
}

// ResearchIgnoreParams 是忽略候选的参数（SPEC §5.4、§5.7）。expected_version 与 launch 同样必填。
type ResearchIgnoreParams struct {
	MutationParams
	CandidateID     string `json:"candidate_id"`
	ExpectedVersion *int64 `json:"expected_version" wire:"nonnull"`
}

// FoloPauseParams 是暂停或恢复 Folo 同步的参数（SPEC §9.4）。只影响同步，不影响来源行或候选。
type FoloPauseParams struct {
	MutationParams
	Paused *bool `json:"paused" wire:"nonnull"`
}

// SubscribeParams 是 subscribe 的可选能力声明（SPEC §8.1）。缺省或空数组都表示未声明；
// 它只限定本订阅，不替代同一条连接此前的 hello.client.features。
type SubscribeParams struct {
	Features List[string] `json:"features,omitempty"`
}

// ResearchChangedData 是 research.changed 的 data（SPEC §8.1）。它只带摘要，整表替换；
// 不新增 snapshot.research，快照事件仍是四步。
type ResearchChangedData struct {
	ResearchCandidatesSnapshot
}

// 时间线研究增量键（SPEC §4.6、§7.7、§10.4）。artifacts 的线上形状为 [{id, sha256}]。
const (
	TimelineDataCandidateID    = "candidate_id"
	TimelineDataFavorites      = "favorites"
	TimelineDataDuplicates     = "duplicates"
	TimelineDataSourcesUsed    = "sources_used"
	TimelineDataSourcesOmitted = "sources_omitted"
	TimelineDataArtifacts      = "artifacts"
)

// 研究错误 details.reason 的闭集（SPEC §7.3、§8.6）。不新增错误码。
const (
	ResearchReasonSourceLimit                = "source_limit"
	ResearchReasonUnverifiedLineMissing      = "unverified_line_missing"
	ArtifactReasonMemoMissing                = "memo_missing"
	ArtifactReasonMemoMultiple               = "memo_multiple"
	ArtifactReasonCitationsMissing           = "citations_missing"
	ArtifactReasonCitationsUnreadable        = "citations_unreadable"
	ArtifactReasonCitationsTooLarge          = "citations_too_large"
	ArtifactReasonCitationsInvalidJSON       = "citations_invalid_json"
	ArtifactReasonCitationsSchema            = "citations_schema"
	ArtifactReasonCitationsItemMismatch      = "citations_item_mismatch"
	ArtifactReasonCitationsRoundMismatch     = "citations_round_mismatch"
	ArtifactReasonCitationsBadEntry          = "citations_bad_entry"
	ArtifactReasonCitationsKeyDuplicate      = "citations_key_duplicate"
	ArtifactReasonCitationsUnknownFKey       = "citations_unknown_f_key"
	ArtifactReasonCitationsExternalForbidden = "citations_external_forbidden"
)

// 研究错误 details 的其他键。
const (
	DetailItemID     = "item_id"
	DetailArtifactID = "artifact_id"
)

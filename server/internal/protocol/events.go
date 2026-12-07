package protocol

// EventName 是订阅事件名（SPEC §6.6）。
type EventName string

// 快照事件（SPEC §6.6 第 1–4 步）。快照事件信封的 seq 等于快照的 rev。
const (
	EventSnapshotBegin EventName = "snapshot.begin"
	EventSnapshotItems EventName = "snapshot.items"
	EventSnapshotMeta  EventName = "snapshot.meta"
	EventSnapshotEnd   EventName = "snapshot.end"
)

// 增量事件（SPEC §6.6 表格）。seq 等于产生它的事务的 event_cursor（§6.7）。
const (
	EventItemUpserted    EventName = "item.upserted"
	EventItemRemoved     EventName = "item.removed"
	EventClientUpserted  EventName = "client.upserted"
	EventClientRemoved   EventName = "client.removed"
	EventSourceUpserted  EventName = "source.upserted"
	EventRoutesChanged   EventName = "routes.changed"
	EventServiceChanged  EventName = "service.changed"
	EventSettingsChanged EventName = "settings.changed"
	EventLogAppended     EventName = "log.appended"
	EventCountsChanged   EventName = "counts.changed"
	EventNotify          EventName = "notify"
	EventResearchChanged EventName = "research.changed"
)

// 快照分片上限（SPEC §6.6 第 2 步）。
const (
	SnapshotMaxItemsPerChunk = 200
	SnapshotMaxChunkBytes    = 512 * 1024
	SnapshotRecentClosed     = 50
	SnapshotRecentLog        = 100
)

// SnapshotBeginData 是 snapshot.begin 的 data（SPEC §6.6）。
type SnapshotBeginData struct {
	Rev    int64  `json:"rev"`
	Counts Counts `json:"counts"`
}

// SnapshotItemsData 是 snapshot.items 的 data（SPEC §6.6）。
type SnapshotItemsData struct {
	Items List[ItemView] `json:"items"`
}

// SnapshotMetaData 是 snapshot.meta 的 data（SPEC §6.6）。
type SnapshotMetaData struct {
	Clients            List[ClientView]            `json:"clients"`
	Sources            List[SourceView]            `json:"sources"`
	Routes             List[Route]                 `json:"routes"`
	Settings           Settings                    `json:"settings"`
	Service            ServiceView                 `json:"service"`
	Log                List[LogLine]               `json:"log"`
	ResearchCandidates *ResearchCandidatesSnapshot `json:"research_candidates,omitempty"`
}

// SnapshotEndData 是 snapshot.end 的 data（SPEC §6.6）。
type SnapshotEndData struct {
	Rev int64 `json:"rev"`
}

// ItemUpsertedData 是 item.upserted 的 data（SPEC §6.6）。
type ItemUpsertedData struct {
	Item ItemView `json:"item"`
}

// ItemRemovedData 是 item.removed 的 data（SPEC §6.6）。
type ItemRemovedData struct {
	ItemID Id `json:"item_id"`
}

// ClientUpsertedData 是 client.upserted 的 data（SPEC §6.6）。
type ClientUpsertedData struct {
	Client ClientView `json:"client"`
}

// ClientRemovedData 是 client.removed 的 data（SPEC §6.6）。
type ClientRemovedData struct {
	ClientID string `json:"client_id"`
}

// SourceUpsertedData 是 source.upserted 的 data（SPEC §6.6）。
type SourceUpsertedData struct {
	Source SourceView `json:"source"`
}

// RoutesChangedData 是 routes.changed 的 data（SPEC §6.6）。
type RoutesChangedData struct {
	Routes List[Route] `json:"routes"`
}

// ServiceChangedData 是 service.changed 的 data（SPEC §6.6）。
type ServiceChangedData struct {
	Service ServiceView `json:"service"`
}

// SettingsChangedData 是 settings.changed 的 data（SPEC §6.6）。
type SettingsChangedData struct {
	Settings Settings `json:"settings"`
}

// LogAppendedData 是 log.appended 的 data（SPEC §6.6）。
type LogAppendedData struct {
	Line LogLine `json:"line"`
}

// CountsChangedData 是 counts.changed 的 data（SPEC §6.6）。
type CountsChangedData struct {
	Counts Counts `json:"counts"`
}

// NotifyData 是 notify 的 data（SPEC §6.6）。
type NotifyData struct {
	Notify Notify `json:"notify"`
}

// EventData 把事件名映射到其 data 类型的构造函数（SPEC §6.6）。返回值是指针。
var EventData = map[EventName]func() any{
	EventSnapshotBegin:   func() any { return new(SnapshotBeginData) },
	EventSnapshotItems:   func() any { return new(SnapshotItemsData) },
	EventSnapshotMeta:    func() any { return new(SnapshotMetaData) },
	EventSnapshotEnd:     func() any { return new(SnapshotEndData) },
	EventItemUpserted:    func() any { return new(ItemUpsertedData) },
	EventItemRemoved:     func() any { return new(ItemRemovedData) },
	EventClientUpserted:  func() any { return new(ClientUpsertedData) },
	EventClientRemoved:   func() any { return new(ClientRemovedData) },
	EventSourceUpserted:  func() any { return new(SourceUpsertedData) },
	EventRoutesChanged:   func() any { return new(RoutesChangedData) },
	EventServiceChanged:  func() any { return new(ServiceChangedData) },
	EventSettingsChanged: func() any { return new(SettingsChangedData) },
	EventLogAppended:     func() any { return new(LogAppendedData) },
	EventCountsChanged:   func() any { return new(CountsChangedData) },
	EventNotify:          func() any { return new(NotifyData) },
	EventResearchChanged: func() any { return new(ResearchChangedData) },
}

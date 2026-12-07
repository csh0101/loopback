// Code shape mirrors server/internal/protocol (Go, source of truth). Keep in sync with the goldens
// under server/testdata/protocol; GoldenTests fails on any drift.

import Foundation

/// SPEC §6.5 method names (all 64, including AM-041 research methods).
public enum MethodName: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case hello = "hello"
    case status = "status"
    case clientsRegister = "clients.register"
    case clientsWaitApproval = "clients.wait_approval"
    case tasksList = "tasks.list"
    case tasksClaim = "tasks.claim"
    case tasksWait = "tasks.wait"
    case tasksGet = "tasks.get"
    case tasksPlan = "tasks.plan"
    case tasksProgress = "tasks.progress"
    case tasksUpdate = "tasks.update"
    case tasksAsk = "tasks.ask"
    case tasksSubmit = "tasks.submit"
    case tasksRelease = "tasks.release"
    case tasksTrack = "tasks.track"
    case agentsHeartbeat = "agents.heartbeat"
    case artifactsBegin = "artifacts.begin"
    case artifactsChunk = "artifacts.chunk"
    case artifactsCommit = "artifacts.commit"
    case itemsPush = "items.push"
    case sourcesReport = "sources.report"
    case subscribe = "subscribe"
    case notifyAck = "notify.ack"
    case itemsGet = "items.get"
    case itemsArchive = "items.archive"
    case itemsCreate = "items.create"
    case itemsAssign = "items.assign"
    case itemsTakeOver = "items.take_over"
    case itemsRelease = "items.release"
    case itemsAccept = "items.accept"
    case itemsDismiss = "items.dismiss"
    case itemsWake = "items.wake"
    case itemsReopen = "items.reopen"
    case itemsAnswer = "items.answer"
    case itemsReject = "items.reject"
    case itemsSnooze = "items.snooze"
    case itemsUndo = "items.undo"
    case itemsReplySource = "items.reply_source"
    case itemsArtifactPath = "items.artifact_path"
    case clientsApprove = "clients.approve"
    case clientsReject = "clients.reject"
    case clientsRemove = "clients.remove"
    case clientsReissue = "clients.reissue"
    case routesAdd = "routes.add"
    case routesRemove = "routes.remove"
    case serviceSetAccepting = "service.set_accepting"
    case settingsGet = "settings.get"
    case settingsPatch = "settings.patch"
    case feishuConfigure = "feishu.configure"
    case feishuTest = "feishu.test"
    case feishuPause = "feishu.pause"
    case feishuPairingCode = "feishu.pairing_code"
    case feishuConfirmOwner = "feishu.confirm_owner"
    case feishuUnbind = "feishu.unbind"
    case sourcesPause = "sources.pause"
    case sourcesRemove = "sources.remove"
    case dataExport = "data.export"
    case dataClear = "data.clear"
    case debugTestItem = "debug.test_item"
    case logTail = "log.tail"
    case researchList = "research.list"
    case researchLaunch = "research.launch"
    case researchIgnore = "research.ignore"
    case foloPause = "folo.pause"
}

extension MethodName {
    /// Mutation methods run in a single write transaction; their results carry `cursor` (SPEC §6.2, §6.7).
    public var isMutation: Bool { Self.mutations.contains(self) }
    /// Idempotent methods accept `request_id` (SPEC §5.6; clients.register is the exception, §6.3).
    public var isIdempotent: Bool { Self.idempotent.contains(self) }
    /// Methods that may hold the connection for a long time (SPEC §6.1; tasks.claim only with wait_s > 0).
    public var isBlocking: Bool { Self.blocking.contains(self) }
    /// The typed descriptor (params/result types) of this method.
    public var spec: any MethodSpec.Type { RPC.specs[self]! }

    private static let mutations: Set<MethodName> = [.clientsRegister, .tasksClaim, .tasksPlan, .tasksProgress, .tasksUpdate, .tasksAsk, .tasksSubmit, .tasksRelease, .tasksTrack, .artifactsBegin, .artifactsChunk, .artifactsCommit, .itemsPush, .sourcesReport, .notifyAck, .itemsCreate, .itemsAssign, .itemsTakeOver, .itemsRelease, .itemsAccept, .itemsDismiss, .itemsWake, .itemsReopen, .itemsAnswer, .itemsReject, .itemsSnooze, .itemsUndo, .itemsReplySource, .clientsApprove, .clientsReject, .clientsRemove, .clientsReissue, .routesAdd, .routesRemove, .serviceSetAccepting, .settingsPatch, .feishuConfigure, .feishuPause, .feishuPairingCode, .feishuConfirmOwner, .feishuUnbind, .sourcesPause, .sourcesRemove, .dataClear, .researchLaunch, .researchIgnore, .foloPause]
    private static let idempotent: Set<MethodName> = [.tasksClaim, .tasksPlan, .tasksProgress, .tasksUpdate, .tasksAsk, .tasksSubmit, .tasksRelease, .tasksTrack, .artifactsBegin, .artifactsChunk, .artifactsCommit, .itemsPush, .sourcesReport, .notifyAck, .itemsCreate, .itemsAssign, .itemsTakeOver, .itemsRelease, .itemsAccept, .itemsDismiss, .itemsWake, .itemsReopen, .itemsAnswer, .itemsReject, .itemsSnooze, .itemsUndo, .clientsApprove, .clientsReject, .clientsRemove, .clientsReissue, .routesAdd, .routesRemove, .serviceSetAccepting, .settingsPatch, .feishuConfigure, .feishuPause, .feishuPairingCode, .feishuConfirmOwner, .feishuUnbind, .sourcesPause, .sourcesRemove, .dataClear, .researchLaunch, .researchIgnore, .foloPause]
    // items.reply_source carries request_id, but its idempotency is the Outbound record (§9.7), not the §5.6 cache.
    private static let blocking: Set<MethodName> = [.clientsWaitApproval, .tasksClaim, .tasksWait, .subscribe]
}

/// SPEC §6.5 typed method descriptor: binds a method name to its params and result types.
public protocol MethodSpec: Sendable {
    associatedtype Params: Codable & Sendable & Equatable
    associatedtype Result: Codable & Sendable & Equatable
    static var method: MethodName { get }
}

/// SPEC §6.5 typed descriptors for every method, e.g. `RPC.TasksClaim.Params`.
public enum RPC {
    /// SPEC §6.5 `hello`
    public enum Hello: MethodSpec {
        public typealias Params = HelloParams
        public typealias Result = HelloResult
        public static let method = MethodName.hello
    }
    /// SPEC §6.5 `status`
    public enum Status: MethodSpec {
        public typealias Params = EmptyParams
        public typealias Result = StatusResult
        public static let method = MethodName.status
    }
    /// SPEC §6.5 `clients.register`
    public enum ClientsRegister: MethodSpec {
        public typealias Params = ClientsRegisterParams
        public typealias Result = ClientsRegisterResult
        public static let method = MethodName.clientsRegister
    }
    /// SPEC §6.5 `clients.wait_approval`
    public enum ClientsWaitApproval: MethodSpec {
        public typealias Params = ClientsWaitApprovalParams
        public typealias Result = ClientsWaitApprovalResult
        public static let method = MethodName.clientsWaitApproval
    }
    /// SPEC §6.5 `tasks.list`
    public enum TasksList: MethodSpec {
        public typealias Params = TasksListParams
        public typealias Result = TasksListResult
        public static let method = MethodName.tasksList
    }
    /// SPEC §6.5 `tasks.claim`
    public enum TasksClaim: MethodSpec {
        public typealias Params = TasksClaimParams
        public typealias Result = TaskLeaseResult
        public static let method = MethodName.tasksClaim
    }
    /// SPEC §6.5 `tasks.wait`
    public enum TasksWait: MethodSpec {
        public typealias Params = TasksWaitParams
        public typealias Result = TasksWaitResult
        public static let method = MethodName.tasksWait
    }
    /// SPEC §6.5 `tasks.get`
    public enum TasksGet: MethodSpec {
        public typealias Params = TasksGetParams
        public typealias Result = TasksGetResult
        public static let method = MethodName.tasksGet
    }
    /// SPEC §6.5 `tasks.plan`
    public enum TasksPlan: MethodSpec {
        public typealias Params = TasksPlanParams
        public typealias Result = TaskResult
        public static let method = MethodName.tasksPlan
    }
    /// SPEC §6.5 `tasks.progress`
    public enum TasksProgress: MethodSpec {
        public typealias Params = TasksProgressParams
        public typealias Result = TaskResult
        public static let method = MethodName.tasksProgress
    }
    /// SPEC §6.5 `tasks.update`
    public enum TasksUpdate: MethodSpec {
        public typealias Params = TasksUpdateParams
        public typealias Result = TaskResult
        public static let method = MethodName.tasksUpdate
    }
    /// SPEC §6.5 `tasks.ask`
    public enum TasksAsk: MethodSpec {
        public typealias Params = TasksAskParams
        public typealias Result = TaskResult
        public static let method = MethodName.tasksAsk
    }
    /// SPEC §6.5 `tasks.submit`
    public enum TasksSubmit: MethodSpec {
        public typealias Params = TasksSubmitParams
        public typealias Result = TaskResult
        public static let method = MethodName.tasksSubmit
    }
    /// SPEC §6.5 `tasks.release`
    public enum TasksRelease: MethodSpec {
        public typealias Params = TasksReleaseParams
        public typealias Result = TaskResult
        public static let method = MethodName.tasksRelease
    }
    /// SPEC §6.5 `tasks.track`
    public enum TasksTrack: MethodSpec {
        public typealias Params = TasksTrackParams
        public typealias Result = TaskLeaseResult
        public static let method = MethodName.tasksTrack
    }
    /// SPEC §6.5 `agents.heartbeat`
    public enum AgentsHeartbeat: MethodSpec {
        public typealias Params = EmptyParams
        public typealias Result = AgentsHeartbeatResult
        public static let method = MethodName.agentsHeartbeat
    }
    /// SPEC §6.5 `artifacts.begin`
    public enum ArtifactsBegin: MethodSpec {
        public typealias Params = ArtifactsBeginParams
        public typealias Result = ArtifactsBeginResult
        public static let method = MethodName.artifactsBegin
    }
    /// SPEC §6.5 `artifacts.chunk`
    public enum ArtifactsChunk: MethodSpec {
        public typealias Params = ArtifactsChunkParams
        public typealias Result = ArtifactsChunkResult
        public static let method = MethodName.artifactsChunk
    }
    /// SPEC §6.5 `artifacts.commit`
    public enum ArtifactsCommit: MethodSpec {
        public typealias Params = ArtifactsCommitParams
        public typealias Result = ArtifactsCommitResult
        public static let method = MethodName.artifactsCommit
    }
    /// SPEC §6.5 `items.push`
    public enum ItemsPush: MethodSpec {
        public typealias Params = ItemsPushParams
        public typealias Result = ItemsPushResult
        public static let method = MethodName.itemsPush
    }
    /// SPEC §6.5 `sources.report`
    public enum SourcesReport: MethodSpec {
        public typealias Params = SourcesReportParams
        public typealias Result = MutationResult
        public static let method = MethodName.sourcesReport
    }
    /// SPEC §6.5 `subscribe`
    public enum Subscribe: MethodSpec {
        public typealias Params = SubscribeParams
        public typealias Result = SubscribeResult
        public static let method = MethodName.subscribe
    }
    /// SPEC §6.5 `notify.ack`
    public enum NotifyAck: MethodSpec {
        public typealias Params = NotifyAckParams
        public typealias Result = MutationResult
        public static let method = MethodName.notifyAck
    }
    /// SPEC §6.5 `items.get`
    public enum ItemsGet: MethodSpec {
        public typealias Params = ItemsGetParams
        public typealias Result = ItemsGetResult
        public static let method = MethodName.itemsGet
    }
    /// SPEC §6.5 `items.archive`
    public enum ItemsArchive: MethodSpec {
        public typealias Params = ItemsArchiveParams
        public typealias Result = ItemsArchiveResult
        public static let method = MethodName.itemsArchive
    }
    /// SPEC §6.5 `items.create`
    public enum ItemsCreate: MethodSpec {
        public typealias Params = ItemsCreateParams
        public typealias Result = ItemsCreateResult
        public static let method = MethodName.itemsCreate
    }
    /// SPEC §6.5 `items.assign`
    public enum ItemsAssign: MethodSpec {
        public typealias Params = ItemsAssignParams
        public typealias Result = UndoResult
        public static let method = MethodName.itemsAssign
    }
    /// SPEC §6.5 `items.take_over`
    public enum ItemsTakeOver: MethodSpec {
        public typealias Params = ItemActionParams
        public typealias Result = UndoResult
        public static let method = MethodName.itemsTakeOver
    }
    /// SPEC §6.5 `items.release`
    public enum ItemsRelease: MethodSpec {
        public typealias Params = ItemActionParams
        public typealias Result = UndoResult
        public static let method = MethodName.itemsRelease
    }
    /// SPEC §6.5 `items.accept`
    public enum ItemsAccept: MethodSpec {
        public typealias Params = ItemActionParams
        public typealias Result = UndoResult
        public static let method = MethodName.itemsAccept
    }
    /// SPEC §6.5 `items.dismiss`
    public enum ItemsDismiss: MethodSpec {
        public typealias Params = ItemActionParams
        public typealias Result = UndoResult
        public static let method = MethodName.itemsDismiss
    }
    /// SPEC §6.5 `items.wake`
    public enum ItemsWake: MethodSpec {
        public typealias Params = ItemActionParams
        public typealias Result = UndoResult
        public static let method = MethodName.itemsWake
    }
    /// SPEC §6.5 `items.reopen`
    public enum ItemsReopen: MethodSpec {
        public typealias Params = ItemActionParams
        public typealias Result = MutationResult
        public static let method = MethodName.itemsReopen
    }
    /// SPEC §6.5 `items.answer`
    public enum ItemsAnswer: MethodSpec {
        public typealias Params = ItemsAnswerParams
        public typealias Result = MutationResult
        public static let method = MethodName.itemsAnswer
    }
    /// SPEC §6.5 `items.reject`
    public enum ItemsReject: MethodSpec {
        public typealias Params = ItemsRejectParams
        public typealias Result = UndoResult
        public static let method = MethodName.itemsReject
    }
    /// SPEC §6.5 `items.snooze`
    public enum ItemsSnooze: MethodSpec {
        public typealias Params = ItemsSnoozeParams
        public typealias Result = UndoResult
        public static let method = MethodName.itemsSnooze
    }
    /// SPEC §6.5 `items.undo`
    public enum ItemsUndo: MethodSpec {
        public typealias Params = ItemsUndoParams
        public typealias Result = MutationResult
        public static let method = MethodName.itemsUndo
    }
    /// SPEC §6.5 `items.reply_source`
    public enum ItemsReplySource: MethodSpec {
        public typealias Params = ItemsReplySourceParams
        public typealias Result = ItemsReplySourceResult
        public static let method = MethodName.itemsReplySource
    }
    /// SPEC §6.5 `items.artifact_path`
    public enum ItemsArtifactPath: MethodSpec {
        public typealias Params = ItemsArtifactPathParams
        public typealias Result = ItemsArtifactPathResult
        public static let method = MethodName.itemsArtifactPath
    }
    /// SPEC §6.5 `clients.approve`
    public enum ClientsApprove: MethodSpec {
        public typealias Params = ClientIDParams
        public typealias Result = MutationResult
        public static let method = MethodName.clientsApprove
    }
    /// SPEC §6.5 `clients.reject`
    public enum ClientsReject: MethodSpec {
        public typealias Params = ClientIDParams
        public typealias Result = MutationResult
        public static let method = MethodName.clientsReject
    }
    /// SPEC §6.5 `clients.remove`
    public enum ClientsRemove: MethodSpec {
        public typealias Params = ClientIDParams
        public typealias Result = MutationResult
        public static let method = MethodName.clientsRemove
    }
    /// SPEC §6.5 `clients.reissue`
    public enum ClientsReissue: MethodSpec {
        public typealias Params = ClientIDParams
        public typealias Result = CodeResult
        public static let method = MethodName.clientsReissue
    }
    /// SPEC §6.5 `routes.add`
    public enum RoutesAdd: MethodSpec {
        public typealias Params = RouteParams
        public typealias Result = UndoResult
        public static let method = MethodName.routesAdd
    }
    /// SPEC §6.5 `routes.remove`
    public enum RoutesRemove: MethodSpec {
        public typealias Params = RouteParams
        public typealias Result = UndoResult
        public static let method = MethodName.routesRemove
    }
    /// SPEC §6.5 `service.set_accepting`
    public enum ServiceSetAccepting: MethodSpec {
        public typealias Params = ServiceSetAcceptingParams
        public typealias Result = UndoResult
        public static let method = MethodName.serviceSetAccepting
    }
    /// SPEC §6.5 `settings.get`
    public enum SettingsGet: MethodSpec {
        public typealias Params = EmptyParams
        public typealias Result = SettingsResult
        public static let method = MethodName.settingsGet
    }
    /// SPEC §6.5 `settings.patch`
    public enum SettingsPatch: MethodSpec {
        public typealias Params = SettingsPatchParams
        public typealias Result = SettingsPatchResult
        public static let method = MethodName.settingsPatch
    }
    /// SPEC §6.5 `feishu.configure`
    public enum FeishuConfigure: MethodSpec {
        public typealias Params = FeishuConfigureParams
        public typealias Result = MutationResult
        public static let method = MethodName.feishuConfigure
    }
    /// SPEC §6.5 `feishu.test`
    public enum FeishuTest: MethodSpec {
        public typealias Params = EmptyParams
        public typealias Result = FeishuTestResult
        public static let method = MethodName.feishuTest
    }
    /// SPEC §6.5 `feishu.pause`
    public enum FeishuPause: MethodSpec {
        public typealias Params = FeishuPauseParams
        public typealias Result = MutationResult
        public static let method = MethodName.feishuPause
    }
    /// SPEC §6.5 `feishu.pairing_code`
    public enum FeishuPairingCode: MethodSpec {
        public typealias Params = MutationParams
        public typealias Result = CodeResult
        public static let method = MethodName.feishuPairingCode
    }
    /// SPEC §6.5 `feishu.confirm_owner`
    public enum FeishuConfirmOwner: MethodSpec {
        public typealias Params = FeishuConfirmOwnerParams
        public typealias Result = MutationResult
        public static let method = MethodName.feishuConfirmOwner
    }
    /// SPEC §6.5 `feishu.unbind`
    public enum FeishuUnbind: MethodSpec {
        public typealias Params = MutationParams
        public typealias Result = MutationResult
        public static let method = MethodName.feishuUnbind
    }
    /// SPEC §6.5 `sources.pause`
    public enum SourcesPause: MethodSpec {
        public typealias Params = SourcesPauseParams
        public typealias Result = MutationResult
        public static let method = MethodName.sourcesPause
    }
    /// SPEC §6.5 `sources.remove`
    public enum SourcesRemove: MethodSpec {
        public typealias Params = SourceIDParams
        public typealias Result = MutationResult
        public static let method = MethodName.sourcesRemove
    }
    /// SPEC §6.5 `data.export`
    public enum DataExport: MethodSpec {
        public typealias Params = DataExportParams
        public typealias Result = DataExportResult
        public static let method = MethodName.dataExport
    }
    /// SPEC §6.5 `data.clear`
    public enum DataClear: MethodSpec {
        public typealias Params = DataClearParams
        public typealias Result = MutationResult
        public static let method = MethodName.dataClear
    }
    /// SPEC §6.5 `debug.test_item`
    public enum DebugTestItem: MethodSpec {
        public typealias Params = DebugTestItemParams
        public typealias Result = DebugTestItemResult
        public static let method = MethodName.debugTestItem
    }
    /// SPEC §6.5 `log.tail`
    public enum LogTail: MethodSpec {
        public typealias Params = LogTailParams
        public typealias Result = LogTailResult
        public static let method = MethodName.logTail
    }
    /// AM-041 research methods; handlers are wired in W1.
    public enum ResearchList: MethodSpec {
        public typealias Params = ResearchListParams
        public typealias Result = ResearchListResult
        public static let method = MethodName.researchList
    }
    public enum ResearchLaunch: MethodSpec {
        public typealias Params = ResearchLaunchParams
        public typealias Result = ResearchLaunchResult
        public static let method = MethodName.researchLaunch
    }
    public enum ResearchIgnore: MethodSpec {
        public typealias Params = ResearchIgnoreParams
        public typealias Result = MutationResult
        public static let method = MethodName.researchIgnore
    }
    public enum FoloPause: MethodSpec {
        public typealias Params = FoloPauseParams
        public typealias Result = MutationResult
        public static let method = MethodName.foloPause
    }

    /// All descriptors keyed by method name.
    public static let specs: [MethodName: any MethodSpec.Type] = [
        .hello: Hello.self,
        .status: Status.self,
        .clientsRegister: ClientsRegister.self,
        .clientsWaitApproval: ClientsWaitApproval.self,
        .tasksList: TasksList.self,
        .tasksClaim: TasksClaim.self,
        .tasksWait: TasksWait.self,
        .tasksGet: TasksGet.self,
        .tasksPlan: TasksPlan.self,
        .tasksProgress: TasksProgress.self,
        .tasksUpdate: TasksUpdate.self,
        .tasksAsk: TasksAsk.self,
        .tasksSubmit: TasksSubmit.self,
        .tasksRelease: TasksRelease.self,
        .tasksTrack: TasksTrack.self,
        .agentsHeartbeat: AgentsHeartbeat.self,
        .artifactsBegin: ArtifactsBegin.self,
        .artifactsChunk: ArtifactsChunk.self,
        .artifactsCommit: ArtifactsCommit.self,
        .itemsPush: ItemsPush.self,
        .sourcesReport: SourcesReport.self,
        .subscribe: Subscribe.self,
        .notifyAck: NotifyAck.self,
        .itemsGet: ItemsGet.self,
        .itemsArchive: ItemsArchive.self,
        .itemsCreate: ItemsCreate.self,
        .itemsAssign: ItemsAssign.self,
        .itemsTakeOver: ItemsTakeOver.self,
        .itemsRelease: ItemsRelease.self,
        .itemsAccept: ItemsAccept.self,
        .itemsDismiss: ItemsDismiss.self,
        .itemsWake: ItemsWake.self,
        .itemsReopen: ItemsReopen.self,
        .itemsAnswer: ItemsAnswer.self,
        .itemsReject: ItemsReject.self,
        .itemsSnooze: ItemsSnooze.self,
        .itemsUndo: ItemsUndo.self,
        .itemsReplySource: ItemsReplySource.self,
        .itemsArtifactPath: ItemsArtifactPath.self,
        .clientsApprove: ClientsApprove.self,
        .clientsReject: ClientsReject.self,
        .clientsRemove: ClientsRemove.self,
        .clientsReissue: ClientsReissue.self,
        .routesAdd: RoutesAdd.self,
        .routesRemove: RoutesRemove.self,
        .serviceSetAccepting: ServiceSetAccepting.self,
        .settingsGet: SettingsGet.self,
        .settingsPatch: SettingsPatch.self,
        .feishuConfigure: FeishuConfigure.self,
        .feishuTest: FeishuTest.self,
        .feishuPause: FeishuPause.self,
        .feishuPairingCode: FeishuPairingCode.self,
        .feishuConfirmOwner: FeishuConfirmOwner.self,
        .feishuUnbind: FeishuUnbind.self,
        .sourcesPause: SourcesPause.self,
        .sourcesRemove: SourcesRemove.self,
        .dataExport: DataExport.self,
        .dataClear: DataClear.self,
        .debugTestItem: DebugTestItem.self,
        .logTail: LogTail.self,
        .researchList: ResearchList.self,
        .researchLaunch: ResearchLaunch.self,
        .researchIgnore: ResearchIgnore.self,
        .foloPause: FoloPause.self,
    ]
}

/// SPEC §6.5.5 status params `{}`.
public typealias StatusParams = EmptyParams

/// SPEC §6.5 `{}` params
public struct EmptyParams: Codable, Sendable, Equatable {

    public init() {}
}

/// SPEC §5.6 params accepted by every idempotent mutation (request_id 1–64 chars)
public struct MutationParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?

    public init(
        requestID: String? = nil
    ) {
        self.requestID = requestID
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
    }
}

/// SPEC §6.2 result field carried by every mutation (event_cursor after commit)
public struct MutationResult: Codable, Sendable, Equatable {
    public var cursor: Int

    public init(
        cursor: Int
    ) {
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case cursor
    }
}

/// SPEC §5.7 result of an undoable action
public struct UndoResult: Codable, Sendable, Equatable {
    public var undoToken: String
    public var cursor: Int

    public init(
        undoToken: String,
        cursor: Int
    ) {
        self.undoToken = undoToken
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case undoToken = "undo_token"
        case cursor
    }
}

/// SPEC §6.5.4 one-time code result (clients.reissue, feishu.pairing_code)
public struct CodeResult: Codable, Sendable, Equatable {
    public var code: String
    public var expiresAt: Time
    public var cursor: Int

    public init(
        code: String,
        expiresAt: Time,
        cursor: Int
    ) {
        self.code = code
        self.expiresAt = expiresAt
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case code
        case expiresAt = "expires_at"
        case cursor
    }
}

/// SPEC §6.5.5 hello client (kind: `app` or `cli`)
public struct HelloClient: Codable, Sendable, Equatable {
    public var kind: String
    public var version: String
    @Omittable public var features: [String]?

    public init(
        kind: String,
        version: String,
        features: [String]? = nil
    ) {
        self.kind = kind
        self.version = version
        self.features = features
    }

    enum CodingKeys: String, CodingKey {
        case kind
        case version
        case features
    }
}

/// SPEC §6.5.5 hello params
public struct HelloParams: Codable, Sendable, Equatable {
    public var client: HelloClient

    public init(
        client: HelloClient
    ) {
        self.client = client
    }

    enum CodingKeys: String, CodingKey {
        case client
    }
}

/// SPEC §6.5.5 / §6.9 protocol version range
public struct ProtocolRange: Codable, Sendable, Equatable {
    public var min: Int
    public var max: Int

    public init(
        min: Int,
        max: Int
    ) {
        self.min = min
        self.max = max
    }

    enum CodingKeys: String, CodingKey {
        case min
        case max
    }
}

/// SPEC §6.5.5 hello service state
public struct HelloService: Codable, Sendable, Equatable {
    public var accepting: Bool
    public var mode: ServiceMode

    public init(
        accepting: Bool,
        mode: ServiceMode
    ) {
        self.accepting = accepting
        self.mode = mode
    }

    enum CodingKeys: String, CodingKey {
        case accepting
        case mode
    }
}

/// SPEC §6.5.5 hello result
public struct HelloResult: Codable, Sendable, Equatable {
    public var serverVersion: String
    public var protocolRange: ProtocolRange
    public var service: HelloService
    /// 降级模式下为 null（AM-005）
    @Nullable public var instanceID: String?
    @Omittable public var features: [String]?

    public init(
        serverVersion: String,
        protocolRange: ProtocolRange,
        service: HelloService,
        instanceID: String? = nil,
        features: [String]? = nil
    ) {
        self.serverVersion = serverVersion
        self.protocolRange = protocolRange
        self.service = service
        self.instanceID = instanceID
        self.features = features
    }

    enum CodingKeys: String, CodingKey {
        case serverVersion = "server_version"
        case protocolRange = "protocol"
        case service
        case instanceID = "instance_id"
        case features
    }
}

/// SPEC §6.5.5 status agents[]
public struct StatusAgent: Codable, Sendable, Equatable {
    public var name: String
    public var online: Bool

    public init(
        name: String,
        online: Bool
    ) {
        self.name = name
        self.online = online
    }

    enum CodingKeys: String, CodingKey {
        case name
        case online
    }
}

/// SPEC §6.5.5 status sources[] (status is a plain string)
public struct StatusSource: Codable, Sendable, Equatable {
    public var id: String
    public var status: String

    public init(
        id: String,
        status: String
    ) {
        self.id = id
        self.status = status
    }

    enum CodingKeys: String, CodingKey {
        case id
        case status
    }
}

/// SPEC §6.5.5 status result; fields from `accepting` on are absent for anonymous callers
public struct StatusResult: Codable, Sendable, Equatable {
    public var healthy: Bool
    public var mode: ServiceMode
    @Nullable public var degradedReason: String?
    public var serverVersion: String
    public var uptimeS: Int
    @Omittable public var accepting: Bool?
    @Omittable public var socket: String?
    @Omittable public var dataDir: String?
    @Omittable public var counts: Counts?
    @Omittable public var agents: [StatusAgent]?
    @Omittable public var sources: [StatusSource]?

    public init(
        healthy: Bool,
        mode: ServiceMode,
        degradedReason: String? = nil,
        serverVersion: String,
        uptimeS: Int,
        accepting: Bool? = nil,
        socket: String? = nil,
        dataDir: String? = nil,
        counts: Counts? = nil,
        agents: [StatusAgent]? = nil,
        sources: [StatusSource]? = nil
    ) {
        self.healthy = healthy
        self.mode = mode
        self.degradedReason = degradedReason
        self.serverVersion = serverVersion
        self.uptimeS = uptimeS
        self.accepting = accepting
        self.socket = socket
        self.dataDir = dataDir
        self.counts = counts
        self.agents = agents
        self.sources = sources
    }

    enum CodingKeys: String, CodingKey {
        case healthy
        case mode
        case degradedReason = "degraded_reason"
        case serverVersion = "server_version"
        case uptimeS = "uptime_s"
        case accepting
        case socket
        case dataDir = "data_dir"
        case counts
        case agents
        case sources
    }
}

/// SPEC §6.3 clients.register params (not idempotency-cached)
public struct ClientsRegisterParams: Codable, Sendable, Equatable {
    public var kind: ClientKind
    public var name: String
    @Omittable public var displayName: String?
    @Omittable public var letter: String?
    @Omittable public var clientVersion: String?
    @Omittable public var reissueCode: String?

    public init(
        kind: ClientKind,
        name: String,
        displayName: String? = nil,
        letter: String? = nil,
        clientVersion: String? = nil,
        reissueCode: String? = nil
    ) {
        self.kind = kind
        self.name = name
        self.displayName = displayName
        self.letter = letter
        self.clientVersion = clientVersion
        self.reissueCode = reissueCode
    }

    enum CodingKeys: String, CodingKey {
        case kind
        case name
        case displayName = "display_name"
        case letter
        case clientVersion = "client_version"
        case reissueCode = "reissue_code"
    }
}

/// SPEC §6.3 clients.register result; `token` only on create/reissue
public struct ClientsRegisterResult: Codable, Sendable, Equatable {
    public var credentialGen: Int
    public var clientID: String
    public var state: ClientState
    @Omittable public var token: String?
    public var cursor: Int

    public init(
        credentialGen: Int,
        clientID: String,
        state: ClientState,
        token: String? = nil,
        cursor: Int
    ) {
        self.credentialGen = credentialGen
        self.clientID = clientID
        self.state = state
        self.token = token
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case credentialGen = "credential_gen"
        case clientID = "client_id"
        case state
        case token
        case cursor
    }
}

/// SPEC §6.3 clients.wait_approval params (timeout_s ≤ 300)
public struct ClientsWaitApprovalParams: Codable, Sendable, Equatable {
    public var timeoutS: Int

    public init(
        timeoutS: Int
    ) {
        self.timeoutS = timeoutS
    }

    enum CodingKeys: String, CodingKey {
        case timeoutS = "timeout_s"
    }
}

/// SPEC §6.3 clients.wait_approval result
public struct ClientsWaitApprovalResult: Codable, Sendable, Equatable {
    public var state: ClientState

    public init(
        state: ClientState
    ) {
        self.state = state
    }

    enum CodingKeys: String, CodingKey {
        case state
    }
}

/// SPEC §6.5.1 tasks.list params
public struct TasksListParams: Codable, Sendable, Equatable {
    @Omittable public var scope: TaskScope?

    public init(
        scope: TaskScope? = nil
    ) {
        self.scope = scope
    }

    enum CodingKeys: String, CodingKey {
        case scope
    }
}

/// SPEC §6.5.1 tasks.list result
public struct TasksListResult: Codable, Sendable, Equatable {
    public var tasks: [TaskView]

    public init(
        tasks: [TaskView]
    ) {
        self.tasks = tasks
    }

    enum CodingKeys: String, CodingKey {
        case tasks
    }
}

/// SPEC §6.5.1 tasks.claim params (§18.3)
public struct TasksClaimParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    @Omittable public var taskID: String?
    @Omittable public var next: Bool?
    @Omittable public var waitS: Int?
    @Omittable public var resume: Resume?
    @Omittable public var takeover: Bool?
    @Omittable public var lease: String?

    public init(
        requestID: String? = nil,
        taskID: String? = nil,
        next: Bool? = nil,
        waitS: Int? = nil,
        resume: Resume? = nil,
        takeover: Bool? = nil,
        lease: String? = nil
    ) {
        self.requestID = requestID
        self.taskID = taskID
        self.next = next
        self.waitS = waitS
        self.resume = resume
        self.takeover = takeover
        self.lease = lease
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case taskID = "task_id"
        case next
        case waitS = "wait_s"
        case resume
        case takeover
        case lease
    }
}

/// SPEC §6.5.1 tasks.claim / tasks.track result; the lease is returned only once (§5.9)
public struct TaskLeaseResult: Codable, Sendable, Equatable {
    public var task: TaskView
    public var lease: String
    public var cursor: Int

    public init(
        task: TaskView,
        lease: String,
        cursor: Int
    ) {
        self.task = task
        self.lease = lease
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case task
        case lease
        case cursor
    }
}

/// SPEC §6.5.1 tasks.wait params (§18.4)
public struct TasksWaitParams: Codable, Sendable, Equatable {
    @Omittable public var taskID: String?
    @Omittable public var lease: String?
    @Omittable public var afterCursor: Int?
    @Omittable public var timeoutS: Int?

    public init(
        taskID: String? = nil,
        lease: String? = nil,
        afterCursor: Int? = nil,
        timeoutS: Int? = nil
    ) {
        self.taskID = taskID
        self.lease = lease
        self.afterCursor = afterCursor
        self.timeoutS = timeoutS
    }

    enum CodingKeys: String, CodingKey {
        case taskID = "task_id"
        case lease
        case afterCursor = "after_cursor"
        case timeoutS = "timeout_s"
    }
}

/// SPEC §6.5.1 tasks.wait result; on timeout task is null and reason is `timeout`
public struct TasksWaitResult: Codable, Sendable, Equatable {
    @Nullable public var task: TaskView?
    public var reason: WaitReason
    public var cursor: Int

    public init(
        task: TaskView? = nil,
        reason: WaitReason,
        cursor: Int
    ) {
        self.task = task
        self.reason = reason
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case task
        case reason
        case cursor
    }
}

/// SPEC §6.5.1 tasks.get params
public struct TasksGetParams: Codable, Sendable, Equatable {
    public var taskID: String

    public init(
        taskID: String
    ) {
        self.taskID = taskID
    }

    enum CodingKeys: String, CodingKey {
        case taskID = "task_id"
    }
}

/// SPEC §6.5.1 tasks.get result
public struct TasksGetResult: Codable, Sendable, Equatable {
    public var task: TaskView

    public init(
        task: TaskView
    ) {
        self.task = task
    }

    enum CodingKeys: String, CodingKey {
        case task
    }
}

/// SPEC §6.5.1 holder mutation result `{task}` plus cursor
public struct TaskResult: Codable, Sendable, Equatable {
    public var task: TaskView
    public var cursor: Int

    public init(
        task: TaskView,
        cursor: Int
    ) {
        self.task = task
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case task
        case cursor
    }
}

/// SPEC §6.5.1 tasks.plan params (1–20 steps)
public struct TasksPlanParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var taskID: String
    public var lease: String
    public var steps: [String]

    public init(
        requestID: String? = nil,
        taskID: String,
        lease: String,
        steps: [String]
    ) {
        self.requestID = requestID
        self.taskID = taskID
        self.lease = lease
        self.steps = steps
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case taskID = "task_id"
        case lease
        case steps
    }
}

/// SPEC §6.5.1 tasks.progress params
public struct TasksProgressParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var taskID: String
    public var lease: String
    @Omittable public var text: String?
    @Omittable public var step: Int?
    @Omittable public var done: Bool?

    public init(
        requestID: String? = nil,
        taskID: String,
        lease: String,
        text: String? = nil,
        step: Int? = nil,
        done: Bool? = nil
    ) {
        self.requestID = requestID
        self.taskID = taskID
        self.lease = lease
        self.text = text
        self.step = step
        self.done = done
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case taskID = "task_id"
        case lease
        case text
        case step
        case done
    }
}

/// SPEC §6.5.1 tasks.update params
public struct TasksUpdateParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var taskID: String
    public var lease: String
    @Omittable public var title: String?
    @Omittable public var summary: String?

    public init(
        requestID: String? = nil,
        taskID: String,
        lease: String,
        title: String? = nil,
        summary: String? = nil
    ) {
        self.requestID = requestID
        self.taskID = taskID
        self.lease = lease
        self.title = title
        self.summary = summary
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case taskID = "task_id"
        case lease
        case title
        case summary
    }
}

/// SPEC §6.5.1 tasks.ask params (≤ 4 choices)
public struct TasksAskParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var taskID: String
    public var lease: String
    public var question: String
    @Omittable public var choices: [String]?

    public init(
        requestID: String? = nil,
        taskID: String,
        lease: String,
        question: String,
        choices: [String]? = nil
    ) {
        self.requestID = requestID
        self.taskID = taskID
        self.lease = lease
        self.question = question
        self.choices = choices
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case taskID = "task_id"
        case lease
        case question
        case choices
    }
}

/// SPEC §6.5.1 tasks.submit params (§18.5)
public struct TasksSubmitParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var taskID: String
    public var lease: String
    public var summary: String
    @Omittable public var artifactIDs: [String]?

    public init(
        requestID: String? = nil,
        taskID: String,
        lease: String,
        summary: String,
        artifactIDs: [String]? = nil
    ) {
        self.requestID = requestID
        self.taskID = taskID
        self.lease = lease
        self.summary = summary
        self.artifactIDs = artifactIDs
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case taskID = "task_id"
        case lease
        case summary
        case artifactIDs = "artifact_ids"
    }
}

/// SPEC §6.5.1 tasks.release params (reason ≤ 200 chars)
public struct TasksReleaseParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var taskID: String
    public var lease: String
    @Omittable public var reason: String?

    public init(
        requestID: String? = nil,
        taskID: String,
        lease: String,
        reason: String? = nil
    ) {
        self.requestID = requestID
        self.taskID = taskID
        self.lease = lease
        self.reason = reason
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case taskID = "task_id"
        case lease
        case reason
    }
}

/// SPEC §6.5.1 tasks.track params (§8.4)
public struct TasksTrackParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var title: String
    @Omittable public var summary: String?
    @Omittable public var resume: Resume?

    public init(
        requestID: String? = nil,
        title: String,
        summary: String? = nil,
        resume: Resume? = nil
    ) {
        self.requestID = requestID
        self.title = title
        self.summary = summary
        self.resume = resume
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case title
        case summary
        case resume
    }
}

/// SPEC §6.5.1 agents.heartbeat result
public struct AgentsHeartbeatResult: Codable, Sendable, Equatable {
    public var serverTime: Time

    public init(
        serverTime: Time
    ) {
        self.serverTime = serverTime
    }

    enum CodingKeys: String, CodingKey {
        case serverTime = "server_time"
    }
}

/// SPEC §6.5.2 artifacts.begin params
public struct ArtifactsBeginParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var taskID: String
    public var lease: String
    public var name: String
    public var size: Int
    public var sha256: String
    public var execBit: Bool

    public init(
        requestID: String? = nil,
        taskID: String,
        lease: String,
        name: String,
        size: Int,
        sha256: String,
        execBit: Bool
    ) {
        self.requestID = requestID
        self.taskID = taskID
        self.lease = lease
        self.name = name
        self.size = size
        self.sha256 = sha256
        self.execBit = execBit
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case taskID = "task_id"
        case lease
        case name
        case size
        case sha256
        case execBit = "exec_bit"
    }
}

/// SPEC §6.5.2 artifacts.begin result
public struct ArtifactsBeginResult: Codable, Sendable, Equatable {
    public var uploadID: String
    public var chunkBytes: Int
    public var cursor: Int

    public init(
        uploadID: String,
        chunkBytes: Int,
        cursor: Int
    ) {
        self.uploadID = uploadID
        self.chunkBytes = chunkBytes
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case uploadID = "upload_id"
        case chunkBytes = "chunk_bytes"
        case cursor
    }
}

/// SPEC §6.5.2 artifacts.chunk params (data is base64)
public struct ArtifactsChunkParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var uploadID: String
    public var lease: String
    public var offset: Int
    public var data: String

    public init(
        requestID: String? = nil,
        uploadID: String,
        lease: String,
        offset: Int,
        data: String
    ) {
        self.requestID = requestID
        self.uploadID = uploadID
        self.lease = lease
        self.offset = offset
        self.data = data
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case uploadID = "upload_id"
        case lease
        case offset
        case data
    }
}

/// SPEC §6.5.2 artifacts.chunk result
public struct ArtifactsChunkResult: Codable, Sendable, Equatable {
    public var received: Int
    public var cursor: Int

    public init(
        received: Int,
        cursor: Int
    ) {
        self.received = received
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case received
        case cursor
    }
}

/// SPEC §6.5.2 artifacts.commit params
public struct ArtifactsCommitParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var uploadID: String
    public var lease: String

    public init(
        requestID: String? = nil,
        uploadID: String,
        lease: String
    ) {
        self.requestID = requestID
        self.uploadID = uploadID
        self.lease = lease
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case uploadID = "upload_id"
        case lease
    }
}

/// SPEC §6.5.2 artifacts.commit result
public struct ArtifactsCommitResult: Codable, Sendable, Equatable {
    public var artifactID: String
    public var cursor: Int

    public init(
        artifactID: String,
        cursor: Int
    ) {
        self.artifactID = artifactID
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case artifactID = "artifact_id"
        case cursor
    }
}

/// SPEC §6.5.3 items.push params (§9.3); kind defaults to task
public struct ItemsPushParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var ref: String
    public var title: String
    @Omittable public var summary: String?
    @Omittable public var kind: PushKind?
    @Omittable public var channelLabel: String?
    @Omittable public var senderLabel: String?
    @Omittable public var url: String?
    @Omittable public var assign: String?
    @Omittable public var waitOnLabel: String?

    public init(
        requestID: String? = nil,
        ref: String,
        title: String,
        summary: String? = nil,
        kind: PushKind? = nil,
        channelLabel: String? = nil,
        senderLabel: String? = nil,
        url: String? = nil,
        assign: String? = nil,
        waitOnLabel: String? = nil
    ) {
        self.requestID = requestID
        self.ref = ref
        self.title = title
        self.summary = summary
        self.kind = kind
        self.channelLabel = channelLabel
        self.senderLabel = senderLabel
        self.url = url
        self.assign = assign
        self.waitOnLabel = waitOnLabel
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case ref
        case title
        case summary
        case kind
        case channelLabel = "channel_label"
        case senderLabel = "sender_label"
        case url
        case assign
        case waitOnLabel = "wait_on_label"
    }
}

/// SPEC §6.5.3 items.push result
public struct ItemsPushResult: Codable, Sendable, Equatable {
    public var itemID: ItemID
    public var deduplicated: Bool
    public var cursor: Int

    public init(
        itemID: ItemID,
        deduplicated: Bool,
        cursor: Int
    ) {
        self.itemID = itemID
        self.deduplicated = deduplicated
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case itemID = "item_id"
        case deduplicated
        case cursor
    }
}

/// SPEC §6.5.3 sources.report params (status: ok, auth_failed or error)
public struct SourcesReportParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var status: ReportStatus
    @Omittable public var message: String?

    public init(
        requestID: String? = nil,
        status: ReportStatus,
        message: String? = nil
    ) {
        self.requestID = requestID
        self.status = status
        self.message = message
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case status
        case message
    }
}

/// SPEC §6.6 subscribe ok-envelope result `{}` (events follow)
public struct SubscribeResult: Codable, Sendable, Equatable {

    public init() {}
}

/// SPEC §6.5.4 notify.ack params (§12.4)
public struct NotifyAckParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var ids: [String]

    public init(
        requestID: String? = nil,
        ids: [String]
    ) {
        self.requestID = requestID
        self.ids = ids
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case ids
    }
}

/// SPEC §6.5.4 items.get params
public struct ItemsGetParams: Codable, Sendable, Equatable {
    public var itemID: String

    public init(
        itemID: String
    ) {
        self.itemID = itemID
    }

    enum CodingKeys: String, CodingKey {
        case itemID = "item_id"
    }
}

/// SPEC §6.5.4 items.get result (with timeline)
public struct ItemsGetResult: Codable, Sendable, Equatable {
    public var item: ItemView

    public init(
        item: ItemView
    ) {
        self.item = item
    }

    enum CodingKeys: String, CodingKey {
        case item
    }
}

/// SPEC §6.5.4 items.archive page cursor (closed_at desc, seq desc)
public struct ArchiveCursor: Codable, Sendable, Equatable {
    public var closedAt: Time
    public var seq: Int

    public init(
        closedAt: Time,
        seq: Int
    ) {
        self.closedAt = closedAt
        self.seq = seq
    }

    enum CodingKeys: String, CodingKey {
        case closedAt = "closed_at"
        case seq
    }
}

/// SPEC §6.5.4 items.archive params (limit 1–200)
public struct ItemsArchiveParams: Codable, Sendable, Equatable {
    @Omittable public var before: ArchiveCursor?
    @Omittable public var limit: Int?

    public init(
        before: ArchiveCursor? = nil,
        limit: Int? = nil
    ) {
        self.before = before
        self.limit = limit
    }

    enum CodingKeys: String, CodingKey {
        case before
        case limit
    }
}

/// SPEC §6.5.4 items.archive result
public struct ItemsArchiveResult: Codable, Sendable, Equatable {
    public var items: [ItemView]
    @Nullable public var next: ArchiveCursor?

    public init(
        items: [ItemView],
        next: ArchiveCursor? = nil
    ) {
        self.items = items
        self.next = next
    }

    enum CodingKeys: String, CodingKey {
        case items
        case next
    }
}

/// SPEC §6.5.4 items.create assign_to; client_id required iff kind is agent
public struct AssignTo: Codable, Sendable, Equatable {
    public var kind: AssignToKind
    @Omittable public var clientID: String?

    public init(
        kind: AssignToKind,
        clientID: String? = nil
    ) {
        self.kind = kind
        self.clientID = clientID
    }

    enum CodingKeys: String, CodingKey {
        case kind
        case clientID = "client_id"
    }
}

/// SPEC §6.5.4 items.create params (title 1–120)
public struct ItemsCreateParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var title: String
    public var assignTo: AssignTo

    public init(
        requestID: String? = nil,
        title: String,
        assignTo: AssignTo
    ) {
        self.requestID = requestID
        self.title = title
        self.assignTo = assignTo
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case title
        case assignTo = "assign_to"
    }
}

/// SPEC §6.5.4 items.create result
public struct ItemsCreateResult: Codable, Sendable, Equatable {
    public var itemID: ItemID
    public var cursor: Int

    public init(
        itemID: ItemID,
        cursor: Int
    ) {
        self.itemID = itemID
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case itemID = "item_id"
        case cursor
    }
}

/// SPEC §6.5.4 items.assign params (T4); client_id null unassigns
public struct ItemsAssignParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var itemID: String
    @Nullable public var clientID: String?
    public var expectedVersion: Int

    public init(
        requestID: String? = nil,
        itemID: String,
        clientID: String? = nil,
        expectedVersion: Int
    ) {
        self.requestID = requestID
        self.itemID = itemID
        self.clientID = clientID
        self.expectedVersion = expectedVersion
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case itemID = "item_id"
        case clientID = "client_id"
        case expectedVersion = "expected_version"
    }
}

/// SPEC §6.5.4 items.take_over/release/accept/dismiss/wake/reopen params
public struct ItemActionParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var itemID: String
    public var expectedVersion: Int

    public init(
        requestID: String? = nil,
        itemID: String,
        expectedVersion: Int
    ) {
        self.requestID = requestID
        self.itemID = itemID
        self.expectedVersion = expectedVersion
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case itemID = "item_id"
        case expectedVersion = "expected_version"
    }
}

/// SPEC §6.5.4 items.answer params (T11, text 1–2000)
public struct ItemsAnswerParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var itemID: String
    public var text: String
    public var expectedVersion: Int

    public init(
        requestID: String? = nil,
        itemID: String,
        text: String,
        expectedVersion: Int
    ) {
        self.requestID = requestID
        self.itemID = itemID
        self.text = text
        self.expectedVersion = expectedVersion
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case itemID = "item_id"
        case text
        case expectedVersion = "expected_version"
    }
}

/// SPEC §6.5.4 items.reject params (T16, feedback 1–1000)
public struct ItemsRejectParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var itemID: String
    public var feedback: String
    public var expectedVersion: Int

    public init(
        requestID: String? = nil,
        itemID: String,
        feedback: String,
        expectedVersion: Int
    ) {
        self.requestID = requestID
        self.itemID = itemID
        self.feedback = feedback
        self.expectedVersion = expectedVersion
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case itemID = "item_id"
        case feedback
        case expectedVersion = "expected_version"
    }
}

/// SPEC §6.5.4 items.snooze params (T17, §5.5)
public struct ItemsSnoozeParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var itemID: String
    public var option: SnoozeOption
    public var expectedVersion: Int

    public init(
        requestID: String? = nil,
        itemID: String,
        option: SnoozeOption,
        expectedVersion: Int
    ) {
        self.requestID = requestID
        self.itemID = itemID
        self.option = option
        self.expectedVersion = expectedVersion
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case itemID = "item_id"
        case option
        case expectedVersion = "expected_version"
    }
}

/// SPEC §6.5.4 items.undo params (§5.7)
public struct ItemsUndoParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var undoToken: String

    public init(
        requestID: String? = nil,
        undoToken: String
    ) {
        self.requestID = requestID
        self.undoToken = undoToken
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case undoToken = "undo_token"
    }
}

/// SPEC §6.5.4 items.reply_source params (§9.7); request_id is effectively required
public struct ItemsReplySourceParams: Codable, Sendable, Equatable {
    public var requestID: String
    public var itemID: String
    public var text: String

    public init(
        requestID: String,
        itemID: String,
        text: String
    ) {
        self.requestID = requestID
        self.itemID = itemID
        self.text = text
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case itemID = "item_id"
        case text
    }
}

/// SPEC §6.5.4 items.reply_source result (state is always `sent`)
public struct ItemsReplySourceResult: Codable, Sendable, Equatable {
    public var outboundID: String
    public var state: String
    public var cursor: Int

    public init(
        outboundID: String,
        state: String,
        cursor: Int
    ) {
        self.outboundID = outboundID
        self.state = state
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case outboundID = "outbound_id"
        case state
        case cursor
    }
}

/// SPEC §6.5.4 items.artifact_path params
public struct ItemsArtifactPathParams: Codable, Sendable, Equatable {
    public var artifactID: String

    public init(
        artifactID: String
    ) {
        self.artifactID = artifactID
    }

    enum CodingKeys: String, CodingKey {
        case artifactID = "artifact_id"
    }
}

/// SPEC §6.5.4 items.artifact_path result
public struct ItemsArtifactPathResult: Codable, Sendable, Equatable {
    public var path: String
    public var openPolicy: OpenPolicy

    public init(
        path: String,
        openPolicy: OpenPolicy
    ) {
        self.path = path
        self.openPolicy = openPolicy
    }

    enum CodingKeys: String, CodingKey {
        case path
        case openPolicy = "open_policy"
    }
}

/// SPEC §6.5.4 clients.approve/reject/remove/reissue params
public struct ClientIDParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var clientID: String

    public init(
        requestID: String? = nil,
        clientID: String
    ) {
        self.requestID = requestID
        self.clientID = clientID
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case clientID = "client_id"
    }
}

/// SPEC §6.5.4 routes.add/remove params (§10)
public struct RouteParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var sourceID: String
    public var clientID: String

    public init(
        requestID: String? = nil,
        sourceID: String,
        clientID: String
    ) {
        self.requestID = requestID
        self.sourceID = sourceID
        self.clientID = clientID
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case sourceID = "source_id"
        case clientID = "client_id"
    }
}

/// SPEC §6.5.4 service.set_accepting params (§5.4)
public struct ServiceSetAcceptingParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var accepting: Bool

    public init(
        requestID: String? = nil,
        accepting: Bool
    ) {
        self.requestID = requestID
        self.accepting = accepting
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case accepting
    }
}

/// SPEC §6.5.4 settings.get result
public struct SettingsResult: Codable, Sendable, Equatable {
    public var settings: Settings

    public init(
        settings: Settings
    ) {
        self.settings = settings
    }

    enum CodingKeys: String, CodingKey {
        case settings
    }
}

/// SPEC §6.5.4 settings.patch params (§14.2)
public struct SettingsPatchParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var changes: Settings

    public init(
        requestID: String? = nil,
        changes: Settings
    ) {
        self.requestID = requestID
        self.changes = changes
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case changes
    }
}

/// SPEC §6.5.4 settings.patch result
public struct SettingsPatchResult: Codable, Sendable, Equatable {
    public var settings: Settings
    public var cursor: Int

    public init(
        settings: Settings,
        cursor: Int
    ) {
        self.settings = settings
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case settings
        case cursor
    }
}

/// SPEC §6.5.4 feishu.configure params (§9.4.1); absent app_secret means unchanged
public struct FeishuConfigureParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var appID: String
    @Omittable public var appSecret: String?

    public init(
        requestID: String? = nil,
        appID: String,
        appSecret: String? = nil
    ) {
        self.requestID = requestID
        self.appID = appID
        self.appSecret = appSecret
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case appID = "app_id"
        case appSecret = "app_secret"
    }
}

/// SPEC §6.5.4 feishu.test result (§9.4.3)
public struct FeishuTestResult: Codable, Sendable, Equatable {
    public var ok: Bool
    @Omittable public var latencyMs: Int?
    public var message: String

    public init(
        ok: Bool,
        latencyMs: Int? = nil,
        message: String
    ) {
        self.ok = ok
        self.latencyMs = latencyMs
        self.message = message
    }

    enum CodingKeys: String, CodingKey {
        case ok
        case latencyMs = "latency_ms"
        case message
    }
}

/// SPEC §6.5.4 feishu.pause params
public struct FeishuPauseParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var paused: Bool

    public init(
        requestID: String? = nil,
        paused: Bool
    ) {
        self.requestID = requestID
        self.paused = paused
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case paused
    }
}

/// SPEC §6.5.4 feishu.confirm_owner params (§9.4.2)
public struct FeishuConfirmOwnerParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var openID: String
    public var accept: Bool

    public init(
        requestID: String? = nil,
        openID: String,
        accept: Bool
    ) {
        self.requestID = requestID
        self.openID = openID
        self.accept = accept
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case openID = "open_id"
        case accept
    }
}

/// SPEC §6.5.4 sources.pause params (§9.3)
public struct SourcesPauseParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var sourceID: String
    public var paused: Bool

    public init(
        requestID: String? = nil,
        sourceID: String,
        paused: Bool
    ) {
        self.requestID = requestID
        self.sourceID = sourceID
        self.paused = paused
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case sourceID = "source_id"
        case paused
    }
}

/// SPEC §6.5.4 sources.remove params
public struct SourceIDParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var sourceID: String

    public init(
        requestID: String? = nil,
        sourceID: String
    ) {
        self.requestID = requestID
        self.sourceID = sourceID
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case sourceID = "source_id"
    }
}

/// SPEC §6.5.4 data.export params (§13.4); cursor is an export chunk cursor
public struct DataExportParams: Codable, Sendable, Equatable {
    @Omittable public var cursor: String?

    public init(
        cursor: String? = nil
    ) {
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case cursor
    }
}

/// SPEC §6.5.4 data.export result
public struct DataExportResult: Codable, Sendable, Equatable {
    public var chunk: String
    @Nullable public var next: String?

    public init(
        chunk: String,
        next: String? = nil
    ) {
        self.chunk = chunk
        self.next = next
    }

    enum CodingKeys: String, CodingKey {
        case chunk
        case next
    }
}

/// SPEC §6.5.4 data.clear params (§13.4); confirm must be `CLEAR`
public struct DataClearParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var confirm: String

    public init(
        requestID: String? = nil,
        confirm: String
    ) {
        self.requestID = requestID
        self.confirm = confirm
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case confirm
    }
}

/// SPEC §6.5.4 debug.test_item params (§10)
public struct DebugTestItemParams: Codable, Sendable, Equatable {
    public var sourceID: String

    public init(
        sourceID: String
    ) {
        self.sourceID = sourceID
    }

    enum CodingKeys: String, CodingKey {
        case sourceID = "source_id"
    }
}

/// SPEC §6.5.4 debug.test_item result
public struct DebugTestItemResult: Codable, Sendable, Equatable {
    public var eligible: [ClientRef]
    public var label: String

    public init(
        eligible: [ClientRef],
        label: String
    ) {
        self.eligible = eligible
        self.label = label
    }

    enum CodingKeys: String, CodingKey {
        case eligible
        case label
    }
}

/// SPEC §6.5.4 log.tail params (limit 1–500)
public struct LogTailParams: Codable, Sendable, Equatable {
    @Omittable public var limit: Int?

    public init(
        limit: Int? = nil
    ) {
        self.limit = limit
    }

    enum CodingKeys: String, CodingKey {
        case limit
    }
}

/// SPEC §6.5.4 log.tail result
public struct LogTailResult: Codable, Sendable, Equatable {
    public var lines: [LogLine]

    public init(
        lines: [LogLine]
    ) {
        self.lines = lines
    }

    enum CodingKeys: String, CodingKey {
        case lines
    }
}

/// SPEC §6.5 method name enum under its spec name. Prefer `MethodName` in client code: a bare
/// `Method` is ambiguous with the Objective-C runtime's `Method` wherever Foundation is imported.
public typealias Method = MethodName

import Foundation
import LoopbackClient
import Testing
@testable import LoopbackApp

// P19 设置窗口：五个分区的文案与状态、连接器操作、待审批、路由图三种操作、测试事项、自登记计数、Skill 复制、
// 设置校验与失败保留、导出拼接与保存、清除确认、全局提示条与来源定位。全部用假发送器和假系统钩子，不碰真实数据。

private enum Fixture {
    static func time(_ seconds: Int) -> Time { Time(Date(timeIntervalSince1970: 1_766_000_000 + Double(seconds))) }
    static let now = time(0)

    static func source(id: String, type: SourceViewType, name: String, letter: String, status: SourceStatus,
                       lastEventAt: Time? = nil, routable: Bool = true, config: JSONObject = [:], feishu: FeishuView? = nil) -> SourceView {
        SourceView(id: id, type: type, displayName: name, letter: letter, status: status.rawValue, statusMessage: "",
                   lastEventAt: lastEventAt, routable: routable, config: config, feishu: feishu)
    }

    static func client(id: String, kind: ClientKind = .agent, name: String, state: ClientViewState = .approved,
                       online: Bool? = true, lastSeen: Time? = now, held: Int = 0, tracked: Int = 0, letter: String = "C") -> ClientView {
        ClientView(id: id, kind: kind, name: name, displayName: name, letter: letter, state: state, online: online, lastSeenAt: lastSeen,
                   heldCount: held, trackedOpenCount: tracked, createdAt: time(-3600), approvedAt: state == .approved ? now : nil)
    }

    static func item(id: ItemID, state: ItemState, holder: String? = nil, executor: String? = nil, updated: Int = 0, resumeState: ItemState? = nil) -> ItemView {
        let ref = holder.map { ClientRef(id: $0, name: $0, displayName: $0, letter: "C", removed: false) }
        let exec = executor.map { ClientRef(id: $0, name: $0, displayName: $0, letter: "C", removed: false) }
        return ItemView(
            id: id, kind: .task, state: state, group: state.group, title: "t", summary: "",
            origin: Origin(sourceID: nil, sourceType: .manual, channelLabel: "手动", senderLabel: nil, url: nil, ref: nil, trust: .owner,
                           contentTrust: .owner, receivedAt: now),
            assignee: nil, holder: ref, executor: exec, round: 1, plan: [], progressText: "", progressAt: nil, progressRev: 0,
            question: nil, reworkFeedback: nil, submissions: [], resume: nil,
            snooze: resumeState.map { SnoozeView(until: nil, option: nil, label: "", resumeState: $0) }, waitOnLabel: nil, alert: nil,
            tracked: false, eligibilityLabel: nil, closeReason: nil, createdAt: now, updatedAt: time(updated), stateEnteredAt: now,
            groupEnteredAt: now, closedAt: nil, version: 1
        )
    }

    static func snapshot(sources: [SourceView], clients: [ClientView], routes: [Route] = [], items: [ItemView] = [],
                         settings: Settings = SettingsDefaults.values, service: ServiceView? = ServiceView(accepting: true, mode: .normal, degradedReason: nil, serverVersion: "1")) -> LoopbackSnapshot {
        LoopbackSnapshot(rev: 1, counts: Counts(need: 0, pending: 0, running: 0, later: 0),
                         items: Dictionary(uniqueKeysWithValues: items.map { ($0.id, $0) }),
                         clients: Dictionary(uniqueKeysWithValues: clients.map { ($0.id, $0) }),
                         sources: Dictionary(uniqueKeysWithValues: sources.map { ($0.id, $0) }), routes: routes, settings: settings,
                         service: service, log: [])
    }

    static let defaults = snapshot(sources: [], clients: [])
}

private actor FakeSender: PopoverCommandSending {
    struct Call: Sendable {
        let method: MethodName
        let data: Data
    }

    private(set) var calls: [Call] = []
    var failures: [MethodName: any Error & Sendable] = [:]
    /// `settings.patch` 失败时带 `details.field`。
    var patchFailureField: String?
    var exportChunks: [String] = ["{\"format\":\"loopback-export\",\"version\":2,\"items\":[", "{\"a\":1}]}"]

    /// 下一次对该方法的调用会挂在 `release` 之前，用来模拟在途请求。
    var holdNext: Set<MethodName> = []
    private var held: [MethodName: CheckedContinuation<Void, Never>] = [:]

    func release(_ method: MethodName) { held.removeValue(forKey: method)?.resume() }
    func isHeld(_ method: MethodName) -> Bool { held[method] != nil }

    func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P, as resultType: R.Type
    ) async throws -> R {
        calls.append(Call(method: method, data: try JSONEncoder().encode(params)))
        if holdNext.contains(method) {
            holdNext.remove(method)
            await withCheckedContinuation { held[method] = $0 }
        }
        if let error = failures[method] { throw error }
        let result: any Encodable
        switch method {
        case .routesAdd, .routesRemove, .serviceSetAccepting:
            result = UndoResult(undoToken: "undo-\(method.rawValue)", cursor: 10)
        case .clientsApprove, .clientsReject, .clientsRemove, .sourcesPause, .sourcesRemove, .feishuPause, .feishuConfigure,
             .feishuUnbind, .feishuConfirmOwner, .foloPause, .dataClear, .itemsUndo:
            result = MutationResult(cursor: 11)
        case .feishuPairingCode:
            result = CodeResult(code: "123456", expiresAt: Fixture.time(600), cursor: 11)
        case .clientsReissue:
            result = CodeResult(code: "654321", expiresAt: Fixture.time(600), cursor: 11)
        case .feishuTest:
            result = FeishuTestResult(ok: true, latencyMs: 42, message: "连接正常 · 延迟 42 ms")
        case .debugTestItem:
            let cindy = ClientRef(id: "cli_cindy", name: "cindy", displayName: "Cindy", letter: "C", removed: false)
            result = DebugTestItemResult(eligible: [cindy], label: "新消息会路由给 Cindy")
        case .settingsPatch:
            let params = try JSONDecoder().decode(SettingsPatchParams.self, from: calls[calls.count - 1].data)
            // 只在 changes 里含目标键时拒绝，模拟整体校验按字段拒绝。
            if let field = patchFailureField, params.changes[field] != nil {
                throw ProtocolError(code: .badRequest, message: "关键词最多 20 个，现在有 21 个", details: [ProtocolError.DetailKey.field: .string(field)])
            }
            var merged = SettingsDefaults.values
            for (key, value) in params.changes { merged[key] = value }
            result = SettingsPatchResult(settings: merged, cursor: 12)
        case .dataExport:
            let params = try JSONDecoder().decode(DataExportParams.self, from: calls[calls.count - 1].data)
            let index = params.cursor.flatMap { Int($0) } ?? 0
            result = DataExportResult(chunk: exportChunks[index], next: index + 1 < exportChunks.count ? String(index + 1) : nil)
        default:
            throw RPCChannelError.cancelled
        }
        return try JSONDecoder().decode(R.self, from: JSONEncoder().encode(result))
    }
}

/// 假的系统钩子：记下复制、提示条动作、保存面板、写文件、Skill 原文与系统通知状态。
@MainActor
private final class Spy {
    var copied: [String] = []
    var toastActions: [AppToast.Action] = []
    var savePanelResult: URL?
    var written: [(text: String, url: URL)] = []
    var skill = "---\nname: loopback-tasks\n---\n正文"
    var skillFails = false
    var openedNotificationSettings = false
    var authorization: SettingsNotificationAuthorization = .unknown

    lazy var hooks: SettingsHooks = SettingsHooks(
        copyText: { [weak self] in self?.copied.append($0) },
        toastAction: { [weak self] in self?.toastActions.append($0) },
        presentSavePanel: { [weak self] _ in self?.savePanelResult },
        writeFile: { [weak self] text, url in
            self?.written.append((text, url))
            try SettingsExportFile.write(text, to: url)
        },
        skillText: { [weak self] in
            guard let self else { return "" }
            if self.skillFails { throw SettingsSkillError.invalid }
            return self.skill
        },
        openNotificationSettings: { [weak self] in self?.openedNotificationSettings = true },
        loadNotificationAuthorization: { [weak self] in self?.authorization ?? .unknown }
    )
}

@Suite("P19 设置窗口")
@MainActor
struct SettingsTests {
    private let sender = FakeSender()
    private let spy = Spy()
    private let toasts = AppToastCenter()

    private func make(_ snapshot: LoopbackSnapshot = Fixture.defaults, now: Date = Fixture.now.date!) -> SettingsController {
        let model = LoopbackModel()
        model.replace(with: snapshot)
        let controller = SettingsController(model: model, toasts: toasts, runner: .init(sender: sender, retryDelays: []),
                                            hooks: spy.hooks, clock: { now }, calendar: calendar)
        toasts.autoDismiss = false
        return controller
    }

    private var calendar: Calendar {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        return calendar
    }

    private func params<T: Decodable>(_ type: T.Type, at index: Int, calls: [FakeSender.Call]) throws -> T {
        try JSONDecoder().decode(T.self, from: calls[index].data)
    }

    /// 等控制器发出的命令结束。
    private func run(_ task: Task<Void, Never>?) async {
        _ = await task?.value
    }

    // MARK: - 连接器

    @Test("连接器画廊：分类、搜索、空态、摘要、状态与动作")
    func gallery() {
        let feishu = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok, lastEventAt: Fixture.time(-120))
        let cli = Fixture.source(id: "src_cli_cli_git", type: .cli, name: "git-log", letter: "G", status: .authFailed)
        let agents = [Fixture.client(id: "cli_cindy", name: "Cindy", held: 1), Fixture.client(id: "cli_pending", name: "Codex", state: .pending)]
        let snapshot = Fixture.snapshot(sources: [feishu, Fixture.source(id: "src_manual", type: .manual, name: "手动记录", letter: "记", status: .ok), cli], clients: agents)
        let all = SettingsConnectorBuilder.gallery(snapshot: snapshot, query: "", category: .all, feishuTesting: false, now: Fixture.now.date!, calendar: calendar)
        #expect(all.connected.map(\.name) == ["飞书", "git-log", "Cindy"])
        #expect(all.connected.map(\.status) == [.connected, .needsReauth, .connected])
        #expect(all.connected.map(\.action) == [.manage, .reauthorize, .manage])
        #expect(all.connected[0].line == "已连接 · 最近事件 2 分钟前")
        #expect(all.connected[1].detail == "最近投递 还没有记录")
        #expect(all.summary == "已连接 3 个 · 1 个需处理")
        #expect(all.available.isEmpty)
        #expect(all.comingSoon.map(\.name) == ["微信", "Slack", "钉钉", "邮件", "提醒事项"])
        #expect(all.comingSoon.allSatisfy { $0.action == .unavailable })
        #expect(all.comingSoon.map(\.detail) == ["把聊天和群里的消息转成事项", "把 @ 和关键词消息转成事项", "接收群聊和待办提醒", "读取需要回复的邮件", "同步系统提醒事项"])

        let executors = SettingsConnectorBuilder.gallery(snapshot: snapshot, query: "", category: .executors, feishuTesting: false, now: Fixture.now.date!, calendar: calendar)
        #expect(executors.connected.map(\.name) == ["Cindy"])
        #expect(executors.comingSoon.isEmpty)
        let mac = SettingsConnectorBuilder.gallery(snapshot: snapshot, query: "", category: .thisMac, feishuTesting: false, now: Fixture.now.date!, calendar: calendar)
        #expect(mac.connected.isEmpty && mac.comingSoon.map(\.name) == ["邮件", "提醒事项"])
        let search = SettingsConnectorBuilder.gallery(snapshot: snapshot, query: " git ", category: .all, feishuTesting: false, now: Fixture.now.date!, calendar: calendar)
        #expect(search.connected.map(\.name) == ["git-log"])
        #expect(search.comingSoon.isEmpty)
        let none = SettingsConnectorBuilder.gallery(snapshot: snapshot, query: "不存在的", category: .all, feishuTesting: false, now: Fixture.now.date!, calendar: calendar)
        #expect(none.isEmpty)
        #expect(SettingsConnectorGallery.emptyTitle == "没有找到匹配的连接器")
        #expect(SettingsConnectorGallery.emptyHint == "换个关键词，或切换分类试试")
        #expect(all.connected[0].accessibilityLabel == "管理 飞书")
    }

    @Test("飞书未配置时在「可添加」区，测试中优先显示，离线智能体的活动行")
    func galleryVariants() {
        let unconfigured = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .unconfigured, routable: false)
        let offline = Fixture.client(id: "cli_cindy", name: "Cindy", online: false, lastSeen: Fixture.time(-300))
        let snapshot = Fixture.snapshot(sources: [unconfigured], clients: [offline])
        let gallery = SettingsConnectorBuilder.gallery(snapshot: snapshot, query: "", category: .all, feishuTesting: false, now: Fixture.now.date!, calendar: calendar)
        #expect(gallery.connected.map(\.detail) == ["离线 · 最近活动 5 分钟前"])
        #expect(gallery.connected.first?.dimmed == true)
        #expect(gallery.available.map(\.action) == [.connect])
        #expect(gallery.available.first?.name == "飞书")
        #expect(gallery.summary == "已连接 1 个")
        let configured = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok)
        let testing = SettingsConnectorBuilder.gallery(snapshot: Fixture.snapshot(sources: [configured], clients: []), query: "", category: .all,
                                                       feishuTesting: true, now: Fixture.now.date!, calendar: calendar)
        #expect(testing.connected.first?.status == .testing)
        for (status, expected): (SourceStatus, SettingsConnectorStatus) in [
            (.ok, .connected), (.paused, .paused), (.authFailed, .needsReauth), (.secretUnavailable, .needsAttention),
            (.error, .needsAttention), (.disconnected, .disconnected)
        ] {
            #expect(SettingsConnectorStatus.from(status, testing: false) == expected)
        }
        #expect(SettingsConnectorStatus.from(.ok, testing: true) == .testing)
        let removed = Fixture.source(id: "src_cli_cli_x", type: .cli, name: "x", letter: "X", status: .removed)
        #expect(SettingsConnectorBuilder.gallery(snapshot: Fixture.snapshot(sources: [removed], clients: []), query: "", category: .all,
                                                 feishuTesting: false, now: Fixture.now.date!, calendar: calendar).connected.isEmpty)
    }

    @Test("AM-041 Folo 卡片：未配置在可添加区，配置后可暂停，定位到独立卡片")
    func foloCard() async throws {
        let unconfigured = Fixture.source(id: sourceIDFolo, type: .folo, name: "Folo", letter: "F", status: .unconfigured, routable: false)
        var gallery = SettingsConnectorBuilder.gallery(snapshot: Fixture.snapshot(sources: [unconfigured], clients: []), query: "", category: .all,
                                                       feishuTesting: false, now: Fixture.now.date!, calendar: calendar)
        #expect(gallery.available.first { $0.id == .folo }?.name == "Folo")
        #expect(gallery.available.first { $0.id == .folo }?.detail == "配置后，收藏会进入研究候选")

        let configured = Fixture.source(id: sourceIDFolo, type: .folo, name: "Folo", letter: "F", status: .ok, lastEventAt: Fixture.time(-120))
        gallery = SettingsConnectorBuilder.gallery(snapshot: Fixture.snapshot(sources: [configured], clients: []), query: "", category: .all,
                                                    feishuTesting: false, now: Fixture.now.date!, calendar: calendar)
        #expect(gallery.connected.map(\.name) == ["Folo"])
        #expect(gallery.connected.first?.action == .manage)
        let c = make(Fixture.snapshot(sources: [configured], clients: []))
        #expect(c.locate(sourceID: sourceIDFolo) == .connectors)
        #expect(c.connectorDetail == .folo)
        #expect(!c.foloCard.paused && !c.foloCard.unconfigured)
        #expect(c.foloCard.lastEvent != "还没有记录")
        await run(c.toggleFoloPaused())
        let calls = await sender.calls
        #expect(calls.map(\.method) == [.foloPause])
        #expect(try params(FoloPauseParams.self, at: 0, calls: calls).paused)
        #expect(c.toasts.current?.text == "已暂停 Folo 同步")
    }

    @Test("飞书卡片：信息、监听设置、未绑定、待确认换绑、O-1 降级帮助文字")
    func feishuCard() {
        var settings = SettingsDefaults.values
        settings[SettingsKey.feishuListenThread] = .bool(true)
        settings[SettingsKey.feishuFavoriteEmoji] = .string("THUMBSUP")
        let source = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok, lastEventAt: Fixture.time(-90),
                                    config: ["bot_name": .string("回环助手"), "tenant_name": .string("示例企业"), "scope_degraded": .bool(true),
                                             "pending_owner_open_id": .string("ou_123"), "pending_owner_label": .string("王小明"), "app_id": .string("cli_app")],
                                    feishu: FeishuView(appID: "cli_app", secretSet: true, botName: "回环助手", tenantName: "示例企业", ownerLabel: nil, pairingActive: true))
        let card = SettingsFeishuCard.make(source: source, values: SettingsValues(raw: settings), testing: false, result: nil,
                                           now: Fixture.now.date!, calendar: calendar)
        #expect(card.status == .connected)
        #expect(card.botName == "回环助手" && card.tenantName == "示例企业")
        #expect(card.ownerLabel == nil)
        #expect(card.pairingActive)
        #expect(card.pendingOwner?.openID == "ou_123")
        #expect(card.pendingOwner?.question == "飞书账号 王小明 想绑定为你，确认吗？")
        #expect(card.scopeSummary == "群聊 · 私聊 · 仅 @我 · 关键词 · 话题回复")
        #expect(card.listen.map(\.title) == ["群聊", "私聊", "仅 @我", "关键词", "话题回复"])
        #expect(card.keywords == "验收, 上线, 紧急" && card.keywordsEnabled)
        #expect(card.favoriteEmoji == "THUMBSUP")
        #expect(card.lastEvent == "1 分钟前")
        #expect(card.appID == "cli_app" && card.secretSet)
        #expect(card.scopeDegraded)
        // 权限清单逐项一行，不再拼成一段，也不带「以开放平台为准」的设计说明（U5）。
        #expect(card.helpLines == ["需要的权限："] + SettingsFeishuCard.requiredPermissions
                                  + [SettingsFeishuCard.reactionNote + "。", SettingsFeishuCard.degradedText + "。"])
        #expect(card.helpLines.count == 9)
        #expect(!card.helpLines.contains { $0.contains("飞书开放平台") })
        #expect(!card.needsReauth && !card.paused)
        #expect(SettingsFeishuCard.unboundText == "还没绑定你的飞书账号")

        let plain = SettingsFeishuCard.make(source: Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .authFailed),
                                            values: SettingsValues(raw: SettingsDefaults.values), testing: false, result: nil, now: Fixture.now.date!, calendar: calendar)
        #expect(plain.pendingOwner == nil)
        #expect(plain.helpLines.count == 1 + SettingsFeishuCard.requiredPermissions.count + 1)
        #expect(plain.helpLines.last == SettingsFeishuCard.reactionNote + "。")
        #expect(plain.needsReauth)
        #expect(plain.scopeSummary == "群聊 · 私聊 · 仅 @我 · 关键词")
        #expect(SettingsEmoji.title(for: "Fire") == "🔥 火")
        #expect(SettingsEmoji.title(for: "Fire") == SettingsEmoji.options[0].title)
        #expect(SettingsEmoji.options(including: "OnIt").last?.type == "OnIt")
    }

    @Test("飞书卡片操作：保存凭据、测试连接、配对码、换绑确认、解绑、暂停同步")
    func feishuActions() async throws {
        var config: JSONObject = ["secret_set": .bool(true), "app_id": .string("cli_app"), "pending_owner_open_id": .string("ou_9"),
                                  "pending_owner_label": .string("李雷")]
        config["pairing_active"] = .bool(false)
        let source = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .authFailed, config: config)
        let c = make(Fixture.snapshot(sources: [source], clients: []))
        c.open(.feishu)
        #expect(c.connectorDetail == .feishu)
        #expect(c.feishuAppIDDraft == "cli_app" && c.feishuSecretDraft == "")
        #expect(c.feishuCard.needsReauth)

        c.feishuAppIDDraft = "  "
        #expect(c.saveFeishuCredentials() == nil)
        #expect(c.feishuCredentialsError == "请填写 App ID")
        #expect(await sender.calls.isEmpty)
        c.feishuAppIDDraft = "cli_app"
        c.feishuSecretDraft = "s3cret\n"
        #expect(c.saveFeishuCredentials() == nil)
        #expect(c.feishuCredentialsError == "App Secret 无效")
        #expect(await sender.calls.isEmpty)
        c.feishuSecretDraft = " s3cret "
        await run(c.saveFeishuCredentials())
        var calls = await sender.calls
        #expect(calls.map(\.method) == [.feishuConfigure])
        let configure = try params(FeishuConfigureParams.self, at: 0, calls: calls)
        #expect(configure.appID == "cli_app" && configure.appSecret == "s3cret")
        #expect(configure.requestID?.isEmpty == false)
        #expect(c.feishuSecretDraft == "")
        // 结果只留在卡片页脚，不再另弹一份重复的提示条（U14）。
        #expect(c.toasts.current == nil)
        #expect(c.feishuResult == SettingsFeishuResult(ok: true, text: "凭据已保存，正在连接飞书"))

        // Secret 留空：不修改。
        await run(c.saveFeishuCredentials())
        calls = await sender.calls
        #expect(try params(FeishuConfigureParams.self, at: 1, calls: calls).appSecret == nil)

        // 测试连接。
        await run(c.testFeishu())
        calls = await sender.calls
        #expect(calls.last?.method == .feishuTest)
        #expect(!c.feishuTesting)
        #expect(c.feishuResult == SettingsFeishuResult(ok: true, text: "连接正常 · 延迟 42 ms"))

        // 配对码、换绑、解绑、暂停。
        await run(c.showPairingCode())
        #expect(c.pairing?.code == "123456")
        #expect(SettingsPairingCode.hint.contains("10 分钟"))
        await run(c.decidePendingOwner(accept: true))
        calls = await sender.calls
        let confirm = try params(FeishuConfirmOwnerParams.self, at: calls.count - 1, calls: calls)
        #expect(confirm.openID == "ou_9" && confirm.accept)
        #expect(c.toasts.current?.text == "已绑定：李雷")
        await run(c.unbindFeishu())
        #expect(c.pairing == nil)
        #expect(c.toasts.current?.text == "已解除飞书账号绑定")
        await run(c.toggleFeishuPaused())
        calls = await sender.calls
        #expect(calls.map(\.method) == [.feishuConfigure, .feishuConfigure, .feishuTest, .feishuPairingCode, .feishuConfirmOwner, .feishuUnbind, .feishuPause])
        #expect(try params(FeishuPauseParams.self, at: 6, calls: calls).paused)
        #expect(c.toasts.current?.text == "已暂停飞书同步")
    }

    @Test("监听设置与关键词：开关只发改动的键，关键词不合法保留输入，服务端拒绝时保留草稿并指出字段")
    func listenSettings() async throws {
        let source = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok)
        let c = make(Fixture.snapshot(sources: [source], clients: []))
        c.open(.feishu)
        await run(c.toggle(SettingsSwitchItem(key: SettingsKey.feishuListenThread, title: "话题回复", subtitle: nil, isOn: false), to: true))
        #expect(c.values.bool(SettingsKey.feishuListenThread))
        var calls = await sender.calls
        #expect(calls.map(\.method) == [.settingsPatch])
        let patch = try params(SettingsPatchParams.self, at: 0, calls: calls)
        #expect(patch.changes == [SettingsKey.feishuListenThread: .bool(true)])
        #expect(patch.requestID?.isEmpty == false)
        #expect(c.settingsError == nil)

        c.keywordsDraft = Array(repeating: "词", count: 21).joined(separator: ",")
        c.submitKeywords()
        #expect(c.keywordsError == "关键词最多 20 个，现在有 21 个")
        #expect(await sender.calls.count == 1)
        c.keywordsDraft = "验收，上线, 紧急"
        await sender.setPatchFailureField(SettingsKey.feishuKeywords)
        await run(c.submitKeywords())
        #expect(c.keywordsError == "关键词：关键词最多 20 个，现在有 21 个")
        #expect(c.keywordsDraft == "验收，上线, 紧急")
        calls = await sender.calls
        #expect(try params(SettingsPatchParams.self, at: 1, calls: calls).changes[SettingsKey.feishuKeywords] == .string("验收，上线, 紧急"))
        await sender.setPatchFailureField(nil)
        await run(c.submitKeywords())
        #expect(c.keywordsError == nil)
        #expect(c.values.string(SettingsKey.feishuKeywords) == "验收，上线, 紧急")
        #expect(SettingsValidation.splitKeywords("a, b，c,,") == ["a", "b", "c"])
        let long = String(repeating: "字", count: 21)
        #expect(SettingsValidation.keywordsError(long) == "关键词「\(long)」有 21 个字符，每个最多 20 个")
        await run(c.setFavoriteEmoji("Fire"))
        calls = await sender.calls
        #expect(calls.last?.method == .settingsPatch)
        #expect(try params(SettingsPatchParams.self, at: calls.count - 1, calls: calls).changes == [SettingsKey.feishuFavoriteEmoji: .string("Fire")])
    }

    @Test("命令行来源详情：暂停、恢复、移除记录走 sources.*")
    func cliSource() async throws {
        let source = Fixture.source(id: "src_cli_cli_git", type: .cli, name: "git-log", letter: "G", status: .ok, lastEventAt: Fixture.time(-3600))
        let client = Fixture.client(id: "cli_git", kind: .source, name: "git-log", letter: "G")
        let c = make(Fixture.snapshot(sources: [source], clients: [client]))
        #expect(c.locate(sourceID: "src_cli_cli_git") == .connectors)
        #expect(c.connectorDetail == .cli(sourceID: "src_cli_cli_git", clientID: "cli_git"))
        let detail = try #require(c.cliDetail)
        #expect(detail.lastDelivery == "1 小时前" && !detail.paused)
        await run(c.toggleCLIPaused(detail))
        var calls = await sender.calls
        #expect(calls.map(\.method) == [.sourcesPause])
        #expect(try params(SourcesPauseParams.self, at: 0, calls: calls).paused)
        #expect(c.toasts.current?.text == "已暂停同步")
        c.askRemoveCLISource(detail)
        #expect(c.confirm == SettingsConfirm.removeClient(clientID: "cli_git"))
        await run(c.confirmRemoveClient())
        calls = await sender.calls
        #expect(calls.map(\.method) == [.sourcesPause, .sourcesRemove])
        let remove = try params(SourceIDParams.self, at: 1, calls: calls)
        #expect(remove.sourceID == "src_cli_cli_git")
        #expect(c.toasts.current?.text == "已移除 git-log 的记录")
        #expect(c.connectorDetail == nil)
    }

    // MARK: - 智能体接入

    @Test("待批准：名字、类型、首次出现时间，同意与拒绝")
    func approvals() async throws {
        let pending = [Fixture.client(id: "cli_new", name: "codex", state: .pending, online: nil, lastSeen: nil, letter: "Cx"),
                       Fixture.client(id: "cli_tool", kind: .source, name: "deploy", state: .pending, letter: "D")]
        let c = make(Fixture.snapshot(sources: [], clients: pending))
        #expect(c.pendingApprovals.map(\.kindLabel) == ["智能体", "命令行来源"])
        #expect(c.pendingApprovals.first?.firstSeen == "首次出现 1 小时前")
        await run(c.approve("cli_new"))
        await run(c.reject("cli_tool"))
        let calls = await sender.calls
        #expect(calls.map(\.method) == [.clientsApprove, .clientsReject])
        #expect(try params(ClientIDParams.self, at: 1, calls: calls).clientID == "cli_tool")
        #expect(c.toasts.current?.text == "已拒绝 deploy 接入")
    }

    @Test("A-10 路由图：点两端、拖拽、键盘空格三种方式都能建线与删线，点线删除")
    func routeGraphCommands() async throws {
        let feishu = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok)
        let manual = Fixture.source(id: "src_manual", type: .manual, name: "手动记录", letter: "记", status: .ok)
        let cindy = Fixture.client(id: "cli_cindy", name: "Cindy")
        let c = make(Fixture.snapshot(sources: [feishu, manual], clients: [cindy]))
        #expect(c.routeSources.map(\.name) == ["手动记录", "飞书"])
        #expect(c.routeAgents.map(\.name) == ["Cindy"])

        // 方式 2：先点一个端点，再点另一侧的端点。
        #expect(c.endpointTapped(.source("src_feishu")) == nil)
        #expect(c.routeGraph.isSelected(.source("src_feishu")))
        #expect(await sender.calls.isEmpty)
        await run(c.endpointTapped(.agent("cli_cindy")))
        var calls = await sender.calls
        #expect(calls.map(\.method) == [.routesAdd])
        let add = try params(RouteParams.self, at: 0, calls: calls)
        #expect(add.sourceID == "src_feishu" && add.clientID == "cli_cindy")
        #expect(c.toasts.current?.text == "「飞书」的事件会路由给 Cindy")
        #expect(c.toasts.current?.action == .undo(token: "undo-routes.add"))
        #expect(c.routeGraph.selected == nil)
        // 模型随后同步：连线存在。
        c.model.apply(event: .routesChanged(.init(routes: [Route(sourceID: "src_feishu", clientID: "cli_cindy")])), seq: 2)
        c.modelDidChange()
        #expect(c.routeGraph.hasRoute(sourceID: "src_feishu", clientID: "cli_cindy"))

        // 已存在的连线再连一次视为删除。
        await run(c.endpointTapped(.agent("cli_cindy")))
        await run(c.endpointTapped(.source("src_feishu")))
        calls = await sender.calls
        #expect(calls.map(\.method) == [.routesAdd, .routesRemove])
        #expect(c.toasts.current?.text == "已移除路由")
        #expect(c.toasts.current?.action == .undo(token: "undo-routes.remove"))

        // 方式 1：拖拽到另一侧端点。
        await run(c.endpointDragEnded(from: .source("src_manual"), to: .agent("cli_cindy"), distance: 40))
        calls = await sender.calls
        #expect(calls.count == 3 && calls[2].method == .routesAdd)
        #expect(try params(RouteParams.self, at: 2, calls: calls).sourceID == "src_manual")
        // 移动不到 5pt 视为点击：只选中，不发命令。
        #expect(c.endpointDragEnded(from: .source("src_manual"), to: .agent("cli_cindy"), distance: 3) == nil)
        #expect(c.routeGraph.selected == .source("src_manual"))
        #expect(await sender.calls.count == 3)
        // 拖到空白处：只选中起点。
        #expect(c.endpointDragEnded(from: .source("src_manual"), to: nil, distance: 40) == nil)
        #expect(c.routeGraph.selected == .source("src_manual"))
        #expect(await sender.calls.count == 3)

        // 方式 3：键盘空格序列（与点击走同一个入口）：先空格选来源，再到另一侧空格完成。
        c.clearRouteSelection()
        #expect(c.endpointTapped(.source("src_manual")) == nil)
        #expect(c.routeGraph.selected == .source("src_manual"))
        await run(c.endpointTapped(.agent("cli_cindy")))
        calls = await sender.calls
        #expect(calls.count == 4 && calls[3].method == .routesAdd)
        #expect(try params(RouteParams.self, at: 3, calls: calls).sourceID == "src_manual")

        // 点线删除；不存在的线不作操作。
        c.model.apply(event: .routesChanged(.init(routes: [Route(sourceID: "src_manual", clientID: "cli_cindy")])), seq: 3)
        c.modelDidChange()
        await run(c.routeLineTapped(sourceID: "src_manual", clientID: "cli_cindy"))
        calls = await sender.calls
        #expect(calls.count == 5 && calls[4].method == .routesRemove)
        #expect(c.toasts.current?.text == "已移除路由")
        #expect(c.routeLineTapped(sourceID: "src_manual", clientID: "cli_other") == nil)
        #expect(await sender.calls.count == 5)
    }

    @Test("A-10 路由图状态机：同侧改选、同点取消、另一侧建线或删线")
    func routeGraphState() {
        var graph = SettingsRouteGraph(routes: [Route(sourceID: "src_feishu", clientID: "cli_cindy")])
        #expect(graph.tap(.source("src_manual")) == .selected(.source("src_manual")))
        #expect(graph.tap(.source("src_feishu")) == .selected(.source("src_feishu")))
        #expect(graph.tap(.source("src_feishu")) == .deselected)
        #expect(graph.selected == nil)
        #expect(graph.tap(.agent("cli_cindy")) == .selected(.agent("cli_cindy")))
        #expect(graph.tap(.source("src_feishu")) == .disconnect(sourceID: "src_feishu", clientID: "cli_cindy"))
        #expect(graph.tap(.agent("cli_cindy")) == .selected(.agent("cli_cindy")))
        #expect(graph.tap(.source("src_manual")) == .connect(sourceID: "src_manual", clientID: "cli_cindy"))
        #expect(graph.tapRoute("src_feishu", "cli_cindy") == .disconnect(sourceID: "src_feishu", clientID: "cli_cindy"))
        #expect(graph.tapRoute("src_feishu", "cli_other") == .none)
        // 从智能体端拖到来源端，松开在来源端点上。
        #expect(graph.dragEnded(from: .agent("cli_cindy"), to: .source("src_manual"), distance: 10) == .connect(sourceID: "src_manual", clientID: "cli_cindy"))
        // 松开在同一侧：只选中。
        #expect(graph.dragEnded(from: .agent("cli_cindy"), to: .agent("cli_other"), distance: 10) == .selected(.agent("cli_cindy")))
        #expect(graph.selected == .agent("cli_cindy"))
        // 不满 5pt 的拖动当作点击。
        #expect(graph.dragEnded(from: .agent("cli_cindy"), to: nil, distance: 4.9) == .deselected)
        #expect(SettingsRouteGraph.clickTolerance == 5)
        #expect(SettingsRouteGraph.addedToast(source: "飞书", agent: "Cindy") == "「飞书」的事件会路由给 Cindy")
        #expect(SettingsRouteGraph.removedToast == "已移除路由")
        graph.startFlash(sourceID: "src_manual", clientIDs: ["cli_cindy"], now: Fixture.now.date!)
        #expect(graph.flash?.isActive(at: Fixture.now.date!.addingTimeInterval(1)) == true)
        #expect(graph.flash?.isActive(at: Fixture.now.date!.addingTimeInterval(2)) == false)
        graph.expireFlash(at: Fixture.now.date!.addingTimeInterval(2))
        #expect(graph.flash == nil)
    }

    @Test("路由图左右两栏：来源顺序与可路由性，智能体状态行，端点与头像的无障碍标签")
    func routeColumns() {
        let unconfigured = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .unconfigured, routable: false)
        let manual = Fixture.source(id: "src_manual", type: .manual, name: "手动记录", letter: "记", status: .ok)
        let git = Fixture.source(id: "src_cli_cli_git", type: .cli, name: "git-log", letter: "G", status: .ok)
        let zed = Fixture.source(id: "src_cli_cli_zed", type: .cli, name: "zed", letter: "Z", status: .ok)
        let busy = Fixture.client(id: "cli_cindy", name: "Cindy", lastSeen: Fixture.time(-300), held: 2)
        let idle = Fixture.client(id: "cli_codex", name: "Codex", online: false, lastSeen: nil)
        let items = [Fixture.item(id: "task_1", state: .inProgress, holder: "cli_cindy"),
                     Fixture.item(id: "task_2", state: .snoozed, holder: "cli_cindy", resumeState: .waitingInput)]
        let snapshot = Fixture.snapshot(sources: [unconfigured, manual, git, zed], clients: [busy, idle, Fixture.client(id: "cli_p", name: "P", state: .pending)], items: items)
        let sources = SettingsRouteBuilder.sources(snapshot)
        let sourceNames = sources.map { $0.name }
        #expect(sourceNames == ["手动记录", "git-log", "zed"])
        #expect(sources[1].clientID == "cli_git")
        #expect(sources[0].clientID == nil)
        let agents = SettingsRouteBuilder.agents(snapshot: snapshot, now: Fixture.now.date!, calendar: calendar)
        let agentNames = agents.map { $0.name }
        #expect(agentNames == ["Cindy", "Codex"])
        #expect(agents[0].statusLine == "处理中 · 2 件事项 · 最近活动 5 分钟前")
        #expect(agents[1].statusLine == "离线 · 最近活动 还没有记录")
        #expect(!agents[1].online)
        #expect(agents[0].accessibilityLabel == "Cindy，处理中 · 2 件事项 · 最近活动 5 分钟前")
        #expect(SettingsAccessibility.testItem(from: "手动记录") == "发一条来自 手动记录 的测试事项")
        #expect(SettingsAccessibility.sourcePort("飞书") == "从 飞书 拉线，到智能体")
        #expect(SettingsAccessibility.agentPort("Cindy") == "从来源拉线到 Cindy")
        #expect(SettingsAccessibility.deleteRoute("飞书", "Cindy") == "断开 飞书 到 Cindy 的路由")
    }

    @Test("发一条测试事项：只算资格，高亮有资格的线，提示三选一")
    func testItem() async throws {
        let manual = Fixture.source(id: "src_manual", type: .manual, name: "手动记录", letter: "记", status: .ok)
        let feishu = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok)
        let c = make(Fixture.snapshot(sources: [manual, feishu], clients: [Fixture.client(id: "cli_cindy", name: "Cindy")]))
        await run(c.sendTestItem(c.routeSources[1]))
        let calls = await sender.calls
        #expect(calls.map(\.method) == [.debugTestItem])
        #expect(try params(DebugTestItemParams.self, at: 0, calls: calls).sourceID == "src_feishu")
        #expect(c.toasts.current?.text == "新消息会路由给 Cindy")
        #expect(c.routeGraph.flash?.sourceID == "src_feishu")
        #expect(c.routeGraph.flash?.clientIDs == ["cli_cindy"])
        let cindy = ClientRef(id: "cli_cindy", name: "cindy", displayName: "Cindy", letter: "C", removed: false)
        #expect(SettingsRouteBuilder.testToast(label: "", eligible: [cindy], source: c.routeSources[0], snapshot: c.snapshot) == "新消息会路由给 Cindy")
        #expect(SettingsRouteBuilder.testToast(label: "", eligible: [], source: c.routeSources[0], snapshot: c.snapshot) == "这个来源没有指定路由，任一智能体都可领取")
        #expect(SettingsRouteBuilder.testToast(label: "", eligible: [], source: c.routeSources[1], snapshot: c.snapshot) == "这个来源没有指定路由，消息会等你指派")
    }

    @Test("智能体详情条：事项计数、移除确认文案、查看任务、重新发放凭据、移除记录")
    func agentStrip() async throws {
        let cindy = Fixture.client(id: "cli_cindy", name: "Cindy", lastSeen: Fixture.time(-60), held: 3, tracked: 2)
        let items = [Fixture.item(id: "task_1", state: .inProgress, holder: "cli_cindy", updated: 10),
                     Fixture.item(id: "task_2", state: .waitingInput, holder: "cli_cindy", updated: 20),
                     Fixture.item(id: "task_3", state: .awaitingReview, holder: "cli_cindy", updated: 30),
                     Fixture.item(id: "task_4", state: .snoozed, holder: "cli_cindy", updated: 5, resumeState: .inProgress),
                     Fixture.item(id: "task_5", state: .pending, holder: nil, executor: "cli_cindy", updated: 1)]
        let c = make(Fixture.snapshot(sources: [], clients: [cindy], items: items))
        c.selectAgent("cli_cindy")
        let strip = try #require(c.selectedAgentStrip)
        #expect(strip.unsubmittedCount == 3)
        #expect(strip.removeTitle == "移除 Cindy 的记录？")
        #expect(strip.removeMessage == "它名下 3 件未提交的任务会回到待领取。")
        #expect(strip.firstItemID == "task_3")
        c.open(.agent(clientID: "cli_cindy"))
        #expect(c.agentDetail?.trackedOpenCount == 2)
        #expect(c.agentDetail?.statusText == "在线")
        await run(c.viewTasks())
        #expect(spy.toastActions == [.view("task_3")])
        await run(c.reissueCredentials())
        var calls = await sender.calls
        #expect(calls.map(\.method) == [.clientsReissue])
        #expect(c.reissueCode?.code == "654321")
        #expect(c.reissueCode?.command == "~/.local/bin/loopbackctl register --agent Cindy --code 654321 --wait 300")
        c.copyReissueCommand()
        #expect(spy.copied.last == c.reissueCode?.command)
        #expect(c.toasts.current?.text == "已复制接入命令")
        c.askRemoveSelectedAgent()
        #expect(c.confirm == SettingsConfirm.removeClient(clientID: "cli_cindy"))
        await run(c.confirmRemoveClient())
        calls = await sender.calls
        #expect(calls.map(\.method) == [.clientsReissue, .clientsRemove])
        #expect(c.toasts.current?.text == "已移除 Cindy 的记录")
        #expect(c.selectedAgentID == nil && c.connectorDetail == nil)

        // 没有任务时提示。
        let idle = make(Fixture.snapshot(sources: [], clients: [Fixture.client(id: "cli_codex", name: "Codex")]))
        idle.selectAgent("cli_codex")
        #expect(idle.selectedAgentStrip?.removeMessage == "只移除这条接入记录，不影响任何任务。")
        idle.viewTasks()
        #expect(idle.toasts.current?.text == "Codex 当前没有任务")
    }

    @Test("本地任务服务开关：暂停与恢复都带撤销，失败时撤回乐观值")
    func serviceToggle() async throws {
        let c = make(Fixture.snapshot(sources: [], clients: [], service: ServiceView(accepting: true, mode: .normal, degradedReason: nil, serverVersion: "1")))
        let row = c.serviceRow
        #expect(row.available && row.accepting && row.statusText == "运行中" && row.subtitle == nil)
        await run(c.setAccepting(false))
        #expect(c.serviceRow.statusText == "已暂停领取")
        #expect(c.serviceRow.subtitle == "已暂停领取，正在进行的任务不受影响")
        var calls = await sender.calls
        #expect(calls.map(\.method) == [.serviceSetAccepting])
        #expect(try params(ServiceSetAcceptingParams.self, at: 0, calls: calls).accepting == false)
        #expect(c.toasts.current?.text == "本地任务服务已暂停领取")
        #expect(c.toasts.current?.action == .undo(token: "undo-service.set_accepting"))
        c.model.apply(event: .serviceChanged(.init(service: ServiceView(accepting: false, mode: .normal, degradedReason: nil, serverVersion: "1"))), seq: 2)
        c.modelDidChange()
        #expect(c.overrides.isEmpty)
        await sender.setFailure(.serviceSetAccepting, error: ProtocolError(code: .internal, message: "boom"))
        await run(c.setAccepting(true))
        calls = await sender.calls
        #expect(calls.count == 2)
        #expect(c.overrides.isEmpty)
        #expect(c.serviceRow.accepting == false)
        #expect(c.toasts.current?.text == "操作未完成：boom")
        let offline = make(Fixture.snapshot(sources: [], clients: [], service: nil))
        #expect(!offline.serviceRow.available)
        #expect(offline.serviceRow.statusText == "等待连接")
        #expect(offline.setAccepting(false) == nil)
        #expect(await sender.calls.count == 2)
    }

    @Test("接入 Skill：复制完整原文并提示，读取失败时提示")
    func skillCopy() async throws {
        let c = make()
        c.copySkill()
        #expect(spy.copied == [spy.skill])
        #expect(c.toasts.current?.text == "已复制 Skill「回环任务」")
        spy.skillFails = true
        c.copySkill()
        #expect(c.toasts.current?.text == "无法读取 Skill 原文")
        #expect(SettingsSkillRow.cliPath == "~/.local/bin/loopbackctl")
        #expect(SettingsSkillRow.trustBoundary.contains("同一个 macOS 用户"))
        #expect(SettingsSkillRow.subtitle == "让智能体领取、汇报和提交任务；完成后只会进入「等待验收」")
    }

    // MARK: - 生成规则、通知、数据与隐私

    @Test("生成规则：四个开关加固定开启项，收藏副标题带表情")
    func rulesPage() {
        var settings = SettingsDefaults.values
        settings[SettingsKey.rulesQuietGroup] = .bool(false)
        let items = SettingsRulesPage.items(SettingsValues(raw: settings))
        #expect(items.map(\.title) == ["@我时创建事项", "手动收藏时创建", "Cindy / Orca 任务自动创建", "普通群消息只保留来源，不提醒", "任务完成后必须进入「需要我验收」"])
        #expect(items.map(\.subtitle) == ["在飞书里被 @，自动记成一件待闭环的事", "给消息加 🔥 火，或转发给机器人，就把它变成事项",
                                          "智能体登记的交付型任务会自动出现在「进行中」", "不创建事项，也不打扰你，需要时仍能回溯来源", nil])
        #expect(items.map(\.isOn) == [true, true, true, false, true])
        #expect(items[4].locked && !items[4].enabled)
        #expect(items.dropLast().allSatisfy { $0.enabled })
    }

    @Test("通知：等待回复置灰，免打扰与摘要的附属控件只在开启时出现，开始结束不能相同")
    func notificationsPage() async throws {
        var settings = SettingsDefaults.values
        settings[SettingsKey.notifyDND] = .bool(false)
        settings[SettingsKey.notifyDigest] = .bool(true)
        let page = SettingsNotificationsPage.make(SettingsValues(raw: settings))
        #expect(page.events.map(\.title) == ["任务完成需要验收时通知", "Agent 需要补充信息时通知", "执行失败或阻塞时通知", "等待的人回复时通知", "稍后提醒到期时通知"])
        let reply = page.events[3]
        #expect(!reply.enabled && !reply.isOn && reply.subtitle == "当前版本暂不支持自动检测对方回复")
        #expect(page.schedule[0].control == .none)
        #expect(page.schedule[0].subtitle == "免打扰期间，事项仍会记录，只是不弹出通知")
        #expect(page.schedule[1].control == .digestFrequency("daily_18"))
        #expect(page.schedule[2].subtitle == nil)
        let on = SettingsNotificationsPage.make(SettingsValues(raw: SettingsDefaults.values))
        #expect(on.schedule[0].control == .dndTimes(from: "22:00", to: "08:00"))
        #expect(on.schedule[1].control == .none)

        let c = make(Fixture.snapshot(sources: [], clients: [], settings: settings))
        c.setDND(from: "08:00", to: "08:00")
        #expect(c.settingsError == "免打扰的开始和结束时间不能相同")
        #expect(await sender.calls.isEmpty)
        await run(c.setDNDFrom(SettingsClock.date(from: "21:30", calendar: calendar)))
        var calls = await sender.calls
        #expect(calls.map(\.method) == [.settingsPatch])
        let patch = try params(SettingsPatchParams.self, at: 0, calls: calls)
        #expect(patch.changes == [SettingsKey.notifyDNDFrom: .string("21:30"), SettingsKey.notifyDNDTo: .string("08:00")])
        #expect(SettingsClock.text(from: SettingsClock.date(from: "07:05", calendar: calendar), calendar: calendar) == "07:05")
        #expect(SettingsValidation.isValidClock("24:00") == false && SettingsValidation.isValidClock("7:00") == false)
        await run(c.setDigestFrequency(.hourly))
        await run(c.setRetention(.forever))
        calls = await sender.calls
        #expect(calls.count == 3)
        #expect(try params(SettingsPatchParams.self, at: 2, calls: calls).changes == [SettingsKey.privacyRetention: .string("forever")])
        #expect(SettingsDigestFrequency.hourly.title == "每小时" && SettingsDigestFrequency.daily18.title == "每天 18:00")
        #expect(SettingsRetention.allCases.map(\.title) == ["7 天", "30 天", "90 天", "永久"])
        #expect(SettingsAccessibility.dndStart == "免打扰开始时间" && SettingsAccessibility.digestFrequency == "摘要频率")
        c.notificationAuthorization = .denied
        #expect(SettingsNotificationsPage.systemOffTitle == "系统通知已关闭")
        #expect(SettingsNotificationsPage.systemOffButton == "打开系统设置")
        c.notificationAuthorization = .requestFailed
        #expect(SettingsNotificationsPage.requestFailedTitle == "无法请求通知权限")
        #expect(SettingsNotificationsPage.requestFailedSubtitle.contains("重新打开回环"))
    }

    @Test("数据与隐私：清除确认文案与计数，导出默认文件名")
    func privacyPage() {
        var settings = SettingsDefaults.values
        settings[SettingsKey.privacyRetention] = .string("90d")
        settings[SettingsKey.privacyStoreSummary] = .bool(false)
        let page = SettingsPrivacyPage.make(SettingsValues(raw: settings))
        #expect(page.storeSummary.title == "本地保存消息摘要" && !page.storeSummary.isOn)
        #expect(page.storeSummary.subtitle == "只保存标题与来源摘要，不保存聊天全文")
        #expect(page.retention == "90d")
        #expect(page.clearMessage == "将删除全部事项、已闭环记录、成果文件和数据备份，此操作无法撤销。连接器、智能体和设置会保留。")
        #expect(SettingsPrivacyPage.retentionSubtitle == "到期后，已闭环的事项连同成果文件一起删除")
        let now = Fixture.now.date!
        let parts = calendar.dateComponents([.year, .month, .day], from: now)
        #expect(SettingsPrivacyPage.exportFileName(now: now, calendar: calendar) == String(format: "回环-数据-%04d-%02d-%02d.json", parts.year!, parts.month!, parts.day!))
        #expect(SettingsPrivacyPage.exportFileName(now: now, calendar: calendar).hasSuffix(".json"))
    }

    @Test("导出：分片拼接、写临时目录、取消与失败提示")
    func exportData() async throws {
        let c = make()
        await c.exportData()
        #expect(await sender.calls.isEmpty)
        let url = FileManager.default.temporaryDirectory.appendingPathComponent("p19-export-\(UUID().uuidString).json")
        spy.savePanelResult = url
        await c.exportData()
        #expect(c.toasts.current?.text == "已导出 \(url.lastPathComponent)")
        let calls = await sender.calls
        #expect(calls.map(\.method) == [.dataExport, .dataExport])
        #expect(try params(DataExportParams.self, at: 0, calls: calls).cursor == nil)
        #expect(try params(DataExportParams.self, at: 1, calls: calls).cursor == "1")
        let text = try String(contentsOf: url, encoding: .utf8)
        #expect(text == "{\"format\":\"loopback-export\",\"version\":2,\"items\":[{\"a\":1}]}")
        #expect(!c.exporting)
        await sender.setFailure(.dataExport, error: ProtocolError(code: .storageUnavailable, message: "降级"))
        await c.exportData()
        #expect(c.toasts.current?.text == "导出失败：操作未完成：降级")
        await sender.setFailure(.dataExport, error: nil)
        await sender.setExportChunks(["{\"format\":\"other\"}"])
        await c.exportData()
        #expect(c.toasts.current?.text == "导出失败：导出内容不是一份完整的文档")
    }

    @Test("清除：确认框后以 CLEAR 调用 data.clear")
    func clearData() async throws {
        let c = make()
        c.askClear()
        #expect(c.confirm == SettingsConfirm.clearData)
        #expect(await sender.calls.isEmpty)
        await run(c.confirmClear())
        let calls = await sender.calls
        #expect(calls.map(\.method) == [.dataClear])
        #expect(try params(DataClearParams.self, at: 0, calls: calls).confirm == "CLEAR")
        #expect(c.confirm == nil)
        #expect(c.toasts.current?.text == "已清除全部数据")
    }

    @Test("导出拼接器：多页游标、非法文档与页数上限")
    func assembler() async throws {
        let seen = SettingsCursorRecorder()
        let text = try await SettingsExportAssembler.assemble { cursor in
            seen.cursors.append(cursor)
            return DataExportResult(chunk: cursor == nil ? "{\"format\":\"loopback-export\",\"version\":2,\"a\":" : "1}", next: cursor == nil ? "c1" : nil)
        }
        #expect(seen.cursors == [nil, "c1"])
        #expect(text == "{\"format\":\"loopback-export\",\"version\":2,\"a\":1}")
        #expect(SettingsExportAssembler.isValidDocument(text))
        #expect(SettingsExportAssembler.isValidDocument(#"{"format":"loopback-export","version":3,"research_candidates":[]}"#))
        #expect(!SettingsExportAssembler.isValidDocument(#"{"format":"loopback-export","version":4}"#))
        #expect(!SettingsExportAssembler.isValidDocument("{\"format\":\"x\"}"))
        #expect(!SettingsExportAssembler.isValidDocument("[]"))
        #expect(!SettingsExportAssembler.isValidDocument("{\"format\":\"loopback-export\",\"a\":1}"))
        await #expect(throws: SettingsExportError.invalidDocument) {
            _ = try await SettingsExportAssembler.assemble { _ in DataExportResult(chunk: "nope", next: nil) }
        }
        await #expect(throws: SettingsExportError.tooManyPages) {
            _ = try await SettingsExportAssembler.assemble { cursor in DataExportResult(chunk: "{", next: cursor ?? "x") }
        }
    }

    // MARK: - 定位、提示条、模型同步、系统调用

    @Test("来源定位：飞书、命令行来源、智能体各打开对应卡片，未知来源回到画廊")
    func locate() {
        let feishu = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok)
        let cindy = Fixture.client(id: "cli_cindy", name: "Cindy")
        let c = make(Fixture.snapshot(sources: [feishu], clients: [cindy]))
        #expect(c.locate(sourceID: "src_feishu") == .connectors)
        #expect(c.connectorDetail == .feishu)
        #expect(c.feishuAppIDDraft == feishu.feishu?.appID ?? "")
        #expect(c.locate(sourceID: "cli_cindy") == .connectors)
        #expect(c.connectorDetail == .agent(clientID: "cli_cindy"))
        #expect(c.locate(sourceID: "src_unknown") == .connectors)
        #expect(c.connectorDetail == nil)
        c.open(.feishu)
        c.backToGallery()
        #expect(c.connectorDetail == nil && c.pairing == nil && c.feishuResult == nil)
    }

    @Test("模型同步：乐观覆盖在服务端反映后撤掉，路由与卡片跟随模型，断线时动作不发命令")
    func modelSync() async throws {
        let cindy = Fixture.client(id: "cli_cindy", name: "Cindy")
        let c = make(Fixture.snapshot(sources: [], clients: [cindy]))
        await run(c.toggle(SettingsSwitchItem(key: SettingsKey.notifyReview, title: "任务完成需要验收时通知", subtitle: nil, isOn: true), to: false))
        #expect(c.values.bool(SettingsKey.notifyReview) == false)
        #expect(c.overrides[SettingsKey.notifyReview] == .bool(false))
        c.model.apply(event: .settingsChanged(.init(settings: [SettingsKey.notifyReview: .bool(false)])), seq: 2)
        c.modelDidChange()
        #expect(c.overrides.isEmpty)
        #expect(!c.values.bool(SettingsKey.notifyReview))
        c.model.apply(event: .routesChanged(.init(routes: [Route(sourceID: "src_manual", clientID: "cli_cindy")])), seq: 3)
        c.modelDidChange()
        #expect(c.routeGraph.hasRoute(sourceID: "src_manual", clientID: "cli_cindy"))
        c.model.apply(event: .clientRemoved(.init(clientID: "cli_cindy")), seq: 4)
        c.modelDidChange()
        c.open(.agent(clientID: "cli_cindy"))
        #expect(c.agentDetail == nil)
        c.model.markDisconnected()
        #expect(c.isStale)
        #expect(c.setAccepting(false) == nil)
        c.endpointTapped(.source("src_manual"))
        #expect(c.endpointTapped(.agent("cli_cindy")) == nil)
        c.copySkill()
        #expect(c.toasts.current?.text == SettingsSkillRow.copiedToast)
        #expect(await sender.calls.count == 1)
    }

    @Test("提示条只有一份：路由撤销经 toastAction 执行，查看动作可跨窗口")
    func toasts() async throws {
        let cindy = Fixture.client(id: "cli_cindy", name: "Cindy")
        let c = make(Fixture.snapshot(sources: [], clients: [cindy]))
        c.endpointTapped(.source("src_manual"))
        await run(c.endpointTapped(.agent("cli_cindy")))
        #expect(c.toasts === toasts)
        let action = try #require(c.toasts.current?.action)
        guard case .undo(let token) = action else { Issue.record("应为撤销"); return }
        #expect(token == "undo-routes.add")
        await c.hooks.toastAction(action)
        #expect(spy.toastActions == [.undo(token: "undo-routes.add")])
        #expect(c.toasts.current?.duration == 5)
        c.toasts.show("已暂停同步")
        #expect(c.toasts.current?.text == "已暂停同步" && c.toasts.current?.action == AppToast.Action.none)
        #expect(c.toasts.current?.duration == 2.8)
    }

    @Test("校验与错误文案：HH:MM、App Secret、details.field、通知授权状态")
    func validationAndErrors() {
        #expect(SettingsValidation.isValidClock("00:00") && SettingsValidation.isValidClock("23:59"))
        #expect(SettingsValidation.dndError(from: "22:00", to: "22:00") == "免打扰的开始和结束时间不能相同")
        #expect(SettingsValidation.dndError(from: "22:00", to: "08:00") == nil)
        #expect(SettingsValidation.dndError(from: "2:00", to: "08:00") == "时间格式应为 HH:MM")
        #expect(SettingsValidation.appIDError("") == "请填写 App ID")
        #expect(SettingsValidation.appSecretError(" ok ") == nil)
        #expect(SettingsValidation.appSecretError("a\r\nb") == "App Secret 无效")
        #expect(SettingsValidation.emojiError("Fire") == nil && SettingsValidation.emojiError("") == nil)
        let names = [SettingsKey.feishuKeywords: "关键词"]
        #expect(SettingsErrorText.patchFailure(ProtocolError(code: .badRequest, message: "太长", details: [ProtocolError.DetailKey.field: .string(SettingsKey.feishuKeywords)]), fieldNames: names) == "关键词：太长")
        #expect(SettingsErrorText.patchFailure(ProtocolError(code: .badRequest, message: "太长"), fieldNames: names) == "操作未完成：太长")
        #expect(SettingsErrorText.text(for: ProtocolError(code: .notFound, message: "")) == "操作未完成：记录已不存在")
        #expect(SettingsErrorText.text(for: RPCChannelError.timedOut) == "操作未完成")
        #expect(SettingsNotificationAuthorization.denied != .authorized)
    }

    @Test("真实系统调用：导出写临时目录、读取内嵌 Skill 的子进程路径")
    func liveHelpers() async throws {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("p19-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }
        let file = dir.appendingPathComponent("回环-数据.json")
        try SettingsExportFile.write("{\"format\":\"loopback-export\"}", to: file)
        #expect(try String(contentsOf: file, encoding: .utf8) == "{\"format\":\"loopback-export\"}")
        let script = dir.appendingPathComponent("loopbackctl")
        try "#!/bin/sh\necho '---'\necho 'name: loopback-tasks'\n".write(to: script, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: script.path)
        #expect(try SettingsSkillSource.read(cliPath: script.path) == "---\nname: loopback-tasks\n")
        let missing = dir.appendingPathComponent("missing").path
        #expect(throws: SettingsSkillError.notFound(missing)) {
            _ = try SettingsSkillSource.read(cliPath: missing)
        }
    }
}

private final class SettingsCursorRecorder: @unchecked Sendable {
    var cursors: [String?] = []
}

extension FakeSender {
    func setFailure(_ method: MethodName, error: (any Error & Sendable)?) { if let error { failures[method] = error } else { failures.removeValue(forKey: method) } }
    func setPatchFailureField(_ field: String?) { patchFailureField = field }
    func setExportChunks(_ chunks: [String]) { exportChunks = chunks }
    func setHoldNext(_ methods: Set<MethodName>) { holdNext = methods }
}

// MARK: - P19 独立评审回归：路由图初值、连线命中区域、同意失败不串到设置错误、patch 串行、一次性码过期、
// 未配置飞书卡片、Secret 草稿、只读开关、断线导出、导出版本、端口按键、待批准行的名字与相似提示。

private final class MutableClock: @unchecked Sendable {
    var now: Date
    init(_ now: Date) { self.now = now }
}

@Suite("P19 设置窗口：独立评审回归")
@MainActor
struct SettingsReviewTests {
    private let sender = FakeSender()
    private let spy = Spy()
    private let toasts = AppToastCenter()
    private let clock = MutableClock(Fixture.now.date!)

    private var calendar: Calendar {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        return calendar
    }

    private func make(_ snapshot: LoopbackSnapshot = Fixture.defaults) -> SettingsController {
        let model = LoopbackModel()
        model.replace(with: snapshot)
        let controller = SettingsController(model: model, toasts: toasts, runner: .init(sender: sender, retryDelays: []),
                                            hooks: spy.hooks, clock: { clock.now }, calendar: calendar)
        toasts.autoDismiss = false
        return controller
    }

    private func run(_ task: Task<Void, Never>?) async { _ = await task?.value }

    private func params<T: Decodable>(_ type: T.Type, at index: Int, calls: [FakeSender.Call]) throws -> T {
        try JSONDecoder().decode(T.self, from: calls[index].data)
    }

    /// 让挂起的 Task 跑到下一个挂起点（假发送器不推进时间，在途请求停在 hold 上）。
    private func settled() async {
        for _ in 0..<50 { await Task.yield() }
    }

    @Test("打开窗口时模型里已有路由：路由图直接可用，点线或再连一次都是删除而不是新增")
    func routeGraphInitialSync() async throws {
        let route = Route(sourceID: "src_manual", clientID: "cli_cindy")
        let cindy = Fixture.client(id: "cli_cindy", name: "Cindy")
        let c = make(Fixture.snapshot(sources: [], clients: [cindy], routes: [route]))
        #expect(c.routeGraph.hasRoute(sourceID: "src_manual", clientID: "cli_cindy"))
        await run(c.routeLineTapped(sourceID: "src_manual", clientID: "cli_cindy"))
        var calls = await sender.calls
        #expect(calls.map(\.method) == [.routesRemove])
        #expect(c.toasts.current?.text == "已移除路由")
        c.model.apply(event: .routesChanged(.init(routes: [route])), seq: 2)
        c.modelDidChange()
        c.endpointTapped(.source("src_manual"))
        await run(c.endpointTapped(.agent("cli_cindy")))
        calls = await sender.calls
        #expect(calls.map(\.method) == [.routesRemove, .routesRemove])
    }

    @Test("连线的点击命中区域是 14pt 宽的描边，不是细线围出的面积")
    func lineHitArea() {
        let a = CGPoint(x: 0, y: 0), b = CGPoint(x: 200, y: 100)
        let mid = SettingsWireMath.point(from: a, to: b, t: 0.5)
        // 垂直于弦方向偏 5pt 仍在命中区内；偏 12pt 不在；离线很远的点不在。
        let dx = b.x - a.x, dy = b.y - a.y
        let length = (dx * dx + dy * dy).squareRoot()
        let nx = -dy / length, ny = dx / length
        #expect(SettingsWireMath.hitTest(CGPoint(x: mid.x + nx * 5, y: mid.y + ny * 5), from: a, to: b))
        #expect(!SettingsWireMath.hitTest(CGPoint(x: mid.x + nx * 12, y: mid.y + ny * 12), from: a, to: b))
        #expect(!SettingsWireMath.hitTest(CGPoint(x: 100, y: 80), from: a, to: b))
        let box = SettingsWireMath.hitPath(from: a, to: b).boundingRect
        #expect(box.height >= 100 + SettingsWireMath.hitLineWidth - 1)
        #expect(box.width >= 200 + SettingsWireMath.hitLineWidth - 1)
        // 水平线：上方 6pt 命中，上方 9pt 不命中。
        #expect(SettingsWireMath.hitTest(CGPoint(x: 60, y: -6), from: CGPoint(x: 0, y: 0), to: CGPoint(x: 120, y: 0)))
        #expect(!SettingsWireMath.hitTest(CGPoint(x: 60, y: -9), from: CGPoint(x: 0, y: 0), to: CGPoint(x: 120, y: 0)))
    }

    @Test("同意接入因显示名重复被拒：提示点名那个客户端，不写进其他分区的设置错误")
    func approvalFailure() async throws {
        let cindy = Fixture.client(id: "cli_cindy", name: "cindy")
        let pending = Fixture.client(id: "cli_new", name: "cindy", state: .pending, online: nil, lastSeen: nil)
        let c = make(Fixture.snapshot(sources: [], clients: [cindy, pending]))
        await sender.setFailure(.clientsApprove, error: ProtocolError(code: .badRequest, message: "显示名与已接入的「cindy」重复",
                                                                    details: [ProtocolError.DetailKey.field: .string("display_name")]))
        await run(c.approve("cli_new"))
        #expect(c.settingsError == nil)
        #expect(c.toasts.current?.text == "无法同意 cindy 接入：显示名与已接入的「cindy」重复")
        #expect(c.pendingApprovals.count == 1)
    }

    @Test("快速连拨两次开关：两个 patch 串行发出，没有假的「操作未完成」，最终值是用户最后的选择")
    func patchSerialization() async throws {
        let c = make()
        let item = SettingsSwitchItem(key: SettingsKey.notifyReview, title: "任务完成需要验收时通知", subtitle: nil, isOn: true)
        await sender.setHoldNext([.settingsPatch])
        let first = c.toggle(item, to: false)
        await settled()
        #expect(await sender.isHeld(.settingsPatch))
        #expect(!c.values.bool(SettingsKey.notifyReview))
        let second = c.toggle(SettingsSwitchItem(key: SettingsKey.notifyReview, title: "任务完成需要验收时通知", subtitle: nil, isOn: false), to: true)
        await settled()
        // 第二个请求在第一个结束前不会发出，但界面已经反映最后一次选择。
        #expect(await sender.calls.count == 1)
        #expect(c.values.bool(SettingsKey.notifyReview))
        await sender.release(.settingsPatch)
        await run(first)
        await run(second)
        let calls = await sender.calls
        #expect(calls.map(\.method) == [.settingsPatch, .settingsPatch])
        #expect(try params(SettingsPatchParams.self, at: 0, calls: calls).changes == [SettingsKey.notifyReview: .bool(false)])
        #expect(try params(SettingsPatchParams.self, at: 1, calls: calls).changes == [SettingsKey.notifyReview: .bool(true)])
        #expect(c.settingsError == nil)
        #expect(c.toasts.current == nil)
        // 服务端两个 settings.changed 依次到达，覆盖随之清空，值停在最后一次。
        c.model.apply(event: .settingsChanged(.init(settings: [SettingsKey.notifyReview: .bool(false)])), seq: 2)
        c.modelDidChange()
        #expect(c.values.bool(SettingsKey.notifyReview))
        c.model.apply(event: .settingsChanged(.init(settings: [SettingsKey.notifyReview: .bool(true)])), seq: 3)
        c.modelDidChange()
        #expect(c.overrides.isEmpty)
        #expect(c.values.bool(SettingsKey.notifyReview))
    }

    @Test("先失败的 patch 只撤回自己那个键，另一键成功后行内错误仍指向失败的那个键；重试成功才清")
    func patchFailureKeepsOtherOverrides() async throws {
        let c = make()
        await sender.setHoldNext([.settingsPatch])
        await sender.setPatchFailureField(SettingsKey.privacyRetention)
        let first = c.setRetention(.forever)
        await settled()
        let second = c.toggle(SettingsSwitchItem(key: SettingsKey.privacyStoreSummary, title: "本地保存消息摘要", subtitle: nil, isOn: true), to: false)
        await sender.release(.settingsPatch)
        await run(first)
        await run(second)
        #expect(await sender.calls.count == 2)
        #expect(c.overrides[SettingsKey.privacyRetention] == nil)
        #expect(c.values.string(SettingsKey.privacyRetention) == "30d")
        #expect(c.overrides[SettingsKey.privacyStoreSummary] == .bool(false))
        #expect(!c.values.bool(SettingsKey.privacyStoreSummary))
        #expect(c.settingsError == "内容保留时长：关键词最多 20 个，现在有 21 个")
        #expect(c.settingsErrorField == SettingsKey.privacyRetention)
        #expect(c.toasts.current?.text == "操作未完成：关键词最多 20 个，现在有 21 个")
        // 重试同一个键成功后才清掉行内错误。
        await sender.setPatchFailureField(nil)
        await run(c.setRetention(.forever))
        #expect(c.settingsError == nil && c.settingsErrorField == nil)
        #expect(c.values.string(SettingsKey.privacyRetention) == "forever")
    }

    @Test("配对码：随 pairing_active 显示；被用掉或过期就不再显示；重新发放的码同样过期即清")
    func oneTimeCodeLifecycle() async throws {
        var config: JSONObject = ["secret_set": .bool(true), "pairing_active": .bool(false)]
        let feishu = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok, config: config)
        let cindy = Fixture.client(id: "cli_cindy", name: "Cindy")
        let c = make(Fixture.snapshot(sources: [feishu], clients: [cindy]))
        c.open(.feishu)
        await run(c.showPairingCode())
        #expect(c.pairing?.code == "123456")
        // 服务端生成码后推 source.upserted（pairing_active=true）：继续显示。
        config["pairing_active"] = .bool(true)
        c.model.apply(event: .sourceUpserted(.init(source: Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok, config: config))), seq: 2)
        c.modelDidChange()
        #expect(c.pairing != nil)
        // 刚生成的 5 秒宽限内，即使 pairing_active 还是 false 也不清（等事件到达）。
        c.tick()
        #expect(c.pairing != nil)
        // 用户在飞书里发了码，服务端把 pairing_active 置回 false 并绑定：码不再显示。
        clock.now = Fixture.time(30).date!
        config["pairing_active"] = .bool(false)
        config["owner_label"] = .string("王小明")
        c.model.apply(event: .sourceUpserted(.init(source: Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok, config: config))), seq: 3)
        c.modelDidChange()
        #expect(c.pairing == nil)
        #expect(c.feishuCard.ownerLabel == "王小明")
        // 已绑定也能再显示配对码（换绑流程 §9.4.2 第 4 步）；服务端置 pairing_active 后到期才清。
        await run(c.showPairingCode())
        #expect(c.pairing != nil)
        config["pairing_active"] = .bool(true)
        c.model.apply(event: .sourceUpserted(.init(source: Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok, config: config))), seq: 4)
        c.modelDidChange()
        c.tick()
        #expect(c.pairing != nil)
        clock.now = Fixture.time(601).date!
        c.tick()
        #expect(c.pairing == nil)
        // 重新发放的凭据码：10 分钟后清掉（假发送器给的到期时间是 +600 秒，时钟拨回起点）。
        clock.now = Fixture.time(0).date!
        c.selectAgent("cli_cindy")
        await run(c.reissueCredentials())
        #expect(c.reissueCode != nil)
        c.tick()
        #expect(c.reissueCode != nil)
        clock.now = Fixture.time(601).date!
        c.tick()
        #expect(c.reissueCode == nil)
    }

    @Test("未配置的飞书卡片：状态是「未配置」而不是「已暂停」")
    func unconfiguredFeishuCard() {
        #expect(SettingsConnectorStatus.from(.unconfigured, testing: false) == .unconfigured)
        #expect(SettingsConnectorStatus.unconfigured.title == "未配置")
        #expect(!SettingsConnectorStatus.unconfigured.needsHandling)
        let unconfigured = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .unconfigured, routable: false)
        let c = make(Fixture.snapshot(sources: [unconfigured], clients: []))
        c.open(.feishu)
        let card = c.feishuCard
        #expect(card.unconfigured)
        #expect(card.status == .unconfigured)
        #expect(!card.paused && !card.needsReauth)
        #expect(!card.secretSet && card.appID.isEmpty)
        // 模型里没有 src_feishu 时也按未配置渲染。
        let empty = make()
        empty.open(.feishu)
        #expect(empty.feishuCard.unconfigured)
    }

    @Test("离开飞书卡片时清掉 App Secret 草稿；重新打开时 Secret 为空、App ID 保留")
    func secretDraftClearedOnLeave() async throws {
        let feishu = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok,
                                    feishu: FeishuView(appID: "cli_app", secretSet: true, pairingActive: false))
        let cli = Fixture.source(id: "src_cli_cli_git", type: .cli, name: "git-log", letter: "G", status: .ok)
        let git = Fixture.client(id: "cli_git", kind: .source, name: "git-log", letter: "G")
        let c = make(Fixture.snapshot(sources: [feishu, cli], clients: [git]))
        c.open(.feishu)
        c.feishuSecretDraft = "s3cret"
        c.backToGallery()
        #expect(c.feishuSecretDraft == "")
        c.open(.feishu)
        #expect(c.feishuAppIDDraft == "cli_app" && c.feishuSecretDraft == "")
        c.feishuSecretDraft = "s3cret"
        c.locate(sourceID: "src_cli_cli_git")
        #expect(c.connectorDetail == .cli(sourceID: "src_cli_cli_git", clientID: "cli_git"))
        #expect(c.feishuSecretDraft == "")
        #expect(await sender.calls.isEmpty)
    }

    @Test("只读开关（固定开启、v1 禁用）不发 settings.patch")
    func lockedToggleSendsNothing() async throws {
        let c = make()
        let locked = SettingsSwitchItem(key: SettingsKey.rulesRequireReview, title: "任务完成后必须进入「需要我验收」", subtitle: nil,
                                        isOn: true, enabled: false, locked: true)
        await run(c.toggle(locked, to: false))
        let disabled = SettingsSwitchItem(key: SettingsKey.notifyReply, title: "等待的人回复时通知", subtitle: nil, isOn: false, enabled: false)
        await run(c.toggle(disabled, to: true))
        #expect(await sender.calls.isEmpty)
        #expect(c.overrides.isEmpty && c.settingsError == nil)
    }

    @Test("断线时导出不弹保存面板，提示未连接；导出文档必须带 version 2")
    func exportStaleAndVersion() async throws {
        let c = make()
        spy.savePanelResult = FileManager.default.temporaryDirectory.appendingPathComponent("p19r-\(UUID().uuidString).json")
        c.model.markDisconnected()
        await c.exportData()
        #expect(await sender.calls.isEmpty)
        #expect(spy.written.isEmpty)
        #expect(c.toasts.current?.text == "导出失败：未连接到本地任务服务")
        #expect(!SettingsExportAssembler.isValidDocument("{\"format\":\"loopback-export\"}"))
        #expect(!SettingsExportAssembler.isValidDocument("{\"format\":\"loopback-export\",\"version\":1}"))
        #expect(!SettingsExportAssembler.isValidDocument("{\"format\":\"loopback-export\",\"version\":\"2\"}"))
        #expect(!SettingsExportAssembler.isValidDocument("{\"format\":\"loopback-export\",\"version\":2.5}"))
        #expect(SettingsExportAssembler.isValidDocument("{\"format\":\"loopback-export\",\"version\":2,\"items\":[]}"))
        // 重连后：缺 version 的半截文档也拒绝，不写文件。
        c.model.replace(with: Fixture.defaults)
        await sender.setExportChunks(["{\"format\":\"loopback-export\",\"version\":"])
        await c.exportData()
        #expect(await sender.calls.map(\.method) == [.dataExport])
        #expect(c.toasts.current?.text == "导出失败：导出内容不是一份完整的文档")
        #expect(spy.written.isEmpty)
    }

    @Test("端点按键：空格和回车都是「点端点」，Esc 取消选中，其他键忽略；走与点击同一个入口")
    func portKeyMapping() async throws {
        let endpoint = SettingsEndpoint.agent("cli_cindy")
        #expect(SettingsPortKey(" ").action(for: endpoint) == .tap(endpoint))
        #expect(SettingsPortKey("\r").action(for: endpoint) == .tap(endpoint))
        #expect(SettingsPortKey("\u{1b}").action(for: endpoint) == .clearSelection)
        #expect(SettingsPortKey("a").action(for: endpoint) == .ignore)
        #expect(SettingsPortKey("\t").action(for: endpoint) == .ignore)
        let c = make(Fixture.snapshot(sources: [], clients: [Fixture.client(id: "cli_cindy", name: "Cindy")]))
        // 键盘：先空格选来源……
        if case .tap(let target) = SettingsPortKey(" ").action(for: .source("src_manual")) { c.endpointTapped(target) } else { Issue.record("应为 tap") }
        #expect(c.routeGraph.selected == .source("src_manual"))
        // ……Esc 取消。
        if SettingsPortKey("\u{1b}").action(for: .source("src_manual")) == .clearSelection { c.clearRouteSelection() } else { Issue.record("应为 clearSelection") }
        #expect(c.routeGraph.selected == nil)
        // 再空格选来源、到另一侧空格完成：发 routes.add。
        c.endpointTapped(.source("src_manual"))
        if case .tap(let target) = SettingsPortKey(" ").action(for: endpoint) { await run(c.endpointTapped(target)) } else { Issue.record("应为 tap") }
        #expect(await sender.calls.map(\.method) == [.routesAdd])
    }

    @Test("待批准行：显示注册名，显示名与已接入的客户端相似时给出提示（§9.6、§17.3）")
    func pendingApprovalSimilarName() {
        #expect(SettingsSimilarName.similar("Cindy", "c1ndy"))
        #expect(SettingsSimilarName.similar("cindy", "CINDY"))
        #expect(!SettingsSimilarName.similar("Cindy", "Codex"))
        #expect(!SettingsSimilarName.similar("ab", "acb"))
        #expect(SettingsSimilarName.similar("deploy-tool", "deploy-toool"))
        #expect(!SettingsSimilarName.similar("deploy-tool", "deploy-xxxx"))
        let cindy = Fixture.client(id: "cli_cindy", name: "cindy", letter: "C")
        let lookalike = Fixture.client(id: "cli_new", name: "c1ndy", state: .pending, online: nil, lastSeen: nil)
        let snapshot = Fixture.snapshot(sources: [], clients: [cindy, lookalike])
        let row = SettingsPendingApproval.make(lookalike, snapshot: snapshot, now: Fixture.now.date!, calendar: calendar)
        #expect(row.name == "c1ndy")
        #expect(row.similarHint == "名字与已接入的 cindy 相似")
        // 相似提示不拼进 meta 链，视图里单独一行显示。
        #expect(row.metaLine == "智能体 · 首次出现 1 小时前")
        var named = Fixture.client(id: "cli_tool", kind: .source, name: "deploy", state: .pending, online: nil, lastSeen: nil)
        named.displayName = "发布工具"
        let namedRow = SettingsPendingApproval.make(named, snapshot: snapshot, now: Fixture.now.date!, calendar: calendar)
        #expect(namedRow.loginName == "deploy")
        #expect(namedRow.metaLine == "命令行来源 · deploy · 首次出现 1 小时前")
        #expect(namedRow.similarHint == nil)
        // 两个相近的名字同时在等待：提示「等待接入」。
        let other = Fixture.client(id: "cli_new2", name: "c1ndy-2", state: .pending, online: nil, lastSeen: nil)
        let two = Fixture.snapshot(sources: [], clients: [lookalike, other])
        #expect(SettingsPendingApproval.make(other, snapshot: two, now: Fixture.now.date!, calendar: calendar).similarHint == "名字与等待接入的 c1ndy 相似")
        // 控制器把这些拼进行里。
        let c = make(snapshot)
        #expect(c.pendingApprovals.first?.similarHint == "名字与已接入的 cindy 相似")
    }

    @Test("换绑确认在途时不重复发 confirm_owner；open_id 取待确认请求里的那一个")
    func pendingOwnerSingleFlight() async throws {
        let config: JSONObject = ["pending_owner_open_id": .string("ou_9"), "pending_owner_label": .string("李雷")]
        let feishu = Fixture.source(id: "src_feishu", type: .feishu, name: "飞书", letter: "飞", status: .ok, config: config)
        let c = make(Fixture.snapshot(sources: [feishu], clients: []))
        await sender.setHoldNext([.feishuConfirmOwner])
        let first = c.decidePendingOwner(accept: true)
        await settled()
        #expect(c.isBusy(SettingsController.pendingOwnerKey))
        #expect(c.decidePendingOwner(accept: false) == nil)
        await sender.release(.feishuConfirmOwner)
        await run(first)
        let calls = await sender.calls
        #expect(calls.map(\.method) == [.feishuConfirmOwner])
        #expect(try params(FeishuConfirmOwnerParams.self, at: 0, calls: calls).openID == "ou_9")
        #expect(c.toasts.current?.text == "已绑定：李雷")
        #expect(!c.isBusy(SettingsController.pendingOwnerKey))
    }
}

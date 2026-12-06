import Foundation
import LoopbackClient

/// 「重新发放凭据」的结果：6 位码、有效期和命令示例（§6.5.4 `clients.reissue`、§8.2 第 1 条）。
struct SettingsReissueCode: Equatable {
    let code: String
    let clientName: String
    let expiresAt: Time
    var command: String { "\(SettingsSkillRow.cliPath) register --agent \(clientName) --code \(code) --wait 300" }
    static let hint = "码 10 分钟内有效，只能用一次。让智能体执行："
}

/// 「显示配对码」的结果（§9.4.2）。
struct SettingsPairingCode: Equatable {
    let code: String
    let expiresAt: Time
    static let hint = "10 分钟内有效，只能用一次。在飞书里私聊机器人，发出这个码。"
}

/// 需要确认框的操作（§10「移除记录」、§11.9「清除…」）。
enum SettingsConfirm: Equatable {
    case removeClient(clientID: String)
    case clearData
}

/// 设置窗口的视图模型（SPEC §11.9）：从 `LoopbackModel` 推出五个分区的数据，把用户动作变成 §6.5.4 命令。
/// 提示条只用 `AppToastCenter` 这一份（AM-031），动作经 `toastAction` 执行。
@MainActor
@Observable
final class SettingsController {
    let model: LoopbackModel
    let toasts: AppToastCenter

    // 连接器
    var connectorQuery = ""
    var connectorCategory: SettingsConnectorCategory = .all
    /// 正在展示的卡片：飞书、某个命令行来源或某个智能体；nil 为画廊。
    var connectorDetail: SettingsConnectorID?
    var feishuAppIDDraft = ""
    /// App Secret 只写不读：留空表示不修改（§11.9）。
    var feishuSecretDraft = ""
    private(set) var feishuCredentialsError: String?
    var keywordsDraft = ""
    private(set) var keywordsError: String?
    /// 行内的设置错误（只由 `settings.patch` 的失败写入）及其字段；其他键的成功不会抹掉它。
    private(set) var settingsError: String?
    private(set) var settingsErrorField: String?
    private(set) var feishuTesting = false
    private(set) var feishuResult: SettingsFeishuResult?
    private(set) var pairing: SettingsPairingCode?
    /// 乐观覆盖：开关刚拨动、服务端还没推 `settings.changed` 时先显示新值；失败时撤回。
    private(set) var overrides: Settings = [:]
    private(set) var busy: Set<String> = []
    private(set) var now: Date
    var notificationAuthorization: SettingsNotificationAuthorization = .unknown

    // 智能体接入
    var routeGraph = SettingsRouteGraph()
    var selectedAgentID: String?
    private(set) var reissueCode: SettingsReissueCode?
    var confirm: SettingsConfirm?

    // 数据与隐私
    private(set) var exporting = false

    @ObservationIgnored let runner: PopoverCommandRunner
    @ObservationIgnored var hooks: SettingsHooks
    @ObservationIgnored private let clock: @MainActor () -> Date
    @ObservationIgnored let calendar: Calendar
    /// 串行执行 `settings.patch`：前一个请求在途时，后一个等它结束再发，避免同一键的乐观覆盖互相打架。
    @ObservationIgnored private var patchChain: Task<Void, Never>?

    init(model: LoopbackModel, toasts: AppToastCenter = AppToastCenter(), runner: PopoverCommandRunner, hooks: SettingsHooks = SettingsHooks(),
         clock: @escaping @MainActor () -> Date = { Date() }, calendar: Calendar = .current) {
        self.model = model
        self.toasts = toasts
        self.runner = runner
        self.hooks = hooks
        self.clock = clock
        self.calendar = calendar
        self.now = clock()
        // 打开窗口时模型里可能已经有路由；`modelDidChange` 只在快照变化后调用，这里先同步一次。
        routeGraph = SettingsRouteGraph(routes: model.routes)
    }

    /// 生产接线（AM-023、AM-031）：命令走 App 的连接，提示条动作交给外壳里的执行者。
    convenience init(env: AppEnvironment) {
        self.init(model: env.model, toasts: env.toasts, runner: PopoverCommandRunner(sender: LiveCommandSender(client: env.client)),
                  hooks: SettingsLiveHooks.make(env: env))
    }

    // MARK: - Derived

    var snapshot: LoopbackSnapshot { model.snapshot }
    var isStale: Bool { model.isStale }
    var values: SettingsValues { SettingsValues(raw: model.settings, overrides: overrides) }

    var gallery: SettingsConnectorGallery {
        SettingsConnectorBuilder.gallery(snapshot: snapshot, query: connectorQuery, category: connectorCategory,
                                         feishuTesting: feishuTesting, now: now, calendar: calendar)
    }

    var feishuSource: SourceView? {
        snapshot.sources[SettingsConnectorBuilder.feishuSourceID] ?? snapshot.sources.values.first { $0.type == .feishu }
    }

    /// 未配置时服务端仍带一条 `unconfigured` 的 `src_feishu`（§9.4.1）；万一没有，用一条空的来渲染卡片。
    private var feishuSourceOrDefault: SourceView {
        if let feishuSource, feishuSource.sourceStatus != .removed { return feishuSource }
        return SourceView(id: SettingsConnectorBuilder.feishuSourceID, type: .feishu, displayName: "飞书", letter: "飞",
                          status: SourceStatus.unconfigured.rawValue, statusMessage: "", lastEventAt: nil, routable: false, config: [:])
    }

    var feishuCard: SettingsFeishuCard {
        SettingsFeishuCard.make(source: feishuSourceOrDefault, values: values, testing: feishuTesting, result: feishuResult,
                                now: now, calendar: calendar)
    }

    var foloSource: SourceView? {
        snapshot.sources[sourceIDFolo] ?? snapshot.sources.values.first { $0.type == .folo }
    }

    var foloCard: SettingsFoloCard {
        SettingsFoloCard(source: foloSource, now: now, calendar: calendar)
    }

    var cliDetail: SettingsCLISourceDetail? {
        guard case .cli(let sourceID, let clientID)? = connectorDetail, let source = snapshot.sources[sourceID],
              source.sourceStatus != .removed else { return nil }
        return SettingsCLISourceDetail(sourceID: sourceID, clientID: clientID, name: source.displayName,
                                       status: SettingsConnectorStatus.from(source.sourceStatus, testing: false),
                                       lastDelivery: SettingsConnectorBuilder.lastEvent(source.lastEventAt, now: now, calendar: calendar),
                                       paused: source.sourceStatus == .paused)
    }

    var agentDetail: SettingsAgentDetail? {
        guard case .agent(let clientID)? = connectorDetail, let client = snapshot.clients[clientID],
              client.state == .approved || client.state == .pending else { return nil }
        return SettingsAgentDetail.make(client, now: now, calendar: calendar)
    }

    var pendingApprovals: [SettingsPendingApproval] {
        snapshot.sortedClients.filter { $0.state == .pending }.map { SettingsPendingApproval.make($0, snapshot: snapshot, now: now, calendar: calendar) }
    }

    var routeSources: [SettingsRouteSource] { SettingsRouteBuilder.sources(snapshot) }
    var routeAgents: [SettingsRouteAgent] { SettingsRouteBuilder.agents(snapshot: snapshot, now: now, calendar: calendar) }

    var selectedAgentStrip: SettingsAgentStrip? {
        guard let id = selectedAgentID, let agent = routeAgents.first(where: { $0.id == id }) else { return nil }
        return SettingsAgentStrip.make(agent, snapshot: snapshot)
    }

    var serviceRow: SettingsServiceRow { SettingsServiceRow.make(model.service, overrides: values) }

    var rulesItems: [SettingsSwitchItem] { SettingsRulesPage.items(values) }
    var notificationsPage: SettingsNotificationsPage { SettingsNotificationsPage.make(values) }
    var privacyPage: SettingsPrivacyPage { SettingsPrivacyPage.make(values) }

    func routeSource(id: String) -> SettingsRouteSource? { routeSources.first { $0.id == id } }
    func routeAgent(id: String) -> SettingsRouteAgent? { routeAgents.first { $0.id == id } }
    func isBusy(_ key: String) -> Bool { busy.contains(key) }

    /// 每隔一段时间调用：刷新相对时间，清掉过期的高亮与一次性码。
    func tick() {
        now = clock()
        routeGraph.expireFlash(at: now)
        expireOneTimeCodes()
    }

    /// 模型变化后调用：服务端已经反映的覆盖值不再需要；路由与卡片跟随模型。顺便刷新相对时间。
    func modelDidChange() {
        now = clock()
        let current = model.settings
        overrides = overrides.filter { key, value in current[key] != value }
        if let service = model.service, overrides[SettingsKey.serviceAccepting]?.boolValue == service.accepting {
            overrides.removeValue(forKey: SettingsKey.serviceAccepting)
        }
        routeGraph.sync(routes: model.routes)
        if case .agent(let id)? = connectorDetail, snapshot.clients[id] == nil { connectorDetail = nil }
        if case .cli(let sourceID, _)? = connectorDetail,
           snapshot.sources[sourceID]?.sourceStatus == .removed || snapshot.sources[sourceID] == nil {
            connectorDetail = nil
        }
        expireOneTimeCodes()
    }

    /// 配对码与重新发放的码都是 10 分钟有效、只能用一次（§9.4.2、§6.5.4）：过期或已被使用（`pairing_active` 变回 false、
    /// 智能体已不在）就不再显示，避免用户照着一个作废的码操作。刚生成的码给 5 秒宽限，等 `pairing_active=true` 的事件到达。
    private func expireOneTimeCodes() {
        if let pairing {
            let expired = (pairing.expiresAt.date ?? .distantFuture) <= now
            let justShown = now.timeIntervalSince(pairingShownAt) < 5
            if expired || (feishuCard.pairingActive == false && !justShown) { self.pairing = nil }
        }
        if let reissueCode {
            let gone = !snapshot.clients.values.contains { $0.name == reissueCode.clientName }
            let expired = (reissueCode.expiresAt.date ?? .distantFuture) <= now
            if gone || expired { self.reissueCode = nil }
        }
    }

    /// 上一次显示配对码的时间。
    @ObservationIgnored private var pairingShownAt = Date.distantPast

    // MARK: - Navigation

    /// 打开某个连接器的卡片；飞书卡片顺带把凭据与关键词草稿初始化成当前值。离开飞书卡片时清掉 Secret 草稿。
    func open(_ id: SettingsConnectorID) {
        connectorDetail = id
        settingsError = nil
        settingsErrorField = nil
        feishuCredentialsError = nil
        keywordsError = nil
        feishuSecretDraft = ""
        if id == .feishu {
            let card = feishuCard
            feishuAppIDDraft = card.appID
            keywordsDraft = card.keywords
        } else {
            pairing = nil
            feishuResult = nil
        }
    }

    func backToGallery() {
        connectorDetail = nil
        pairing = nil
        feishuResult = nil
        feishuSecretDraft = ""
    }

    /// AM-031：定位某个来源的卡片。返回应切换到的分区；找不到时只回到连接器画廊。
    func locate(sourceID: String?) -> SettingsSection {
        if let id = sourceID.flatMap({ SettingsConnectorBuilder.connectorID(for: $0, snapshot: snapshot) }) {
            open(id)
        } else {
            backToGallery()
        }
        return .connectors
    }

    func selectAgent(_ id: String?) {
        selectedAgentID = selectedAgentID == id ? nil : id
        reissueCode = nil
    }

    // MARK: - Settings (§14.2)

    /// 拨动一个开关：只发改动的键；失败时撤回覆盖并显示服务端给的字段错误。返回的 Task 在请求结束后完成。
    /// 置灰（`notify.reply`）和固定开启（`rules.require_review`）的项不发请求（§14.2 只读）。
    @discardableResult
    func toggle(_ item: SettingsSwitchItem, to on: Bool? = nil) -> Task<Void, Never> {
        guard item.enabled, !item.locked else { return Task {} }
        let target = on ?? !item.isOn
        return patch([item.key: .bool(target)], fieldNames: [item.key: item.title])
    }

    @discardableResult
    func setFavoriteEmoji(_ type: String) -> Task<Void, Never> {
        patch([SettingsKey.feishuFavoriteEmoji: .string(type)], fieldNames: [SettingsKey.feishuFavoriteEmoji: "收藏表情"])
    }

    @discardableResult
    func setDigestFrequency(_ frequency: SettingsDigestFrequency) -> Task<Void, Never> {
        patch([SettingsKey.notifyDigestFreq: .string(frequency.rawValue)], fieldNames: [SettingsKey.notifyDigestFreq: "摘要频率"])
    }

    @discardableResult
    func setRetention(_ retention: SettingsRetention) -> Task<Void, Never> {
        patch([SettingsKey.privacyRetention: .string(retention.rawValue)], fieldNames: [SettingsKey.privacyRetention: "内容保留时长"])
    }

    /// 关键词输入框提交（§9.5.1）：先按 §14.2 校验，不合法就保留输入并提示。
    @discardableResult
    func submitKeywords() -> Task<Void, Never>? {
        let text = keywordsDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        if let error = SettingsValidation.keywordsError(text) { keywordsError = error; return nil }
        keywordsError = nil
        return patch([SettingsKey.feishuKeywords: .string(text)], fieldNames: [SettingsKey.feishuKeywords: "关键词"]) { [weak self] ok in
            guard let self else { return }
            if !ok { self.keywordsError = self.settingsError }
        }
    }

    @discardableResult
    func setDNDFrom(_ date: Date) -> Task<Void, Never>? {
        setDND(from: SettingsClock.text(from: date, calendar: calendar), to: values.string(SettingsKey.notifyDNDTo))
    }

    @discardableResult
    func setDNDTo(_ date: Date) -> Task<Void, Never>? {
        setDND(from: values.string(SettingsKey.notifyDNDFrom), to: SettingsClock.text(from: date, calendar: calendar))
    }

    /// 免打扰的开始和结束不能相同（§14.2）；两个字段一起改。
    @discardableResult
    func setDND(from: String, to: String) -> Task<Void, Never>? {
        if let error = SettingsValidation.dndError(from: from, to: to) { settingsError = error; return nil }
        let names = [SettingsKey.notifyDNDFrom: "免打扰开始时间", SettingsKey.notifyDNDTo: "免打扰结束时间"]
        return patch([SettingsKey.notifyDNDFrom: .string(from), SettingsKey.notifyDNDTo: .string(to)], fieldNames: names)
    }

    /// 乐观更新：先写入覆盖让开关立刻反映用户意图，再排队发送。同一时间只发一个 `settings.patch`，
    /// 后一个等前一个结束再发；失败时撤回自己的覆盖（保留其他键的覆盖）并显示字段错误。
    @discardableResult
    func patch(_ changes: Settings, fieldNames: [String: String], completion: ((Bool) -> Void)? = nil) -> Task<Void, Never> {
        for (key, value) in changes { overrides[key] = value }
        let previous = patchChain
        let task = Task { [self] in
            await previous?.value
            let ok = await applyPatch(changes, fieldNames: fieldNames)
            completion?(ok)
        }
        patchChain = task
        return task
    }

    private func applyPatch(_ changes: Settings, fieldNames: [String: String]) async -> Bool {
        let keys = Set(changes.keys)
        guard !isStale else {
            for (key, _) in changes where overrides[key] == changes[key] { overrides.removeValue(forKey: key) }
            settingsError = "未连接到本地任务服务，暂时不能修改设置"
            settingsErrorField = nil
            return false
        }
        let params = SettingsPatchParams(requestID: runner.newRequestID(), changes: changes)
        let result = await send(.settingsPatch, params, as: SettingsPatchResult.self, key: "settings.patch")
        switch result {
        case .success(let patched):
            // 服务端返回合并后的完整设置；只保留与返回值不同的覆盖，避免旧值回闪。
            for (key, _) in changes where patched.settings[key] != changes[key] {
                overrides.removeValue(forKey: key)
            }
            // 只清掉与这次改动无关的旧错误（或没有字段的那类）；别的键失败留下的行内错误继续显示。
            if settingsErrorField.map({ keys.contains($0) }) ?? true {
                settingsError = nil
                settingsErrorField = nil
            }
            return true
        case .failure(let error):
            // 只撤回这次改动的键；用户期间对其他键的改动仍保留。
            for (key, _) in changes where overrides[key] == changes[key] { overrides.removeValue(forKey: key) }
            settingsError = SettingsErrorText.patchFailure(error, fieldNames: fieldNames)
            settingsErrorField = SettingsErrorText.field(error)
            return false
        }
    }

    // MARK: - Feishu card (§11.9、§9.4)

    /// 「保存凭据」与「重新授权」共用：`feishu.configure`，Secret 留空表示不修改。
    @discardableResult
    func saveFeishuCredentials() -> Task<Void, Never>? {
        let appID = feishuAppIDDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        let secret = feishuSecretDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        if let error = SettingsValidation.appIDError(feishuAppIDDraft) { feishuCredentialsError = error; return nil }
        // 与服务端一样检查原文：首尾空白会被去掉再保存，但中间的换行、回车一律无效。
        if let error = SettingsValidation.appSecretError(feishuSecretDraft) { feishuCredentialsError = error; return nil }
        feishuCredentialsError = nil
        let params = FeishuConfigureParams(requestID: runner.newRequestID(), appID: appID, appSecret: secret.isEmpty ? nil : secret)
        return Task { [self] in
            if case .success = await send(.feishuConfigure, params, as: MutationResult.self, key: "feishu.configure", quiet: true) {
                feishuSecretDraft = ""
                // 结果只显示在卡片页脚，不再另弹提示条（U14）。
                feishuResult = SettingsFeishuResult(ok: true, text: "凭据已保存，正在连接飞书")
            } else {
                feishuCredentialsError = lastError ?? "保存失败"
            }
        }
    }

    @discardableResult
    func toggleFeishuPaused() -> Task<Void, Never> {
        let paused = !feishuCard.paused
        let params = FeishuPauseParams(requestID: runner.newRequestID(), paused: paused)
        return Task { [self] in
            if case .success = await send(.feishuPause, params, as: MutationResult.self, key: "feishu.pause") {
                feishuResult = nil
                toasts.show(paused ? "已暂停飞书同步" : "已恢复飞书同步")
            }
        }
    }

    @discardableResult
    func toggleFoloPaused() -> Task<Void, Never> {
        let paused = !foloCard.paused
        let params = FoloPauseParams(requestID: runner.newRequestID(), paused: paused)
        return Task { [self] in
            if case .success = await send(.foloPause, params, as: MutationResult.self, key: "folo.pause") {
                toasts.show(paused ? "已暂停 Folo 同步" : "已恢复 Folo 同步")
            }
        }
    }

    /// 「测试连接」（§9.4.3）：测试中显示「测试中…」并禁用；结果文字用服务端给的。
    @discardableResult
    func testFeishu() -> Task<Void, Never> {
        guard !feishuTesting else { return Task {} }
        feishuTesting = true
        feishuResult = nil
        return Task { [self] in
            let result = await send(.feishuTest, EmptyParams(), as: FeishuTestResult.self, key: "feishu.test", quiet: true)
            feishuTesting = false
            switch result {
            case .success(let value): feishuResult = SettingsFeishuResult(ok: value.ok, text: value.message)
            case .failure(let error): feishuResult = SettingsFeishuResult(ok: false, text: SettingsErrorText.text(for: error))
            }
        }
    }

    @discardableResult
    func showPairingCode() -> Task<Void, Never> {
        Task { [self] in
            if case .success(let code) = await send(.feishuPairingCode, MutationParams(requestID: runner.newRequestID()), as: CodeResult.self,
                                                    key: "feishu.pairing") {
                pairing = SettingsPairingCode(code: code.code, expiresAt: code.expiresAt)
                pairingShownAt = clock()
            }
        }
    }

    @discardableResult
    func unbindFeishu() -> Task<Void, Never> {
        Task { [self] in
            if case .success = await send(.feishuUnbind, MutationParams(requestID: runner.newRequestID()), as: MutationResult.self,
                                          key: "feishu.unbind") {
                pairing = nil
                toasts.show("已解除飞书账号绑定")
            }
        }
    }

    /// §9.4.2 第 4 步、AM-029：确认或拒绝待确认的换绑请求，`open_id` 取待确认请求里的那一个。
    @discardableResult
    func decidePendingOwner(accept: Bool) -> Task<Void, Never>? {
        guard let pending = feishuCard.pendingOwner, !isBusy(Self.pendingOwnerKey) else { return nil }
        let params = FeishuConfirmOwnerParams(requestID: runner.newRequestID(), openID: pending.openID, accept: accept)
        return Task { [self] in
            if case .success = await send(.feishuConfirmOwner, params, as: MutationResult.self, key: Self.pendingOwnerKey, quiet: true) {
                toasts.show(accept ? "已绑定：\(pending.label)" : "已拒绝换绑请求")
            } else {
                toasts.show(lastError ?? "操作未完成")
            }
        }
    }

    static let pendingOwnerKey = "feishu.owner"

    // MARK: - CLI source detail

    @discardableResult
    func toggleCLIPaused(_ detail: SettingsCLISourceDetail) -> Task<Void, Never> {
        let params = SourcesPauseParams(requestID: runner.newRequestID(), sourceID: detail.sourceID, paused: !detail.paused)
        return Task { [self] in
            if case .success = await send(.sourcesPause, params, as: MutationResult.self, key: detail.sourceID) {
                toasts.show(detail.paused ? "已恢复同步" : "已暂停同步")
            }
        }
    }

    // MARK: - Agents (§9.6、§10)

    @discardableResult
    func approve(_ id: String) -> Task<Void, Never> { decideClient(id, approve: true) }
    @discardableResult
    func reject(_ id: String) -> Task<Void, Never> { decideClient(id, approve: false) }

    private func decideClient(_ id: String, approve: Bool) -> Task<Void, Never> {
        let name = snapshot.clients[id]?.displayName ?? id
        let params = ClientIDParams(requestID: runner.newRequestID(), clientID: id)
        return Task { [self] in
            switch await send(approve ? .clientsApprove : .clientsReject, params, as: MutationResult.self, key: id, quiet: true) {
            case .success:
                toasts.show(approve ? "已同意 \(name) 接入" : "已拒绝 \(name) 接入")
                if case .agent(let current)? = connectorDetail, current == id, !approve { connectorDetail = nil }
            case .failure(let error):
                // §6.5.4：显示名与已批准客户端重复时服务端返回 BAD_REQUEST(field=display_name)，提示里点名那个客户端。
                toasts.show(SettingsErrorText.approvalFailure(error, name: name, approve: approve))
            }
        }
    }

    /// 「接受新任务」开关（`service.set_accepting`）：暂停带「撤销」（§11.8）。
    @discardableResult
    func setAccepting(_ accepting: Bool) -> Task<Void, Never>? {
        let row = serviceRow
        guard !isStale, row.available, row.accepting != accepting else { return nil }
        overrides[SettingsKey.serviceAccepting] = .bool(accepting)
        let params = ServiceSetAcceptingParams(requestID: runner.newRequestID(), accepting: accepting)
        return Task { [self] in
            switch await send(.serviceSetAccepting, params, as: UndoResult.self, key: "service", quiet: true) {
            case .success(let result):
                toasts.show(accepting ? SettingsServiceRow.resumedToast : SettingsServiceRow.pausedToast,
                            action: .undo(token: result.undoToken))
            case .failure(let error):
                overrides.removeValue(forKey: SettingsKey.serviceAccepting)
                toasts.show(SettingsErrorText.text(for: error))
            }
        }
    }

    @discardableResult
    func endpointTapped(_ endpoint: SettingsEndpoint) -> Task<Void, Never>? { perform(routeGraph.tap(endpoint)) }
    @discardableResult
    func endpointDragEnded(from start: SettingsEndpoint, to drop: SettingsEndpoint?, distance: CGFloat) -> Task<Void, Never>? {
        perform(routeGraph.dragEnded(from: start, to: drop, distance: distance))
    }
    @discardableResult
    func routeLineTapped(sourceID: String, clientID: String) -> Task<Void, Never>? { perform(routeGraph.tapRoute(sourceID, clientID)) }
    func clearRouteSelection() { routeGraph.clearSelection() }

    /// 路由增删都带「撤销」；已存在的连线再连一次视为删除（§10、§11.8）。返回的 Task 在命令结束后完成。
    private func perform(_ outcome: SettingsRouteOutcome) -> Task<Void, Never>? {
        guard !isStale else { return nil }
        switch outcome {
        case .none, .selected, .deselected:
            return nil
        case .connect(let sourceID, let clientID):
            let sourceName = routeSource(id: sourceID)?.name ?? sourceID
            let agentName = routeAgent(id: clientID)?.name ?? clientID
            let params = RouteParams(requestID: runner.newRequestID(), sourceID: sourceID, clientID: clientID)
            return Task { [self] in
                if case .success(let result) = await send(.routesAdd, params, as: UndoResult.self, key: "route.\(sourceID).\(clientID)", quiet: true) {
                    toasts.show(SettingsRouteGraph.addedToast(source: sourceName, agent: agentName), action: .undo(token: result.undoToken))
                } else {
                    toasts.show(lastError ?? "操作未完成")
                }
            }
        case .disconnect(let sourceID, let clientID):
            let params = RouteParams(requestID: runner.newRequestID(), sourceID: sourceID, clientID: clientID)
            return Task { [self] in
                if case .success(let result) = await send(.routesRemove, params, as: UndoResult.self, key: "route.\(sourceID).\(clientID)", quiet: true) {
                    toasts.show(SettingsRouteGraph.removedToast, action: .undo(token: result.undoToken))
                } else {
                    toasts.show(lastError ?? "操作未完成")
                }
            }
        }
    }

    /// 「发一条测试事项」（M-31）：只计算资格；有资格的智能体所连的线亮 1.5 秒。
    @discardableResult
    func sendTestItem(_ source: SettingsRouteSource) -> Task<Void, Never> {
        let params = DebugTestItemParams(sourceID: source.id)
        return Task { [self] in
            switch await send(.debugTestItem, params, as: DebugTestItemResult.self, key: "test.\(source.id)", quiet: true) {
            case .success(let result):
                routeGraph.startFlash(sourceID: source.id, clientIDs: result.eligible.map(\.id), now: clock())
                toasts.show(SettingsRouteBuilder.testToast(label: result.label, eligible: result.eligible, source: source, snapshot: snapshot))
            case .failure(let error):
                toasts.show(SettingsErrorText.text(for: error))
            }
        }
    }

    /// 「查看任务」：打开它持有的第一个事项；没有时提示。经 `toastAction(.view)` 关闭设置并回到 Popover 详情（AM-031）。
    @discardableResult
    func viewTasks() -> Task<Void, Never>? {
        guard let strip = selectedAgentStrip else { return nil }
        guard let id = strip.firstItemID else { toasts.show(strip.noTaskToast); return nil }
        return Task { await hooks.toastAction(.view(id)) }
    }

    /// 「重新发放凭据」：显示 6 位码和命令示例（§6.5.4 `clients.reissue`）。
    @discardableResult
    func reissueCredentials() -> Task<Void, Never>? {
        guard let agent = selectedAgentID, let name = snapshot.clients[agent]?.name else { return nil }
        let params = ClientIDParams(requestID: runner.newRequestID(), clientID: agent)
        return Task { [self] in
            if case .success(let result) = await send(.clientsReissue, params, as: CodeResult.self, key: agent, quiet: true) {
                reissueCode = SettingsReissueCode(code: result.code, clientName: name, expiresAt: result.expiresAt)
            } else {
                toasts.show(lastError ?? "操作未完成")
            }
        }
    }

    func copyReissueCommand() {
        guard let code = reissueCode else { return }
        hooks.copyText(code.command)
        toasts.show("已复制接入命令")
    }

    func askRemoveSelectedAgent() {
        guard let id = selectedAgentID else { return }
        confirm = .removeClient(clientID: id)
    }

    func askRemoveAgent(_ clientID: String) { confirm = .removeClient(clientID: clientID) }

    func askRemoveCLISource(_ detail: SettingsCLISourceDetail) {
        confirm = .removeClient(clientID: detail.clientID)
    }

    func dismissConfirm() { confirm = nil }

    /// 「移除记录」不可撤销（§10）；命令行来源的记录同时移除来源（`sources.remove`）。
    @discardableResult
    func confirmRemoveClient() -> Task<Void, Never>? {
        guard case .removeClient(let clientID)? = confirm else { return nil }
        confirm = nil
        let isSource = snapshot.clients[clientID]?.kind == .source
        let name = snapshot.clients[clientID]?.displayName ?? clientID
        return Task { [self] in
            let result: Result<MutationResult, any Error>
            if isSource {
                result = await send(.sourcesRemove, SourceIDParams(requestID: runner.newRequestID(), sourceID: "src_cli_\(clientID)"),
                                    as: MutationResult.self, key: clientID)
            } else {
                result = await send(.clientsRemove, ClientIDParams(requestID: runner.newRequestID(), clientID: clientID),
                                    as: MutationResult.self, key: clientID)
            }
            guard case .success = result else { return }
            toasts.show("已移除 \(name) 的记录")
            if selectedAgentID == clientID { selectedAgentID = nil }
            if case .agent(let current)? = connectorDetail, current == clientID { connectorDetail = nil }
            if case .cli(_, let current)? = connectorDetail, current == clientID { connectorDetail = nil }
        }
    }

    /// §11.9「复制 Skill」：复制完整原文（§8.1）。
    func copySkill() {
        do {
            hooks.copyText(try hooks.skillText())
            toasts.show(SettingsSkillRow.copiedToast)
        } catch {
            toasts.show(SettingsSkillRow.copyFailedToast)
        }
    }

    // MARK: - Privacy (§13.4)

    func askClear() { confirm = .clearData }
    func askExport() { Task { await exportData() } }

    /// 导出：保存面板选地址 → 分片取全文 → App 写文件。断线时不弹保存面板。
    func exportData() async {
        guard !exporting else { return }
        guard !isStale else { toasts.show(SettingsPrivacyPage.exportFailed(reason: "未连接到本地任务服务")); return }
        let name = SettingsPrivacyPage.exportFileName(now: clock(), calendar: calendar)
        guard let url = hooks.presentSavePanel(name) else { return }
        exporting = true
        defer { exporting = false }
        do {
            let text = try await SettingsExportAssembler.assemble { [runner] cursor in
                try await runner.run(.dataExport, params: DataExportParams(cursor: cursor), as: DataExportResult.self)
            }
            try hooks.writeFile(text, url)
            toasts.show(SettingsPrivacyPage.exportedToast(fileName: url.lastPathComponent))
        } catch {
            toasts.show(SettingsPrivacyPage.exportFailed(reason: SettingsErrorText.text(for: error)))
        }
    }

    /// 清除全部数据（`data.clear`，confirm 必须是 `CLEAR`）。
    @discardableResult
    func confirmClear() -> Task<Void, Never>? {
        guard confirm == .clearData else { return nil }
        confirm = nil
        let params = DataClearParams(requestID: runner.newRequestID(), confirm: "CLEAR")
        return Task { [self] in
            if case .success = await send(.dataClear, params, as: MutationResult.self, key: "data.clear") {
                toasts.show(SettingsPrivacyPage.clearedToast)
            }
        }
    }

    func refreshNotificationAuthorization() {
        Task { [hooks] in notificationAuthorization = await hooks.loadNotificationAuthorization() }
    }

    // MARK: - Commands

    @ObservationIgnored private var lastError: String?

    /// 发一条命令：在途时对应按钮禁用；失败默认只显示提示条，`quiet` 时留给调用方决定（`lastError`）。
    /// 行内的 `settingsError` 只由 `settings.patch` 的失败写入，别的命令失败不会串到其他分区的开关下面。
    private func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, _ params: P, as resultType: R.Type, key: String? = nil, quiet: Bool = false
    ) async -> Result<R, any Error> {
        if let key, !busy.insert(key).inserted { return .failure(CancellationError()) }
        defer { if let key { busy.remove(key) } }
        guard !isStale else {
            lastError = "未连接到本地任务服务"
            if !quiet { toasts.show(lastError!) }
            return .failure(CancellationError())
        }
        do {
            return .success(try await runner.run(method, params: params, as: R.self))
        } catch {
            let text = SettingsErrorText.text(for: error)
            lastError = text
            if !quiet { toasts.show(text) }
            return .failure(error)
        }
    }
}

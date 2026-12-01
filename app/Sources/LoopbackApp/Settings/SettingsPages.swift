import Foundation
import LoopbackClient

// 「生成规则」「通知」「数据与隐私」三个分区的视图模型（SPEC §9.5.1、§11.9、§12.2、§13.4）。纯数据。

/// 一个开关行。`control` 是开关旁边或下面的附属控件（免打扰的两个时间框、摘要频率）。
struct SettingsSwitchItem: Equatable, Identifiable {
    enum Control: Equatable {
        case none
        case dndTimes(from: String, to: String)
        case digestFrequency(String)
    }

    let key: String
    let title: String
    let subtitle: String?
    var isOn: Bool
    var enabled = true
    /// 固定开启的项：开关显示为开且禁用，旁边有「固定开启」锁标（§9.5.1）。
    var locked = false
    var control: Control = .none

    var id: String { key }
}

/// §9.5.1 生成规则。
enum SettingsRulesPage {
    static func items(_ values: SettingsValues) -> [SettingsSwitchItem] {
        let emoji = SettingsEmoji.title(for: values.string(SettingsKey.feishuFavoriteEmoji))
        return [
            SettingsSwitchItem(key: SettingsKey.rulesMention, title: "@我时创建事项", subtitle: "在飞书里被 @，自动记成一件待闭环的事",
                               isOn: values.bool(SettingsKey.rulesMention)),
            SettingsSwitchItem(key: SettingsKey.rulesFavorite, title: "手动收藏时创建",
                               subtitle: "给消息加 \(emoji)，或转发给机器人，就把它变成事项",
                               isOn: values.bool(SettingsKey.rulesFavorite)),
            SettingsSwitchItem(key: SettingsKey.rulesTrackAgentTasks, title: "Cindy / Orca 任务自动创建",
                               subtitle: "智能体登记的交付型任务会自动出现在「进行中」",
                               isOn: values.bool(SettingsKey.rulesTrackAgentTasks)),
            SettingsSwitchItem(key: SettingsKey.rulesQuietGroup, title: "普通群消息只保留来源，不提醒",
                               subtitle: "不创建事项，也不打扰你，需要时仍能回溯来源",
                               isOn: values.bool(SettingsKey.rulesQuietGroup)),
            SettingsSwitchItem(key: SettingsKey.rulesRequireReview, title: "任务完成后必须进入「需要我验收」", subtitle: nil,
                               isOn: true, enabled: false, locked: true),
        ]
    }
}

/// §12.2 通知设置。
struct SettingsNotificationsPage: Equatable {
    var events: [SettingsSwitchItem]
    var schedule: [SettingsSwitchItem]

    static let eventsTitle = "事件提醒"
    static let scheduleTitle = "时间与频率"
    static let dndSubtitle = "免打扰期间，事项仍会记录，只是不弹出通知"
    static let digestSubtitle = "把多个完成通知合并成一条"
    static let remind24Subtitle = "避免成果被遗忘在「需要你」里"
    static let replySubtitle = "当前版本暂不支持自动检测对方回复"
    static let systemOffTitle = "系统通知已关闭"
    static let systemOffButton = "打开系统设置"

    static func make(_ values: SettingsValues) -> SettingsNotificationsPage {
        let dndOn = values.bool(SettingsKey.notifyDND)
        let digestOn = values.bool(SettingsKey.notifyDigest)
        return SettingsNotificationsPage(
            events: [
                SettingsSwitchItem(key: SettingsKey.notifyReview, title: "任务完成需要验收时通知", subtitle: nil,
                                   isOn: values.bool(SettingsKey.notifyReview)),
                SettingsSwitchItem(key: SettingsKey.notifyInput, title: "Agent 需要补充信息时通知", subtitle: nil,
                                   isOn: values.bool(SettingsKey.notifyInput)),
                SettingsSwitchItem(key: SettingsKey.notifyFail, title: "执行失败或阻塞时通知", subtitle: nil,
                                   isOn: values.bool(SettingsKey.notifyFail)),
                SettingsSwitchItem(key: SettingsKey.notifyReply, title: "等待的人回复时通知", subtitle: replySubtitle,
                                   isOn: false, enabled: false),
                SettingsSwitchItem(key: SettingsKey.notifySnooze, title: "稍后提醒到期时通知", subtitle: nil,
                                   isOn: values.bool(SettingsKey.notifySnooze)),
            ],
            schedule: [
                SettingsSwitchItem(key: SettingsKey.notifyDND, title: "免打扰时间", subtitle: dndSubtitle, isOn: dndOn,
                                   control: dndOn ? .dndTimes(from: values.string(SettingsKey.notifyDNDFrom),
                                                              to: values.string(SettingsKey.notifyDNDTo)) : .none),
                SettingsSwitchItem(key: SettingsKey.notifyDigest, title: "合并完成摘要", subtitle: digestSubtitle, isOn: digestOn,
                                   control: digestOn ? .digestFrequency(values.string(SettingsKey.notifyDigestFreq)) : .none),
                SettingsSwitchItem(key: SettingsKey.notifyRemind24, title: "已完成 24 小时但未验收时再次提醒", subtitle: remind24Subtitle,
                                   isOn: values.bool(SettingsKey.notifyRemind24)),
            ]
        )
    }
}

/// §11.9 数据与隐私、§13.4 导出与清除。
struct SettingsPrivacyPage: Equatable {
    var storeSummary: SettingsSwitchItem
    var retention: String
    /// 全部事项数（含已闭环），用于清除确认框。
    var itemCount: Int

    static let storeSummaryTitle = "本地保存消息摘要"
    static let storeSummarySubtitle = "只保存标题与来源摘要，不保存聊天全文"
    static let retentionTitle = "内容保留时长"
    static let retentionSubtitle = "到期后，已闭环的事项连同成果文件一起删除"
    static let exportTitle = "导出与清除"
    static let exportButton = "导出…"
    static let clearButton = "清除…"
    static let clearTitle = "清除全部数据？"
    static let clearedToast = "已清除全部数据"

    static func make(_ values: SettingsValues, itemCount: Int) -> SettingsPrivacyPage {
        SettingsPrivacyPage(
            storeSummary: SettingsSwitchItem(key: SettingsKey.privacyStoreSummary, title: storeSummaryTitle,
                                             subtitle: storeSummarySubtitle, isOn: values.bool(SettingsKey.privacyStoreSummary)),
            retention: SettingsRetention(rawValue: values.string(SettingsKey.privacyRetention))?.rawValue ?? SettingsRetention.thirtyDays.rawValue,
            itemCount: itemCount
        )
    }

    var clearMessage: String {
        "将删除全部 \(itemCount) 个事项、已闭环记录、成果文件和数据备份，此操作无法撤销。连接器、智能体和设置会保留。"
    }

    /// 默认文件名「回环-数据-YYYY-MM-DD.json」。
    static func exportFileName(now: Date, calendar: Calendar = .current) -> String {
        let parts = calendar.dateComponents([.year, .month, .day], from: now)
        return String(format: "回环-数据-%04d-%02d-%02d.json", parts.year ?? 0, parts.month ?? 0, parts.day ?? 0)
    }

    static func exportedToast(fileName: String) -> String { "已导出 \(fileName)" }
    static func exportFailed(reason: String) -> String { "导出失败：\(reason)" }
}

import Foundation
import LoopbackClient

/// The popover's pushed page (SPEC §11.4, §11.6).
enum PopoverScreen: Equatable {
    case list
    case detail(ItemID)
    case archive
}

/// Bottom sheets (SPEC §11.5).
enum PopoverSheet: Equatable {
    case snooze(ItemID)
    case artifacts(ItemID)
    case answer(ItemID)
    case reject(ItemID)
    case quickRecord
    case assign(ItemID)
    case replySource(ItemID)
    case researchLaunch(String)
}

/// Confirmation dialogs, the topmost layer (SPEC §8.3, §5.7 「靠确认框把关」).
enum PopoverConfirm: Equatable {
    case answer(ItemID), reply(ItemID)
    case resume(ItemID, ResumeCommand)
    case approveClient(ItemID)
    case rejectClient(ItemID)
}

/// Keyboard focus targets the controller can ask the view to restore (§11.5, §11.7).
enum PopoverFocus: Hashable {
    case row(ItemID)
    case pin, quickRecord, settings
    case back
    case detail(DetailAction)
    case archiveRow(ItemID)
    /// Any other focusable control, keyed by a stable name.
    case control(String)
}

/// Navigation stack, sheet and dialog layers, and the list selection (SPEC §11.7, A-06).
struct PopoverNavigation: Equatable {
    private(set) var screen: PopoverScreen = .list
    private(set) var sheet: PopoverSheet?
    private(set) var confirm: PopoverConfirm?
    /// §11.7: the focused row is the selected row.
    var selection: ItemID?
    /// Where focus returns when the sheet closes (§11.5).
    private(set) var sheetReturnFocus: PopoverFocus?
    /// The detail page was opened from the archive (§11.6), so 「‹」 returns there, not to the list.
    private(set) var detailFromArchive = false

    enum EscapeOutcome: Equatable {
        case closedConfirm
        case closedSheet(returnFocus: PopoverFocus?)
        /// Back to the list, or to the archive the detail page was opened from; focus returns to that row (§11.7).
        case popped(returnFocus: PopoverFocus?)
        case closePopover
        /// Pinned: Esc does not close the popover (§11.2).
        case ignored
    }

    /// Opens the detail page. From the list the row becomes the selection; from the archive (`fromArchive`)
    /// the list selection is left alone and 「‹」 later returns to the archive row (§11.6).
    mutating func openDetail(_ id: ItemID, fromArchive: Bool = false) {
        sheet = nil
        confirm = nil
        detailFromArchive = fromArchive
        if !fromArchive { selection = id }
        screen = .detail(id)
    }

    mutating func openArchive() {
        sheet = nil
        confirm = nil
        screen = .archive
    }

    /// Which page 「‹」 and Esc lead to from the current page.
    var backTarget: PopoverScreen {
        if case .detail = screen, detailFromArchive { return .archive }
        return .list
    }

    /// Leaves the detail or archive page; returns the focus target for the page underneath
    /// (the list row, or the archive row the detail was opened from).
    @discardableResult
    mutating func back() -> PopoverFocus? {
        sheet = nil
        confirm = nil
        defer { detailFromArchive = false }
        if case .detail(let id) = screen, detailFromArchive {
            screen = .archive
            return .archiveRow(id)
        }
        screen = .list
        return selection.map(PopoverFocus.row)
    }

    mutating func present(_ sheet: PopoverSheet, returnFocus: PopoverFocus?) {
        confirm = nil
        self.sheet = sheet
        sheetReturnFocus = returnFocus
    }

    @discardableResult
    mutating func dismissSheet() -> PopoverFocus? {
        sheet = nil
        confirm = nil
        defer { sheetReturnFocus = nil }
        return sheetReturnFocus
    }

    mutating func present(_ confirm: PopoverConfirm) { self.confirm = confirm }
    mutating func dismissConfirm() { confirm = nil }

    /// §11.7 Esc: dialog → sheet → detail or archive → close the popover (unless pinned).
    mutating func escape(pinned: Bool) -> EscapeOutcome {
        if confirm != nil {
            confirm = nil
            return .closedConfirm
        }
        if sheet != nil { return .closedSheet(returnFocus: dismissSheet()) }
        if screen != .list { return .popped(returnFocus: back()) }
        return pinned ? .ignored : .closePopover
    }

    /// §11.7 ↑ / ↓ over the visible rows; starts at the first or last row.
    mutating func moveSelection(by delta: Int, in rows: [ItemID]) {
        selection = Self.nextSelection(selection, by: delta, in: rows)
    }

    static func nextSelection(_ selection: ItemID?, by delta: Int, in rows: [ItemID]) -> ItemID? {
        guard let selection, let index = rows.firstIndex(of: selection) else {
            return delta >= 0 ? rows.first : rows.last
        }
        return rows[max(0, min(rows.count - 1, index + delta))]
    }
}

/// Popover 与其他窗口共用 AM-031 的全局提示条。
typealias PopoverToast = AppToast
typealias PopoverToastCenter = AppToastCenter

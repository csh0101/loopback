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

    enum EscapeOutcome: Equatable {
        case closedConfirm
        case closedSheet(returnFocus: PopoverFocus?)
        /// Back to the list; focus returns to this row (§11.7).
        case poppedToList(returnFocus: PopoverFocus?)
        case closePopover
        /// Pinned: Esc does not close the popover (§11.2).
        case ignored
    }

    mutating func openDetail(_ id: ItemID) {
        selection = id
        sheet = nil
        confirm = nil
        screen = .detail(id)
    }

    mutating func openArchive() {
        sheet = nil
        confirm = nil
        screen = .archive
    }

    /// Leaves the detail or archive page; returns the focus target for the list.
    @discardableResult
    mutating func backToList() -> PopoverFocus? {
        sheet = nil
        confirm = nil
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
        if screen != .list { return .poppedToList(returnFocus: backToList()) }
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

/// One toast (SPEC §11.8). Undo and 「查看」 toasts stay 5 s, plain ones 2.8 s.
struct PopoverToast: Equatable, Identifiable {
    enum Action: Equatable {
        case none
        case undo(token: String)
        case view(ItemID)
    }

    let id: Int
    let text: String
    let action: Action
    var duration: TimeInterval { action == .none ? 2.8 : 5 }
}

/// Holds at most one toast; a new one replaces the old (§11.8).
@MainActor
@Observable
final class PopoverToastCenter {
    private(set) var current: PopoverToast?
    @ObservationIgnored private var counter = 0
    @ObservationIgnored private var timer: Task<Void, Never>?
    /// Tests turn the timer off and inspect `current.duration`.
    @ObservationIgnored var autoDismiss = true

    func show(_ text: String, action: PopoverToast.Action = .none) {
        counter += 1
        let toast = PopoverToast(id: counter, text: text, action: action)
        current = toast
        timer?.cancel()
        guard autoDismiss else { return }
        timer = Task { [weak self] in
            try? await Task.sleep(for: .seconds(toast.duration))
            guard !Task.isCancelled else { return }
            self?.dismiss(id: toast.id)
        }
    }

    func dismiss(id: Int? = nil) {
        guard let current, id == nil || current.id == id else { return }
        self.current = nil
        timer?.cancel()
    }
}

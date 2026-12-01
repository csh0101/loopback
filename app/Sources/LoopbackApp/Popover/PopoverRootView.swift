import SwiftUI

// Use the property wrapper provided by macOS 14, including on CLT-only builders.
typealias PopoverState<Value> = SwiftUI.State<Value>

struct PopoverRootView: View {
    let env: AppEnvironment
    @PopoverState private var controller: PopoverController
    @FocusState private var focus: PopoverFocus?
    @Environment(\.colorSchemeContrast) private var contrast
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    init(env: AppEnvironment) {
        self.env = env
        _controller = PopoverState(initialValue: PopoverController(env: env))
    }

    var body: some View {
        ZStack(alignment: .bottom) {
            VStack(spacing: 0) {
                switch controller.nav.screen {
                case .list: PopoverToolbar(controller: controller, focus: $focus)
                case .archive: PopoverNavBar(title: "已闭环事项", focus: $focus, back: controller.backToList)
                case .detail: PopoverNavBar(title: "事项详情", focus: $focus, back: controller.backToList)
                }
                ShellBannerView(env: env)
                Group {
                    switch controller.nav.screen {
                    case .list: PopoverListView(controller: controller, focus: $focus)
                    case .archive: PopoverArchiveView(controller: controller, focus: $focus)
                    case .detail(let id): PopoverDetailView(controller: controller, itemID: id, focus: $focus)
                    }
                }
                .frame(maxHeight: .infinity)
                .disabled(controller.isStale)
                .opacity(controller.isStale ? 0.55 : 1)
                ShellStatusBarView(env: env, openArchive: controller.openArchive)
            }
            .disabled(modal)
            .accessibilityHidden(modal)
            .environment(\.popoverLayerActive, !modal)
            if let sheet = controller.nav.sheet {
                Color.black.opacity(0.35).onTapGesture { controller.dismissSheet() }
                PopoverSheetView(controller: controller, sheet: sheet, focus: $focus)
                    .transition(.move(edge: .bottom))
                    .disabled(controller.nav.confirm != nil || controller.isStale || controller.sheetBusy || controller.replyStatus == .sending)
                    .accessibilityHidden(controller.nav.confirm != nil)
            }
            if let confirm = controller.nav.confirm {
                Color.black.opacity(0.45).onTapGesture { controller.dismissConfirm() }
                PopoverConfirmView(controller: controller, confirm: confirm, focus: $focus)
                    .frame(maxHeight: .infinity)
                    .disabled(controller.isStale)
            }
            if let toast = controller.toasts.current {
                PopoverToastView(controller: controller, toast: toast, focus: $focus)
                    .padding(.bottom, modal ? 8 : 36)
                    .disabled(modal || controller.isStale)
                    .allowsHitTesting(!modal)
                    .accessibilityHidden(modal)
            }
        }
        .frame(width: PopoverMetrics.width, height: PopoverMetrics.height)
        .background {
            ZStack {
                Rectangle().fill(.ultraThinMaterial)
                LinearGradient(colors: [.blue.opacity(0.08), .clear, .orange.opacity(0.03), .red.opacity(0.04)],
                               startPoint: .topLeading, endPoint: .bottomTrailing)
            }
        }
        .preferredColorScheme(.dark)
        .environment(\.popoverPalette, contrast == .increased ? .increased : .standard)
        .animation(PopoverMetrics.motion(220, reduce: reduceMotion), value: controller.nav.sheet)
        .onChange(of: controller.model.snapshot) { old, new in
            // A full snapshot replaces the entire working set. Only deltas produce event toasts.
            if old.rev == new.rev, old.items != new.items { controller.itemsChanged(from: old.items, to: new.items) }
            else if old.rev != new.rev, case .detail(let id) = controller.nav.screen {
                Task { await controller.refreshDetail(id) }
            }
        }
        .onChange(of: focus) { _, key in
            if case .row(let id) = key { controller.nav.selection = id }
            if case .archiveRow(let id) = key { controller.archiveSelection = id }
        }
        .onChange(of: controller.focusRequest) { _, key in
            if let key { focus = key; controller.focusRequest = nil }
        }
        .onKeyPress(.upArrow) { controller.handleKey(.up) ? .handled : .ignored }
        .onKeyPress(.downArrow) { controller.handleKey(.down) ? .handled : .ignored }
        // Esc 不在这里处理（AM-035）：外壳 ShellPopoverController 的事件监听是唯一入口，经 AppEnvironment.popoverEscape
        // 交给 handleKey(.escape)。SwiftUI 响应链再处理一次会让同一次按键退两层。
        .task {
            while !Task.isCancelled {
                controller.tick()
                do { try await Task.sleep(for: .seconds(60)) } catch { return }
            }
        }
    }

    private var modal: Bool { controller.nav.sheet != nil || controller.nav.confirm != nil }
}

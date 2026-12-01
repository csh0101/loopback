import SwiftUI

/// §11.2. Archive and settings shortcuts in the 30-point footer.
struct ShellStatusBarView: View {
    let env: AppEnvironment
    let openArchive: () -> Void

    var body: some View {
        TimelineView(.periodic(from: .now, by: 1)) { context in
            HStack {
                Button(action: openArchive) { Image(systemName: "tray") }
                    .accessibilityLabel("查看已闭环事项").help("已闭环事项")
                Spacer()
                if env.model.connection.isConnected {
                    let warnings = StatusBarPresentation.warnings(serviceAccepting: env.model.service?.accepting,
                        sources: env.model.sources.map { SourceHealth($0, since: ShellRuntime.shared.disconnectedSince[$0.id]) }, now: context.date)
                    ForEach(Array(warnings.enumerated()), id: \.offset) { _, warning in
                        Button {
                            env.openSettings(warning.settingsTarget == .agents ? .agents : .connectors, nil)
                        } label: { Image(systemName: "exclamationmark.triangle").foregroundStyle(.orange) }
                        .accessibilityLabel(warning.label).help(warning.label)
                    }
                }
            }
            .buttonStyle(.borderless)
            .padding(.horizontal, 8)
        }
        .frame(height: 30)
        .overlay(alignment: .top) { Divider() }
    }
}

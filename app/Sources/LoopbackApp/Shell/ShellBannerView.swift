import SwiftUI

/// §11.2 and §16. Recovery actions remain available above the stale snapshot.
struct ShellBannerView: View {
    let env: AppEnvironment

    var body: some View {
        if let banner = ShellBannerPresentation.banner(connection: env.model.connection, startFailure: ShellRuntime.shared.startServiceFailed, lastError: env.model.lastErrorMessage) {
            VStack(alignment: .leading, spacing: 4) {
                Label(banner.title, systemImage: "exclamationmark.triangle")
                HStack {
                    actionButton(banner.primary)
                    actionButton(banner.secondary)
                }
            }
            .font(.system(size: 12))
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(8)
        }
    }

    @ViewBuilder private func actionButton(_ button: ShellBannerButton?) -> some View {
        if let button {
            Button(button.title) {
                if button.action == .startService { env.startService() }
                else { ShellRuntime.shared.perform(button.action) }
            }
        }
    }
}

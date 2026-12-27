import OctoKit
import OctoRPC
import SwiftUI

/// The window: the browser, or what keeps the backend from serving.
struct RootView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        let backend = model.backend
        Group {
            switch backend.state {
            case .failed:
                BackendFailureView(failure: backend.failure)
            case .stopping:
                Busy(text: "Stopping…")
            default:
                if backend.locked {
                    ContentUnavailableView(
                        "Octobucket Is Locked", systemImage: "lock.fill",
                        description: Text("Unlocking on this Mac is not available yet."))
                } else if backend.readyCount == 0 {
                    Busy(text: "Starting…")
                } else {
                    MainView()
                }
            }
        }
        .onChange(of: model.lock.locked, initial: true) { LockSupport.apply() }
        .task(id: backend.readyCount) {
            guard backend.readyCount > 0 else { return }
            await model.backendReady()
        }
    }
}

struct BackendFailureView: View {
    @Environment(AppModel.self) private var model
    let failure: BackendProcess.Failure?

    var body: some View {
        ContentUnavailableView {
            Label("Octobucket Cannot Start", systemImage: "exclamationmark.triangle")
        } description: {
            Text(failure.map(BackendTexts.failure) ?? "")
        } actions: {
            switch failure {
            case .crashedTooOften, .launch:
                Button("Restart Backend") { Task { await model.backend.restart() } }
                    .buttonStyle(.borderedProminent)
            default:
                EmptyView()
            }
            Button("Quit") { NSApp.terminate(nil) }
        }
    }
}

private struct Busy: View {
    let text: LocalizedStringKey

    var body: some View {
        HStack(spacing: 8) {
            ProgressView()
                .controlSize(.small)
            Text(text)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

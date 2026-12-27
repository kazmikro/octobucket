import OctoKit
import OctoRPC
import SwiftUI

/// Gives an access key of the provider access to the bucket: the fields and
/// the levels come from the profile (keyGrants params), the check and the
/// statement from the backend. Only the editor's text changes (`onAdded`).
struct KeyGrantSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let connectionId: String
    let bucket: String
    let params: KeyGrantParams
    let policy: String
    let onAdded: (String) -> Void

    @State private var values: [String: String] = [:]
    @State private var touched: Set<String> = []
    @State private var level = ""
    @State private var check: KeyGrantCheck?
    @State private var busy = false
    @State private var error: RPCError?

    var body: some View {
        SheetScaffold(
            String(localized: "Give a Key Access"),
            subtitle: String(
                localized:
                    "The policy will let this key read the bucket, or read and change it. Name a key of another project: a key reaches every bucket of its own project anyway."
            ), width: 460
        ) {
            ForEach(params.fields) { f in
                VStack(alignment: .leading, spacing: 4) {
                    Text(BackendTexts.providerText(f.label)).font(.callout.weight(.medium))
                    TextField(
                        BackendTexts.providerText(f.label), text: binding(f.id),
                        prompt: Text(f.placeholderText.map(BackendTexts.providerText) ?? f.placeholder ?? "")
                    )
                    .labelsHidden()
                    .textFieldStyle(.roundedBorder)
                    .font(f.monospace == true ? .body.monospaced() : .body)
                    .invalid(problem(f.id) != nil)
                    if let p = problem(f.id) {
                        Text(p).errorText()
                    }
                }
            }
            Picker("Access", selection: $level) {
                ForEach(params.levels, id: \.self) { l in
                    Text(BackendTexts.keyGrantLevelName(l) ?? l).tag(l)
                }
            }
            .pickerStyle(.segmented)
            Text("The access starts once the policy is saved.").noteText()
            if let error {
                Text(BackendTexts.errorText(error)).errorText()
            }
        } leading: {
            if busy {
                ProgressView().controlSize(.small)
            }
        } buttons: {
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
            Button("Add to Policy") { Task { await add() } }
                .keyboardShortcut(.defaultAction)
                .disabled(!valid || busy)
        }
        .onAppear { level = params.levels.first ?? "" }
        .task(id: CheckKey(values: values, level: level)) {
            check = nil
            try? await Task.sleep(for: .milliseconds(250))
            guard !Task.isCancelled else { return }
            do {
                check = try await model.api.bucketCheckKeyGrant(
                    connectionId: connectionId, bucket: bucket, values: values, level: level)
                error = nil
            } catch {
                self.error = error as? RPCError
            }
        }
    }

    private struct CheckKey: Hashable {
        let values: [String: String]
        let level: String
    }

    private var valid: Bool {
        guard let c = check else { return false }
        return c.reason == nil
    }

    private func binding(_ id: String) -> Binding<String> {
        Binding {
            values[id] ?? ""
        } set: { v in
            values[id] = v
            touched.insert(id)
        }
    }

    /// The problem of a field the user changed.
    private func problem(_ id: String) -> String? {
        guard let c = check, c.field == id, let r = c.reason, touched.contains(id) else { return nil }
        return BackendTexts.detail(r, c.params) ?? r
    }

    private func add() async {
        busy = true
        defer { busy = false }
        do {
            let text = try await model.api.bucketAddKeyGrant(
                connectionId: connectionId, bucket: bucket, policy: policy, values: values, level: level)
            onAdded(text)
            dismiss()
        } catch {
            self.error = error as? RPCError
        }
    }
}

import OctoKit
import OctoRPC
import SwiftUI

/// Copy To… / Move To…: the destination picked as connection, bucket and a
/// folder typed in, judged by `copy.check` as it changes.
struct CopyDestinationSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let source: AppModel.CopySource

    @State private var mode = CopyInput.Mode.copy
    @State private var connectionId = ""
    @State private var bucket = ""
    @State private var folder = ""
    @State private var problem: CheckResult?
    @State private var checkError: RPCError?
    @State private var checking = false

    var body: some View {
        let connections = model.connections
        SheetScaffold(
            mode == .move ? String(localized: "Move To") : String(localized: "Copy To"),
            subtitle: String(
                AttributedString(
                    localized:
                        "^[\(source.keys.count + source.prefixes.count) item](inflect: true) from \(origin)"
                ).characters)
        ) {
            Picker("Action", selection: $mode) {
                Text("Copy").tag(CopyInput.Mode.copy)
                Text("Move").tag(CopyInput.Mode.move)
            }
            .pickerStyle(.segmented)
            .labelsHidden()
            Form {
                Picker("Connection", selection: $connectionId) {
                    ForEach(connections.items) { c in
                        Text(c.name).tag(c.id)
                    }
                }
                if model.hasBuckets(connectionId) {
                    Picker("Bucket", selection: $bucket) {
                        ForEach(connections.buckets[connectionId]?.value ?? [], id: \.name) { b in
                            Text(b.name).tag(b.name)
                        }
                    }
                }
                LabeledContent("Folder") {
                    TextField("Folder", text: $folder, prompt: Text("Top of the bucket"))
                        .labelsHidden()
                        .font(.callout.monospaced())
                        .frame(width: 200)
                }
            }
            .formStyle(.grouped)
            .frame(height: model.hasBuckets(connectionId) ? 150 : 110)
            Group {
                if let p = problem, let reason = p.reason {
                    Label(BackendTexts.detail(reason, p.params) ?? reason, systemImage: "nosign")
                        .foregroundStyle(Palette.dangerText)
                } else if let e = checkError {
                    Label(BackendTexts.errorText(e), systemImage: "exclamationmark.triangle")
                        .foregroundStyle(Palette.dangerText)
                }
            }
            .fixedSize(horizontal: false, vertical: true)
        } leading: {
            if checking {
                ProgressView().controlSize(.small)
            }
        } buttons: {
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
            Button(mode == .move ? "Move" : "Copy") {
                let dest = destination
                let src = source
                let m = mode
                dismiss()
                Task { await model.copy(src, to: dest, typed: !folder.isEmpty, mode: m) }
            }
            .keyboardShortcut(.defaultAction)
            .disabled(
                checking || problem?.reason != nil || checkError != nil || connectionId.isEmpty
                    || (model.hasBuckets(connectionId) && bucket.isEmpty))
        }
        .onAppear {
            connectionId = source.location.connectionId
            bucket = source.location.bucket ?? ""
        }
        .task(id: connectionId) {
            guard !connectionId.isEmpty, model.hasBuckets(connectionId) else {
                bucket = ""
                return
            }
            if model.connections.buckets[connectionId]?.value == nil {
                await model.connections.loadBuckets(connectionId)
            }
            let names = model.connections.buckets[connectionId]?.value?.map(\.name) ?? []
            if !names.contains(bucket) {
                bucket = names.first ?? ""
            }
        }
        .task(id: [connectionId, bucket, folder, mode.rawValue]) {
            try? await Task.sleep(for: .milliseconds(250))
            guard !Task.isCancelled, !connectionId.isEmpty else { return }
            checking = true
            defer { checking = false }
            let input = CopyInput(
                source: source.location, keys: source.keys, prefixes: source.prefixes,
                dest: destination, typed: !folder.isEmpty, mode: mode)
            do {
                problem = try await model.copies.check(input)
                checkError = nil
            } catch {
                problem = nil
                checkError = error as? RPCError
            }
        }
    }

    private var destination: Location {
        var prefix = folder.trimmingCharacters(in: .whitespaces)
        if !prefix.isEmpty && !prefix.hasSuffix("/") {
            prefix += "/"
        }
        return Location(connectionId: connectionId, bucket: model.hasBuckets(connectionId) ? bucket : nil, prefix: prefix)
    }

    private var origin: String {
        let l = source.location
        return [l.bucket, l.prefix.isEmpty ? nil : l.prefix].compactMap { $0 }.joined(separator: "/")
    }
}

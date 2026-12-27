import OctoKit
import OctoRPC
import SwiftUI

/// Check Whole Folder… (like the Qt EncryptionScanDialog): how a folder's
/// objects are encrypted, for all of them or a random sample; the only place
/// where the number of requests grows with the folder, so it says how many.
struct EncryptionScanSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let location: Location

    @State private var objects: Int?
    @State private var summary: EncryptionSummary?
    @State private var sampling = false
    @State private var sampleSize = 500
    @State private var shown: String?
    @State private var error: RPCError?

    var body: some View {
        let scan = model.scans.scan(for: location)
        SheetScaffold(
            String(localized: "Check Encryption"),
            subtitle: location.prefix.isEmpty
                ? String(localized: "The whole bucket “\(location.bucket ?? "")”.")
                : String(localized: "Folder “\(location.prefix)” of the bucket “\(location.bucket ?? "")”.")
        ) {
            if scan?.running != true {
                choice
            }
            if let scan {
                progress(scan)
                results(scan.counts ?? summary?.counts ?? [:])
            } else if let summary, summary.known > 0 {
                results(summary.counts)
            }
            Text(
                "“Not detected” means the server reports no encryption; it does not show encryption done before upload or silently by the provider."
            )
            .noteText().fixedSize(horizontal: false, vertical: true)
            if let error {
                Text(BackendTexts.errorText(error)).errorText()
            }
        } buttons: {
            Button("Close", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
            if let scan, scan.running {
                Button("Stop") { Task { try? await model.scans.cancel(scan) } }
            } else {
                Button(scan?.state == "done" ? "Check Again" : "Check") { Task { await start() } }
                    .keyboardShortcut(.defaultAction)
                    .disabled(model.scans.running)
            }
        }
        .task { await count() }
        .onChange(of: scan?.state) { _, state in
            guard state != "running" else { return }
            // What it found shows in the listing now.
            Task {
                await count()
                if model.browser.location?.bucket == location.bucket {
                    model.browser.reload()
                }
            }
        }
    }

    private var choice: some View {
        VStack(alignment: .leading, spacing: 8) {
            if let objects, let summary {
                Text(
                    String(AttributedString(localized: "^[\(objects) object](inflect: true).").characters) + " "
                        + String(localized: "Known already: \(summary.known).") + " "
                        + String(
                            localized:
                                "A full check takes about \(max(objects - summary.known, 0)) HEAD requests (two for an object under an SSE-C key)."
                        )
                )
                .fixedSize(horizontal: false, vertical: true)
            } else {
                ProgressView("Counting the objects…").controlSize(.small)
            }
            Picker("", selection: $sampling) {
                Text("Check every object").tag(false)
                Text("Check a random sample").tag(true)
            }
            .pickerStyle(.radioGroup)
            .labelsHidden()
            if sampling {
                HStack {
                    Text("Sample size")
                    TextField("", value: $sampleSize, format: .number)
                        .multilineTextAlignment(.trailing)
                        .frame(width: 70)
                    Text("objects")
                }
                Text("A sample answers “does it look consistent?” quickly; it proves nothing about the objects it did not pick.")
                    .noteText().fixedSize(horizontal: false, vertical: true)
            }
            Text("A check that was stopped continues where it stopped: what it found is remembered.")
                .noteText()
        }
    }

    private func progress(_ s: EncryptionScan) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            if s.running {
                if s.kind == "sample" && s.checked == 0 {
                    ProgressView().progressViewStyle(.linear)
                } else {
                    ProgressView(value: Double(s.checked), total: Double(max(s.kind == "sample" ? s.selected : s.listed, 1)))
                }
            }
            Text(status(s)).foregroundStyle(s.state == "failed" ? AnyShapeStyle(Palette.dangerText) : AnyShapeStyle(.secondary))
        }
    }

    private func status(_ s: EncryptionScan) -> String {
        let head =
            switch s.state {
            case "running": String(localized: "Checking…")
            case "canceled": String(localized: "Stopped.")
            case "failed": String(localized: "Failed.")
            default: String(localized: "Done.")
            }
        let cover =
            s.kind == "sample"
            ? String(localized: "Checked \(s.checked) of a sample of \(s.selected) (of \(s.listed) objects).")
            : String(localized: "Checked \(s.checked) of \(s.listed) objects.")
        var text = head + " " + cover + " " + String(localized: "HEAD requests: \(s.requests), answers already known: \(s.cached).")
        if s.failed > 0 {
            text += " " + String(localized: "Could not check: \(s.failed).")
        }
        if s.state == "failed", let m = s.message {
            text += " " + m
        }
        return text
    }

    @ViewBuilder
    private func results(_ counts: [String: Int]) -> some View {
        let modes = counts.filter { $0.value > 0 }.sorted { $0.key < $1.key }
        if !modes.isEmpty {
            Card {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(modes, id: \.key) { mode, n in
                        DisclosureGroup(
                            isExpanded: Binding {
                                shown == mode
                            } set: {
                                shown = $0 ? mode : nil
                            }
                        ) {
                            FoundList(location: location, mode: mode)
                        } label: {
                            HStack {
                                EncryptionChip(encryption: Encryption(mode: mode), keys: model.keys)
                                Spacer()
                                Text("\(n)").monospacedDigit()
                            }
                        }
                    }
                }
            }
        }
    }

    private func count() async {
        guard let b = location.bucket else { return }
        do {
            async let c = model.api.objectCount(connectionId: location.connectionId, bucket: b, prefix: location.prefix)
            async let s = model.api.encryptionSummary(connectionId: location.connectionId, bucket: b, prefix: location.prefix)
            objects = try await c.objects
            summary = try await s
        } catch {
            self.error = error as? RPCError
        }
    }

    private func start() async {
        do {
            try await model.scans.start(location, sample: sampling ? max(sampleSize, 1) : nil)
            error = nil
        } catch {
            self.error = error as? RPCError
        }
    }
}

/// The objects remembered with one mode, page by page (`encryption.find`).
private struct FoundList: View {
    @Environment(AppModel.self) private var model
    let location: Location
    let mode: String
    @State private var items: [EncryptionFound.Item] = []
    @State private var next: String?
    @State private var loaded = false

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            ForEach(items, id: \.self) { i in
                HStack {
                    Text(i.key).font(.noteMono).lineLimit(1).truncationMode(.middle)
                    Spacer()
                    if let k = model.keys.key(i.encryption.keyId) {
                        Text(k.name).noteText()
                    }
                }
            }
            if next != nil {
                Button("Show More") { Task { await load() } }.controlSize(.small)
            }
        }
        .task { if !loaded { await load() } }
    }

    private func load() async {
        guard let b = location.bucket,
            let r = try? await model.api.encryptionFind(
                connectionId: location.connectionId, bucket: b, prefix: location.prefix, mode: mode, after: next, limit: 50)
        else { return }
        items += r.items
        next = r.next.flatMap { $0.isEmpty ? nil : $0 }
        loaded = true
    }
}

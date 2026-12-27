import OctoKit
import OctoRPC
import SwiftUI

/// What is selected in the browser; an object is read with `object.head`.
struct InspectorView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        let ids = model.selection
        let browser = model.browser
        Group {
            if model.mode != .objects {
                if let v = model.selectedVersion, let loc = browser.location {
                    VersionInspector(location: loc, version: v)
                        .id(v.id)
                } else {
                    ContentUnavailableView(
                        model.mode == .versions ? "No Version Selected" : "Select Deleted Objects to Restore",
                        systemImage: "clock.arrow.circlepath")
                }
            } else if ids.count > 1 {
                ContentUnavailableView(
                    String(AttributedString(localized: "^[\(ids.count) item](inflect: true) selected").characters),
                    systemImage: "square.stack")
            } else if let id = ids.first, let row = browser.row(id), let loc = browser.location {
                if row.isFolder {
                    FolderInspector(row: row)
                } else {
                    ObjectInspector(location: loc, row: row)
                        .id(id)
                }
            } else {
                ContentUnavailableView("No Selection", systemImage: "doc")
            }
        }
    }
}

private struct FolderInspector: View {
    let row: ObjectBrowser.Row

    var body: some View {
        InspectorPage {
            Header(name: row.name, isFolder: true, detail: String(localized: "Folder"))
            InfoGroup(
                title: String(localized: "General"),
                rows: [
                    InfoRow(label: String(localized: "Prefix"), value: .mono(row.id, lines: 3))
                ])
        }
    }
}

private struct ObjectInspector: View {
    @Environment(AppModel.self) private var model
    let location: Location
    let row: ObjectBrowser.Row
    @State private var head: ObjectHead?
    @State private var error: RPCError?

    var body: some View {
        InspectorPage {
            Header(name: row.name, isFolder: false, detail: detail)
            if let e = error {
                GroupedRows(density: .compact, surface: .filled) {
                    HStack(alignment: .top, spacing: 8) {
                        Image(systemName: "exclamationmark.triangle")
                            .foregroundStyle(Tone.warning.ink)
                            .accessibilityHidden(true)
                        Text(BackendTexts.errorText(e))
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .padding(.vertical, 8)
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                if e.kind == RPCError.Kind.keyRequired || e.kind == RPCError.Kind.keyMismatch, location.bucket != nil {
                    KeyPickSection(location: location, key: row.id, versionId: nil, grouped: true) { enc, keyId in
                        model.browser.setEncryption(row.id, enc)
                        await load(keyId: keyId)
                    }
                }
            }
            if let h = head {
                if let enc = h.encryption, !enc.mode.isEmpty {
                    InfoGroup(title: String(localized: "Encryption"), rows: encryptionRows(enc))
                }
                InfoGroup(title: String(localized: "General"), rows: generalRows(h))
                if nonEmpty(h.lockMode) != nil || h.legalHold == true {
                    InfoGroup(title: String(localized: "Object Lock"), rows: lockRows(h))
                }
                if let meta = h.metadata, !meta.isEmpty {
                    InfoGroup(
                        title: String(localized: "Metadata"),
                        rows: meta.keys.sorted().map {
                            InfoRow(label: $0, value: .text(meta[$0] ?? ""))
                        })
                }
            } else if error == nil {
                GroupedRows(density: .compact, surface: .filled) {
                    ProgressView()
                        .controlSize(.small)
                        .frame(maxWidth: .infinity, minHeight: 44)
                }
            }
        }
        .task { await load(keyId: nil) }
    }

    private func encryptionRows(_ enc: Encryption) -> [InfoRow] {
        var rows = [InfoRow(label: String(localized: "Mode"), value: .chip(enc, model.keys))]
        if let k = model.keys.key(enc.keyId) {
            rows.append(InfoRow(label: String(localized: "Key"), value: .text(k.name)))
            rows.append(InfoRow(label: String(localized: "Fingerprint"), value: .mono(fingerprint(k.fingerprint))))
        }
        if let k = enc.kmsKeyId, !k.isEmpty {
            rows.append(InfoRow(label: String(localized: "KMS Key"), value: .mono(k, lines: 3)))
        }
        return rows
    }

    private func generalRows(_ h: ObjectHead) -> [InfoRow] {
        var rows: [InfoRow] = []
        if let c = nonEmpty(h.storageClass) {
            rows.append(InfoRow(label: String(localized: "Storage Class"), value: .text(c)))
        }
        if let t = nonEmpty(h.contentType) {
            rows.append(InfoRow(label: String(localized: "Content Type"), value: .text(t)))
        }
        if let e = nonEmpty(h.etag) {
            rows.append(InfoRow(label: String(localized: "ETag"), value: .mono(e, truncation: .middle)))
        }
        if let v = nonEmpty(h.versionId) {
            rows.append(InfoRow(label: String(localized: "Version ID"), value: .mono(v)))
        }
        rows.append(InfoRow(label: String(localized: "Key"), value: .mono(h.key, lines: 3, truncation: .middle)))
        return rows
    }

    private func lockRows(_ h: ObjectHead) -> [InfoRow] {
        var rows: [InfoRow] = []
        if let m = nonEmpty(h.lockMode) {
            rows.append(InfoRow(label: String(localized: "Retention"), value: .text(m.capitalized)))
        }
        if let until = h.retainUntil {
            rows.append(InfoRow(label: String(localized: "Until"), value: .text(Formats.date(until))))
        }
        if h.legalHold == true {
            rows.append(InfoRow(label: String(localized: "Legal Hold"), value: .text(String(localized: "On"))))
        }
        return rows
    }

    private func load(keyId: String?) async {
        do {
            head = try await model.api.objectHead(
                connectionId: location.connectionId, bucket: location.bucket, key: row.id, keyId: keyId)
            error = nil
            if let e = head?.encryption {
                model.browser.setEncryption(row.id, e)
            }
        } catch {
            let e = error as? RPCError ?? RPCError(message: "\(error)", kind: RPCError.Kind.internal)
            if !e.isCanceled {
                self.error = e
            }
        }
    }

    private var detail: String {
        var parts: [String] = []
        if let s = head?.size ?? row.size {
            parts.append(s.formatted(.byteCount(style: .file)))
        }
        if let m = head?.lastModified ?? row.modified {
            parts.append(String(localized: "modified \(Formats.date(m))"))
        }
        return parts.joined(separator: " · ")
    }

    private func nonEmpty(_ s: String?) -> String? {
        guard let s, !s.isEmpty else { return nil }
        return s
    }
}

private struct Header: View {
    let name: String
    let isFolder: Bool
    let detail: String

    var body: some View {
        HStack(spacing: 10) {
            ObjectIcon(isFolder: isFolder)
            VStack(alignment: .leading, spacing: 2) {
                Text(name)
                    .fontWeight(.semibold)
                    .lineLimit(3)
                    .textSelection(.enabled)
                Text(detail)
                    .noteText()
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Palette.groupFill, in: .rect(cornerRadius: 10))
    }
}

/// The inspector's page: 12 pt text, groups filled on the plain background.
private struct InspectorPage<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                content
            }
            .font(.callout)
            .padding(.horizontal, 14)
            .padding(.vertical, 12)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}

private struct InfoRow {
    enum Value {
        case text(String)
        case mono(String, lines: Int = 1, truncation: Text.TruncationMode = .tail)
        case chip(Encryption, Keys)
    }

    let label: String
    let value: Value
}

private struct InfoGroup: View {
    let title: String
    let rows: [InfoRow]

    var body: some View {
        GroupedRows(title, density: .compact, surface: .filled) {
            ForEach(Array(rows.enumerated()), id: \.offset) { i, row in
                if i > 0 {
                    Divider()
                }
                FormRow(row.label, labelWidth: 104) { content(row.value) }
            }
        }
    }

    @ViewBuilder
    private func content(_ value: InfoRow.Value) -> some View {
        switch value {
        case .text(let s):
            Text(s)
                .multilineTextAlignment(.trailing)
                .textSelection(.enabled)
        case .mono(let s, let lines, let truncation):
            Text(s)
                .font(.noteMono)
                .foregroundStyle(Palette.strongSecondary)
                .lineLimit(lines)
                .truncationMode(truncation)
                .multilineTextAlignment(.trailing)
                .textSelection(.enabled)
        case .chip(let enc, let keys):
            EncryptionChip(encryption: enc, keys: keys)
        }
    }
}

/// An object that needs another customer key (design: "Another SSE-C key is
/// needed"): the user picks a saved key; Octobucket does not try keys itself.
struct KeyPickSection: View {
    @Environment(AppModel.self) private var model
    let location: Location
    let key: String
    let versionId: String?
    /// In the inspector's own groups rather than a `Form`'s section.
    var grouped = false
    let verified: (Encryption, String) async -> Void
    @State private var keyId = ""
    @State private var remember = true
    @State private var error: RPCError?
    @State private var busy = false

    var body: some View {
        Group {
            if grouped {
                GroupedRows(
                    String(localized: "Another SSE-C Key Is Needed"),
                    footer: String(localized: "Octobucket does not try keys on its own: pick the one the object was written with."),
                    density: .compact, surface: .filled
                ) {
                    if model.keys.items.isEmpty {
                        Text("No saved keys: import the key in Settings › SSE-C Keys.")
                            .foregroundStyle(.secondary)
                            .padding(.vertical, 8)
                    } else {
                        FormRow(String(localized: "Read with key"), labelWidth: 90) { picker }
                        Divider()
                        FormRow(String(localized: "Remember the key for this object"), labelWidth: 190) { remembering }
                        HStack {
                            if let error {
                                Text(BackendTexts.errorText(error)).errorText()
                            }
                            Spacer()
                            actions
                        }
                        .padding(.vertical, 6)
                    }
                }
            } else {
                Section {
                    if model.keys.items.isEmpty {
                        Text("No saved keys: import the key in Settings › SSE-C Keys.")
                            .foregroundStyle(.secondary)
                    } else {
                        Picker("Read with key", selection: $keyId) { options }
                        Toggle("Remember the key for this object", isOn: $remember)
                        HStack {
                            if let error {
                                Text(BackendTexts.errorText(error)).errorText()
                            }
                            Spacer()
                            actions
                        }
                    }
                } header: {
                    Text("Another SSE-C Key Is Needed")
                } footer: {
                    Text("Octobucket does not try keys on its own: pick the one the object was written with.")
                        .noteText()
                }
            }
        }
        .onAppear { keyId = keyId.isEmpty ? model.keys.items.first?.id ?? "" : keyId }
    }

    private var picker: some View {
        Picker("Read with key", selection: $keyId) { options }
            .labelsHidden()
    }

    private var remembering: some View {
        Toggle("Remember the key for this object", isOn: $remember)
            .labelsHidden()
    }

    @ViewBuilder
    private var options: some View {
        ForEach(model.keys.items) { k in
            Text(verbatim: "\(k.name) — \(fingerprint(k.fingerprint).prefix(9))").tag(k.id)
        }
    }

    @ViewBuilder
    private var actions: some View {
        if busy { ProgressView().controlSize(.small) }
        Button("Check") { Task { await verify() } }
            .disabled(keyId.isEmpty || busy)
    }

    private func verify() async {
        guard let bucket = location.bucket else { return }
        busy = true
        defer { busy = false }
        do {
            let e = try await model.api.encryptionVerify(
                connectionId: location.connectionId, bucket: bucket, key: key, versionId: versionId,
                keyId: keyId, remember: remember)
            error = nil
            await verified(e, keyId)
        } catch {
            self.error = error as? RPCError
        }
    }
}

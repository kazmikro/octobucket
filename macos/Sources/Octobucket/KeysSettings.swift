import AppKit
import OctoKit
import OctoRPC
import SwiftUI

/// Settings › SSE-C Keys (design: Keys): the saved customer keys, where each
/// is a default and where it encrypted objects.
struct KeysSettings: View {
    /// What is open from the start (the snapshots of the dialogs); the first
    /// key is selected for the ones that need a key.
    enum Start {
        case none, importKey, makeDefault, deleteKey, renameKey
    }

    @Environment(AppModel.self) private var model
    let start: Start
    @State private var started = false
    @State private var renameAtStart = false
    @State private var selection: String?
    @State private var importing = false
    @State private var deleting: SSECKey?
    @State private var settingDefault: SSECKey?
    @State private var error: RPCError?

    init(start: Start = .none) {
        self.start = start
    }

    var body: some View {
        let keys = model.keys
        VStack(alignment: .leading, spacing: 14) {
            Banner(.warning) {
                Text(
                    "The provider does not keep customer keys. Lose a key and the objects encrypted with it cannot be read. Keep a copy of every key somewhere other than this Mac."
                )
            }
            HStack(alignment: .top, spacing: 16) {
                VStack(spacing: 0) {
                    List(keys.items, selection: $selection) { k in
                        KeyRow(key: k)
                            .tag(k.id)
                    }
                    .listStyle(.bordered)
                    .frame(minHeight: 330)
                    HStack(spacing: 0) {
                        Button {
                            importing = true
                        } label: {
                            Image(systemName: "plus").frame(width: 24, height: 20)
                        }
                        .help("Import a Key")
                        .accessibilityLabel("Import a Key")
                        Divider().frame(height: 16)
                        Button {
                            deleting = keys.key(selection)
                        } label: {
                            Image(systemName: "minus").frame(width: 24, height: 20)
                        }
                        .disabled(!canDelete)
                        .help(deleteHelp)
                        .accessibilityLabel("Delete Key")
                        Spacer()
                        Text(String(AttributedString(localized: "^[\(keys.items.count) key](inflect: true) · Keychain").characters))
                            .noteText()
                            .padding(.trailing, 6)
                    }
                    .buttonStyle(.borderless)
                    .padding(.vertical, 3)
                }
                .frame(width: 320)
                Group {
                    if let k = keys.key(selection) {
                        KeyDetail(key: k, settingDefault: $settingDefault, error: $error, renameAtStart: renameAtStart)
                    } else {
                        ContentUnavailableView(
                            keys.items.isEmpty ? "No Keys" : "No Key Selected", systemImage: "key",
                            description: Text(
                                keys.items.isEmpty
                                    ? "Import a customer key to encrypt uploads with it (SSE-C)." : ""))
                    }
                }
                .frame(maxWidth: .infinity, alignment: .top)
            }
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 20)
        .frame(minWidth: 920, minHeight: 520)
        .task(id: model.backend.readyCount) {
            await keys.reload()
            keepSelection()
            applyStart()
        }
        .onChange(of: keys.items.map(\.id)) { keepSelection() }
        .sheet(isPresented: $importing) {
            KeyImportSheet { k in
                selection = k.id
            }
            .environment(model)
        }
        .sheet(item: $settingDefault) { k in
            KeyDefaultSheet(key: k)
                .environment(model)
        }
        .alert(
            deleteTitle,
            isPresented: Binding {
                deleting != nil
            } set: {
                if !$0 { deleting = nil }
            },
            presenting: deleting
        ) { k in
            Button("Delete", role: .destructive) { Task { await delete(k) } }
            Button("Cancel", role: .cancel) {}
                .keyboardShortcut(.defaultAction)
        } message: { k in
            Text(deleteMessage(k))
        }
        .alert(
            "Something Went Wrong",
            isPresented: Binding {
                error != nil
            } set: {
                if !$0 { error = nil }
            },
            presenting: error
        ) { _ in
            Button("OK") {}
        } message: { e in
            Text(BackendTexts.errorText(e))
        }
    }

    private func keepSelection() {
        let items = model.keys.items
        if let selection, items.contains(where: { $0.id == selection }) { return }
        selection = items.first?.id
    }

    private func applyStart() {
        guard !started else { return }
        started = true
        let first = model.keys.items.first
        switch start {
        case .none: break
        case .importKey: importing = true
        case .makeDefault: selection = first?.id; settingDefault = first
        case .deleteKey: selection = first?.id; deleting = first
        case .renameKey: selection = first?.id; renameAtStart = true
        }
    }

    private var canDelete: Bool {
        guard let k = model.keys.key(selection) else { return false }
        return (k.uses ?? []).isEmpty
    }

    private var deleteHelp: String {
        guard let k = model.keys.key(selection), !(k.uses ?? []).isEmpty else { return String(localized: "Delete Key") }
        return String(localized: "A key that is a default cannot be deleted: new uploads there would go without a key.")
    }

    private var deleteTitle: String {
        String(localized: "Delete Key “\(deleting?.name ?? "")”?")
    }

    private func deleteMessage(_ k: SSECKey) -> String {
        let objects = k.knownObjects ?? 0
        let places = k.places?.count ?? 0
        if objects > 0 || places > 0 {
            return String(
                AttributedString(
                    localized:
                        "Octobucket knows ^[\(objects) object](inflect: true) encrypted with this key, in ^[\(places) bucket](inflect: true). Without a copy of the key elsewhere they cannot be read any more. The key leaves the Keychain; Octobucket keeps no other copy."
                ).characters)
        }
        return String(localized: "The key leaves the Keychain; Octobucket keeps no other copy.")
    }

    private func delete(_ k: SSECKey) async {
        do {
            let known = (k.knownObjects ?? 0) > 0 || !(k.places ?? []).isEmpty
            try await model.api.keyDelete(
                id: k.id, confirmObjects: known ? k.knownObjects ?? 0 : nil, confirmPlaces: known ? k.places?.count ?? 0 : nil)
            selection = nil
        } catch {
            self.error = error as? RPCError
        }
        await model.keys.reload()
    }
}

private struct KeyRow: View {
    let key: SSECKey

    var body: some View {
        HStack(spacing: 10) {
            Image(systemName: "key")
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 1) {
                Text(key.name)
                    .fontWeight(.semibold)
                Text(fingerprint(key.fingerprint))
                    .font(.noteMono)
                    .foregroundStyle(.secondary)
            }
            Spacer()
            Text(usage)
                .noteText()
                .multilineTextAlignment(.trailing)
                .frame(maxWidth: 96, alignment: .trailing)
        }
        .padding(.vertical, 3)
    }

    private var usage: String {
        let uses = key.uses?.count ?? 0
        if uses > 0 {
            return String(AttributedString(localized: "Default in ^[\(uses) place](inflect: true)").characters)
        }
        return String(localized: "Not a default")
    }
}

/// A fingerprint in groups of four, as the design shows it.
func fingerprint(_ hex: String) -> String {
    stride(from: 0, to: hex.count, by: 4).map { i -> String in
        let start = hex.index(hex.startIndex, offsetBy: i)
        return String(hex[start..<(hex.index(start, offsetBy: 4, limitedBy: hex.endIndex) ?? hex.endIndex)])
    }.joined(separator: " ").uppercased()
}

private struct KeyDetail: View {
    @Environment(AppModel.self) private var model
    let key: SSECKey
    @Binding var settingDefault: SSECKey?
    @Binding var error: RPCError?
    let renameAtStart: Bool
    @State private var renaming = false
    @State private var newName = ""

    var body: some View {
        Form {
            Section {
                HStack(spacing: 12) {
                    Image(systemName: "key.fill")
                        .foregroundStyle(.white)
                        .frame(width: 32, height: 32)
                        .background(.tint, in: .rect(cornerRadius: 8))
                        .accessibilityHidden(true)
                    VStack(alignment: .leading) {
                        Text(key.name).font(.headline)
                        if let c = key.created {
                            Text("AES-256 · added \(Formats.date(c, month: .wide, time: false))")
                                .noteText()
                        }
                    }
                    Spacer()
                    Button("Rename…") {
                        newName = key.name
                        renaming = true
                    }
                }
                LabeledContent("Fingerprint") {
                    HStack {
                        Text(fingerprint(key.fingerprint))
                            .font(.body.monospaced())
                            .textSelection(.enabled)
                        Button {
                            NSPasteboard.general.clearContents()
                            NSPasteboard.general.setString(key.fingerprint, forType: .string)
                        } label: {
                            Image(systemName: "doc.on.doc")
                                .foregroundStyle(.tint)
                        }
                        .buttonStyle(.borderless)
                        .help("Copy Fingerprint")
                        .accessibilityLabel("Copy Fingerprint")
                    }
                }
            } footer: {
                Text("A hash of the key, not the key: compare it with your backup. Octobucket never shows the key itself.")
                    .noteText()
            }
            Section {
                ForEach(key.uses ?? [], id: \.self) { u in
                    HStack {
                        VStack(alignment: .leading) {
                            Text(place(u.connectionId, u.bucket))
                            Text(u.bucket == nil ? "Connection · for buckets without a key of their own" : "Bucket")
                                .noteText()
                        }
                        Spacer()
                        Button("Remove") { Task { await removeDefault(u) } }
                            .controlSize(.small)
                    }
                }
                Button("Make Default For…") { settingDefault = key }
            } header: {
                Text("Default · \(key.uses?.count ?? 0)")
            }
            if let places = key.places, !places.isEmpty {
                Section("Known Objects · \(key.knownObjects ?? 0)") {
                    ForEach(places, id: \.self) { p in
                        LabeledContent(
                            p.removed == true
                                ? String(localized: "\(p.connectionName ?? p.connectionId) (deleted) › \(p.bucket ?? "")")
                                : place(p.connectionId, p.bucket)
                        ) {
                            Text(Formats.integer(p.objects)).monospacedDigit()
                        }
                    }
                }
            }
        }
        .formStyle(.grouped)
        .onAppear {
            if renameAtStart {
                newName = key.name
                renaming = true
            }
        }
        .alert("Rename Key", isPresented: $renaming) {
            TextField("Name", text: $newName)
            Button("Rename") { Task { await rename() } }
            Button("Cancel", role: .cancel) {}
        }
    }

    private func place(_ connectionId: String, _ bucket: String?) -> String {
        let name = model.connections.connection(connectionId)?.name ?? connectionId
        return bucket.map { "\(name) › \($0)" } ?? name
    }

    private func rename() async {
        do {
            _ = try await model.api.keyRename(id: key.id, name: newName)
        } catch {
            self.error = error as? RPCError
        }
        await model.keys.reload()
    }

    private func removeDefault(_ u: KeyUse) async {
        do {
            if u.bucket != nil {
                try await model.api.keyClearDefault(connectionId: u.connectionId, bucket: u.bucket)
            } else {
                try await model.api.keySetDefault(connectionId: u.connectionId, bucket: nil, keyId: nil)
            }
        } catch {
            self.error = error as? RPCError
        }
        await model.keys.reload()
    }
}

/// Makes a key the default of a connection or of one of its buckets.
private struct KeyDefaultSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let key: SSECKey
    @State private var connectionId = ""
    @State private var bucket = ""
    @State private var error: RPCError?

    var body: some View {
        let connections = model.connections
        SheetScaffold(
            String(localized: "Make “\(key.name)” a Default"),
            subtitle: String(localized: "New objects there are encrypted with it, and it is tried on objects that need a key."),
            width: 420
        ) {
            Form {
                Picker("Connection", selection: $connectionId) {
                    ForEach(connections.items.filter { model.hasBuckets($0.id) }) { c in
                        Text(c.name).tag(c.id)
                    }
                }
                Picker("Where", selection: $bucket) {
                    Text("All buckets without a key of their own").tag("")
                    ForEach(connections.buckets[connectionId]?.value ?? [], id: \.name) { b in
                        Text(b.name).tag(b.name)
                    }
                }
            }
            .formStyle(.grouped)
            .frame(height: 120)
            if let error {
                Text(BackendTexts.errorText(error)).errorText()
            }
        } buttons: {
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
            Button("Make Default") { Task { await save() } }
                .keyboardShortcut(.defaultAction)
                .disabled(connectionId.isEmpty)
        }
        .onAppear {
            connectionId = connections.items.first { model.hasBuckets($0.id) }?.id ?? ""
        }
        .task(id: connectionId) {
            bucket = ""
            if !connectionId.isEmpty, connections.buckets[connectionId]?.value == nil {
                await connections.loadBuckets(connectionId)
            }
        }
    }

    private func save() async {
        do {
            try await model.api.keySetDefault(connectionId: connectionId, bucket: bucket.isEmpty ? nil : bucket, keyId: key.id)
            await model.keys.reload()
            dismiss()
        } catch {
            self.error = error as? RPCError
        }
    }
}

/// Sheet · Import an SSE-C key (design: KeyImport): pasted or from a file,
/// judged by `key.check` as it is typed; the field is cleared after import.
struct KeyImportSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let imported: (SSECKey) -> Void

    enum Source { case paste, file }

    @State private var source = Source.paste
    @State private var name = ""
    @State private var material = ""
    @State private var fileName: String?
    @State private var check: KeyCheck?
    @State private var hasCopy = false
    @State private var busy = false
    @State private var error: RPCError?

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 12) {
                Image(systemName: "key.fill")
                    .font(.title2)
                    .foregroundStyle(.white)
                    .frame(width: 40, height: 40)
                    .background(.tint, in: .rect(cornerRadius: 10))
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 2) {
                    Text("Import SSE-C Key").font(.sheetTitle)
                    Text("The key goes into the Keychain only; the settings keep its id.")
                        .font(.body)
                        .foregroundStyle(.secondary)
                }
            }
            Picker("Source", selection: $source) {
                Text("Paste base64 or hex").tag(Source.paste)
                Text("From File…").tag(Source.file)
            }
            .pickerStyle(.segmented)
            .labelsHidden()
            .onChange(of: source) {
                material = ""
                fileName = nil
                if source == .file {
                    pickFile()
                }
            }
            GroupedRows(surface: .filled) {
                FormRow(String(localized: "Name"), problem: problemText("name"), labelWidth: 110) {
                    TextField("Name", text: $name, prompt: Text("e.g. Backups 2027"))
                        .textFieldStyle(.roundedBorder)
                        .labelsHidden()
                        .invalid(problemText("name") != nil)
                }
                Divider()
                if source == .paste {
                    FormRow(String(localized: "Key (32 bytes)"), problem: problemText("key"), labelWidth: 110) {
                        SecureField("Key (32 bytes)", text: $material)
                            .font(.system(size: 12, design: .monospaced))
                            .textFieldStyle(.roundedBorder)
                            .labelsHidden()
                            .invalid(problemText("key") != nil)
                    }
                } else {
                    FormRow(String(localized: "File"), problem: problemText("key"), labelWidth: 110) {
                        HStack {
                            Text(fileName ?? String(localized: "None"))
                                .foregroundStyle(.secondary)
                            Button("Choose…") { pickFile() }
                        }
                    }
                }
                if let c = check, c.problems?.contains(where: { $0.field == "key" }) != true, !material.isEmpty {
                    Divider()
                    FormRow("" as String, labelWidth: 0) {
                        Label("\(c.bits) bits, \(c.format) — the format is right", systemImage: "checkmark")
                            .foregroundStyle(Tone.success.ink)
                    }
                }
                if let fp = check?.fingerprint {
                    Divider()
                    FormRow(String(localized: "Fingerprint"), labelWidth: 110) {
                        Text(fingerprint(fp)).font(.body.monospaced()).textSelection(.enabled)
                    }
                }
            }
            Text(
                "Compare the fingerprint with your backup. After the import the field is cleared and the key's value appears nowhere again."
            )
            .noteText()
            .fixedSize(horizontal: false, vertical: true)
            Toggle(
                "I have a copy of this key somewhere other than this Mac. Without it, objects encrypted with the key cannot be recovered.",
                isOn: $hasCopy
            )
            .toggleStyle(.checkbox)
            .fixedSize(horizontal: false, vertical: true)
            if let error {
                Text(BackendTexts.errorText(error)).errorText()
            }
            SheetFooter {
                if busy { ProgressView().controlSize(.small) }
            } buttons: {
                Button("Cancel", role: .cancel) { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Button("Import") { Task { await importKey() } }
                    .keyboardShortcut(.defaultAction)
                    .disabled(!valid || !hasCopy || busy)
            }
        }
        .padding(20)
        .frame(width: 520)
        .task(id: "\(name)\n\(material)") {
            try? await Task.sleep(for: .milliseconds(200))
            guard !Task.isCancelled, !(name.isEmpty && material.isEmpty) else { return }
            check = try? await model.api.keyCheck(name: name, key: material)
        }
    }

    private var valid: Bool {
        !name.isEmpty && !material.isEmpty && check != nil && (check?.problems ?? []).isEmpty
    }

    private func problemText(_ field: String) -> String? {
        let touched = field == "name" ? !name.isEmpty : !material.isEmpty
        guard touched, let p = check?.problems?.first(where: { $0.field == field }) else { return nil }
        return BackendTexts.detail(p.reason, p.params) ?? p.reason
    }

    private func pickFile() {
        guard let url = Panels.chooseFile() else { return }
        if let text = Keys.readKeyFile(url) {
            material = text
            fileName = url.lastPathComponent
            if name.isEmpty {
                name = url.deletingPathExtension().lastPathComponent
            }
        } else {
            material = ""
            fileName = nil
            error = RPCError(message: String(localized: "The file cannot be read or is larger than 4 KB."), kind: "validation")
        }
    }

    private func importKey() async {
        busy = true
        defer { busy = false }
        do {
            let k = try await model.api.keyImport(name: name, key: material)
            material = ""
            await model.keys.reload()
            imported(k)
            dismiss()
        } catch {
            self.error = error as? RPCError
        }
    }
}

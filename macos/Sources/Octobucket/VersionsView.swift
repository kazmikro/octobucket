import OctoKit
import OctoRPC
import SwiftUI

/// What the browser shows of a bucket (design: Objects | Versions | Deleted).
enum BrowseMode: String, Hashable {
    case objects, versions, deleted
}

/// A row of the versions table: a folder, a key with its versions, or a version.
struct VersionItem: Identifiable, Hashable {
    enum Kind: Hashable {
        case folder(String)
        case group(String)
        case version(ObjectVersion)
    }

    var kind: Kind
    var children: [VersionItem]?

    var id: String {
        switch kind {
        case .folder(let p): "f:" + p
        case .group(let k): "g:" + k
        case .version(let v): "v:" + v.id
        }
    }

}

// MARK: Versions

struct VersionsView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        @Bindable var model = model
        let v = model.versions
        Table(items, children: \.children, selection: $model.versionSelection) {
            TableColumn("Object and Version") { item in
                VersionName(model: model, item: item)
                    .onAppear {
                        if item.id == items.last?.id {
                            v.loadMore()
                        }
                    }
            }
            .width(min: 260, ideal: 460)
            TableColumn("Size") { item in
                if case .version(let ver) = item.kind, !ver.isDeleteMarker {
                    Text((ver.size ?? 0).formatted(.byteCount(style: .file)))
                        .monospacedDigit()
                        .foregroundStyle(Palette.strongSecondary)
                        .frame(maxWidth: .infinity, alignment: .trailing)
                } else {
                    Text("")
                }
            }
            .width(min: 70, ideal: 90)
            TableColumn("Encryption") { item in
                if case .version(let ver) = item.kind, !ver.isDeleteMarker {
                    EncryptionChip(
                        encryption: ver.encryption ?? v.encryption[ver.id], keys: model.keys,
                        selected: model.versionSelection.contains(item.id))
                } else {
                    Text("")
                }
            }
            .width(min: 120, ideal: 180)
        }
        .contextMenu(forSelectionType: String.self) { _ in
        } primaryAction: { ids in
            guard ids.count == 1, let id = ids.first, id.hasPrefix("f:"), let loc = model.browser.location else { return }
            model.open(loc.child(String(id.dropFirst(2))))
        }
        .overlay { ListState(loading: v.loading, empty: items.isEmpty, error: v.error) { v.reload() } }
        .safeAreaInset(edge: .bottom, spacing: 0) {
            HStack {
                Text(
                    String(
                        AttributedString(
                            localized:
                                "^[\(v.groups.count) object](inflect: true) · ^[\(v.versionCount) version](inflect: true) · ^[\(v.markerCount) delete marker](inflect: true)"
                        ).characters))
                Spacer()
                if let info = model.bucketInfo, !info.versioning.isEmpty {
                    Text(info.versioning == "Enabled" ? "Versioning is on" : "Versioning is suspended")
                }
            }
            .statusBar()
        }
        .task(id: v.groups.count) {
            await v.checkEncryption(v.groups.flatMap(\.versions))
        }
    }

    private var items: [VersionItem] {
        let v = model.versions
        return v.folders.map { VersionItem(kind: .folder($0)) }
            + v.groups.map { g in
                VersionItem(kind: .group(g.key), children: g.versions.map { VersionItem(kind: .version($0)) })
            }
    }
}

private struct VersionName: View {
    /// Passed in: table cells and list rows are hosted apart from the window's environment.
    let model: AppModel
    let item: VersionItem

    var body: some View {
        let prefix = model.browser.location?.prefix ?? ""
        switch item.kind {
        case .folder(let p):
            Label {
                Text(String(p.dropFirst(prefix.count).dropLast()))
            } icon: {
                ObjectIcon(isFolder: true)
            }
        case .group(let key):
            let g = model.versions.group(key)
            HStack(spacing: 8) {
                Text(String(key.dropFirst(prefix.count))).fontWeight(.semibold)
                if let g {
                    Text(
                        g.deleted
                            ? String(localized: "deleted \(g.versions.first?.lastModified.map { Formats.date($0, time: false) } ?? "")")
                            : String(AttributedString(localized: "^[\(g.versions.count) version](inflect: true)").characters)
                    )
                    .noteText()
                }
            }
        case .version(let v):
            HStack(spacing: 8) {
                Circle()
                    .fill(dot(v))
                    .frame(width: 7, height: 7)
                    .accessibilityHidden(true)
                if v.isDeleteMarker {
                    Text("Delete Marker").foregroundStyle(Palette.dangerText)
                }
                Text(v.lastModified.map { Formats.date($0) } ?? "—")
                if v.isLatest && !v.isDeleteMarker {
                    Text("current").noteText()
                }
            }
        }
    }
}

extension VersionName {
    fileprivate func dot(_ v: ObjectVersion) -> Color {
        if model.versionSelection.contains(item.id) { return .white }
        return v.isLatest && !v.isDeleteMarker ? Color.green : Color.secondary.opacity(0.5)
    }
}

// MARK: Deleted objects

struct DeletedView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        @Bindable var model = model
        let v = model.versions
        Table(v.deleted, selection: $model.versionSelection) {
            TableColumn("Object") { d in
                Text(String(d.key.dropFirst(model.browser.location?.prefix.count ?? 0)))
                    .foregroundStyle(d.restoreBlocked == nil ? .primary : .secondary)
                    .onAppear {
                        if d.id == v.deleted.last?.id {
                            v.loadMore()
                        }
                    }
                    .help(d.restoreBlocked.map { BackendTexts.restoreSkipped($0, 1) ?? $0 } ?? "")
            }
            .width(min: 220, ideal: 380)
            TableColumn("Deleted On") { d in
                Text(d.deletedAt.map { Formats.date($0) } ?? "—")
                    .foregroundStyle(.secondary)
            }
            .width(min: 140, ideal: 160)
            TableColumn("Versions") { d in
                Text("\(d.versionCount ?? 0)")
                    .monospacedDigit()
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, alignment: .trailing)
            }
            .width(min: 60, ideal: 70)
            TableColumn("Last Size") { d in
                Text(d.lastSize.map { $0.formatted(.byteCount(style: .file)) } ?? "—")
                    .monospacedDigit()
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, alignment: .trailing)
            }
            .width(min: 70, ideal: 90)
        }
        .contextMenu(forSelectionType: String.self) { ids in
            Button("Restore") { Task { await model.restore(Array(ids)) } }
                .disabled(ids.isEmpty || model.writesRefused != nil)
        }
        .overlay { ListState(loading: v.loading, empty: v.deleted.isEmpty, error: v.error) { v.reload() } }
        .safeAreaInset(edge: .bottom, spacing: 0) {
            HStack {
                Text(
                    String(
                        AttributedString(localized: "^[\(v.deleted.count) deleted object](inflect: true)\(v.complete ? "" : "…")")
                            .characters)
                )
                .foregroundStyle(.secondary)
                Spacer()
                Button("Restore") { Task { await model.restore(Array(model.versionSelection)) } }
                    .disabled(model.versionSelection.isEmpty || model.writesRefused != nil)
                    .help(model.writesRefused ?? String(localized: "Make the newest version current again"))
            }
            .statusBar()
        }
    }
}

private struct ListState: View {
    let loading: Bool
    let empty: Bool
    let error: RPCError?
    let retry: () -> Void

    var body: some View {
        if let error, empty {
            ContentUnavailableView {
                Label("Cannot List", systemImage: "exclamationmark.triangle")
            } description: {
                Text(BackendTexts.errorText(error))
            } actions: {
                Button("Try Again", action: retry)
            }
        } else if empty && loading {
            ProgressView()
        } else if empty {
            ContentUnavailableView("Nothing Here", systemImage: "clock.arrow.circlepath")
        }
    }
}

// MARK: The inspector of a version

struct VersionInspector: View {
    @Environment(AppModel.self) private var model
    let location: Location
    let version: ObjectVersion
    @State private var retention: Retention?
    @State private var keyId: String?
    @State private var encryption: Encryption?
    @State private var confirmPromote = false
    @State private var confirmDelete = false
    @State private var offerBypass = false
    @State private var changingRetention = false
    @State private var error: RPCError?

    var body: some View {
        let bucket = location.bucket ?? ""
        let enc = encryption ?? version.encryption ?? model.versions.encryption[version.id]
        let needsKey = enc.map { $0.mode == "sseCNoKey" || $0.mode == "sseCKeyMismatch" } ?? false
        Form {
            Section {
                VStack(alignment: .leading, spacing: 3) {
                    Text(version.isDeleteMarker ? "Delete Marker" : "Version")
                        .noteText()
                    Text(version.key).font(.body.weight(.semibold)).textSelection(.enabled)
                    Text(
                        [
                            version.lastModified.map { Formats.date($0, month: .wide) },
                            version.isDeleteMarker ? nil : (version.size ?? 0).formatted(.byteCount(style: .file)),
                        ]
                        .compactMap { $0 }.joined(separator: " · ")
                    )
                    .noteText()
                    Text("vID \(version.versionId)")
                        .font(.noteMono)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
            }
            if !version.isDeleteMarker {
                if let enc {
                    Section("Encryption") {
                        LabeledContent("Mode") { EncryptionChip(encryption: enc, keys: model.keys) }
                        if let k = model.keys.key(enc.keyId) {
                            LabeledContent("Key", value: k.name)
                        }
                    }
                }
                if needsKey {
                    KeyPickSection(location: location, key: version.key, versionId: version.versionId) { e, k in
                        encryption = e
                        keyId = k
                        model.versions.setEncryption(version, e)
                    }
                }
                Section {
                    Button(needsKey && keyId == nil ? "Download Version — a key is needed first" : "Download Version…") {
                        Task { await model.downloadVersion(version, in: location, keyId: keyId) }
                    }
                    .disabled(needsKey && keyId == nil)
                    if !version.isLatest {
                        Button("Make Current…") { confirmPromote = true }
                            .disabled(model.writesRefused != nil)
                    }
                } header: {
                    Text("Actions")
                } footer: {
                    if !version.isLatest {
                        Text(
                            "Make Current copies the version over the current one and keeps its metadata, tags and storage class. The old versions stay."
                        )
                        .noteText()
                    }
                }
                if model.bucketInfo?.objectLock == true {
                    Section("Object Lock") {
                        if let r = retention {
                            LabeledContent("Retention", value: (r.mode ?? "").isEmpty ? String(localized: "None") : r.mode!.capitalized)
                            if let until = r.retainUntil {
                                LabeledContent("Until", value: Formats.date(until))
                            }
                            Toggle(
                                "Legal Hold",
                                isOn: Binding {
                                    r.legalHold == true
                                } set: { on in
                                    Task { await setLegalHold(on) }
                                })
                            Button("Change Retention…") { changingRetention = true }
                        } else {
                            ProgressView().controlSize(.small)
                        }
                    }
                }
            }
            Section {
                Button("Delete Version Permanently…", role: .destructive) { confirmDelete = true }
            } footer: {
                Text("This cannot be undone.").noteText()
            }
            if let error {
                Section { Text(BackendTexts.errorText(error)).foregroundStyle(Palette.dangerText) }
            }
        }
        .formStyle(.grouped)
        .task(id: version.id) { await loadRetention(bucket) }
        .alert("Make This Version Current?", isPresented: $confirmPromote) {
            Button("Make Current") { Task { await promote() } }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("A copy of the version becomes the newest version of “\(version.key)”.")
        }
        .alert("Delete This Version Permanently?", isPresented: $confirmDelete) {
            Button("Delete", role: .destructive) { Task { await delete(bypass: false) } }
            Button("Cancel", role: .cancel) {}
                .keyboardShortcut(.defaultAction)
        } message: {
            Text("Version \(version.versionId) of “\(version.key)” is deleted for good.")
        }
        .alert("The Version Is Under a Governance Retention", isPresented: $offerBypass) {
            Button("Delete Bypassing the Lock", role: .destructive) { Task { await delete(bypass: true) } }
            Button("Cancel", role: .cancel) {}
                .keyboardShortcut(.defaultAction)
        } message: {
            Text("Credentials allowed to bypass governance retention can delete it anyway.")
        }
        .sheet(isPresented: $changingRetention) {
            RetentionSheet(location: location, version: version) { Task { await loadRetention(bucket) } }
                .environment(model)
        }
    }

    private func loadRetention(_ bucket: String) async {
        guard model.bucketInfo?.objectLock == true, !version.isDeleteMarker else { return }
        retention = try? await model.api.objectGetRetention(
            connectionId: location.connectionId, bucket: bucket, key: version.key, versionId: version.versionId)
    }

    private func setLegalHold(_ on: Bool) async {
        do {
            try await model.api.objectSetLegalHold(
                connectionId: location.connectionId, bucket: location.bucket ?? "", key: version.key,
                versionId: version.versionId, on: on)
        } catch {
            self.error = error as? RPCError
        }
        await loadRetention(location.bucket ?? "")
    }

    private func promote() async {
        do {
            _ = try await model.api.objectPromoteVersion(
                connectionId: location.connectionId, bucket: location.bucket ?? "", key: version.key,
                versionId: version.versionId, keyId: keyId)
            model.versions.reload()
        } catch {
            self.error = error as? RPCError
        }
    }

    private func delete(bypass: Bool) async {
        do {
            if bypass {
                try await model.api.objectDeleteVersionBypass(
                    connectionId: location.connectionId, bucket: location.bucket ?? "", key: version.key, versionId: version.versionId)
            } else {
                try await model.api.objectDeleteVersion(
                    connectionId: location.connectionId, bucket: location.bucket ?? "", key: version.key, versionId: version.versionId)
            }
            model.versionSelection = []
            model.versions.reload()
        } catch let e as RPCError where e.detail == "governanceRetention" && !bypass {
            offerBypass = true
        } catch {
            self.error = error as? RPCError
        }
    }
}

// MARK: Retention

/// Changes the retention of a version, judged by `object.checkRetention` as
/// it is set up; COMPLIANCE needs the user's confirmation of what the check said.
struct RetentionSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let location: Location
    let version: ObjectVersion
    let changed: () -> Void

    enum Unit: String, CaseIterable { case days, years }

    @State private var mode = "GOVERNANCE"
    @State private var amount = 30
    @State private var unit = Unit.days
    @State private var bypass = false
    @State private var confirmed = false
    @State private var check: RetentionCheck?
    @State private var error: RPCError?

    var body: some View {
        SheetScaffold(String(localized: "Retention of This Version")) {
            Form {
                Picker("Mode", selection: $mode) {
                    ForEach(check?.modes ?? ["GOVERNANCE", "COMPLIANCE"], id: \.self) { m in
                        Text(m.capitalized).tag(m)
                    }
                    Text("None").tag("")
                }
                if !mode.isEmpty {
                    LabeledContent("Period") {
                        HStack {
                            TextField("Period", value: $amount, format: .number)
                                .labelsHidden()
                                .multilineTextAlignment(.trailing)
                                .frame(width: 70)
                            Picker("", selection: $unit) {
                                Text("days").tag(Unit.days)
                                Text("years").tag(Unit.years)
                            }
                            .labelsHidden()
                            .fixedSize()
                        }
                    }
                    if let until = check?.retainUntil {
                        LabeledContent("Until", value: Formats.date(until, month: .wide))
                    }
                }
                if check?.requiresBypass == true {
                    Toggle("Bypass the governance retention", isOn: $bypass)
                }
                if check?.requiresConfirmation == true {
                    Toggle(
                        "I understand that nobody, not even the bucket's owner, can shorten or remove this retention",
                        isOn: $confirmed)
                }
            }
            .formStyle(.grouped)
            .frame(height: 210)
            if let r = check?.reason {
                Text(BackendTexts.detail(r, check?.params) ?? r).errorText()
            }
            if let error {
                Text(BackendTexts.errorText(error)).errorText()
            }
        } buttons: {
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
            Button("Apply") { Task { await apply() } }
                .keyboardShortcut(.defaultAction)
                .disabled(
                    check == nil || check?.reason != nil
                        || (check?.requiresConfirmation == true && !confirmed)
                        || (check?.requiresBypass == true && !bypass))
        }
        .task(id: "\(mode)|\(amount)|\(unit)|\(bypass)") {
            confirmed = false
            try? await Task.sleep(for: .milliseconds(200))
            guard !Task.isCancelled else { return }
            do {
                check = try await model.api.objectCheckRetention(
                    connectionId: location.connectionId, bucket: location.bucket ?? "", key: version.key,
                    versionId: version.versionId, change)
                error = nil
            } catch {
                self.error = error as? RPCError
            }
        }
    }

    private var change: RetentionChange {
        guard !mode.isEmpty else { return RetentionChange(mode: "", bypassGovernance: bypass) }
        return unit == .days
            ? RetentionChange(mode: mode, days: amount, bypassGovernance: bypass)
            : RetentionChange(mode: mode, years: amount, bypassGovernance: bypass)
    }

    private func apply() async {
        do {
            try await model.api.objectPutRetention(
                connectionId: location.connectionId, bucket: location.bucket ?? "", key: version.key,
                versionId: version.versionId, change, confirmation: check?.requiresConfirmation == true ? check?.confirmation : nil)
            changed()
            dismiss()
        } catch {
            self.error = error as? RPCError
        }
    }
}

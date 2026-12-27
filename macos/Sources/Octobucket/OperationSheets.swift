import OctoKit
import OctoRPC
import SwiftUI

/// The sheets of operations on objects and buckets.
enum OperationSheet: Identifiable {
    case newFolder(Location)
    case newBucket(connectionId: String)
    case deleteObjects(Location, [ObjectBrowser.Row])
    case deleteBucket(connectionId: String, name: String)
    case exportList(Location, URL)
    case findByList(Location, initial: String)

    var id: String {
        switch self {
        case .newFolder(let l): "folder:\(l.connectionId):\(l.bucket ?? ""):\(l.prefix)"
        case .newBucket(let c): "bucket:\(c)"
        case .deleteObjects(let l, let rows): "delete:\(l.connectionId):\(rows.map(\.id).joined(separator: "|"))"
        case .deleteBucket(let c, let n): "deleteBucket:\(c):\(n)"
        case .exportList(let l, let f): "export:\(l.connectionId):\(l.bucket ?? ""):\(l.prefix):\(f.path)"
        case .findByList(let l, _): "findByList:\(l.connectionId):\(l.bucket ?? "")"
        }
    }
}

struct OperationSheetView: View {
    let sheet: OperationSheet

    var body: some View {
        switch sheet {
        case .newFolder(let loc): NewFolderSheet(location: loc)
        case .newBucket(let c): NewBucketSheet(connectionId: c)
        case .deleteObjects(let loc, let rows): DeleteObjectsSheet(location: loc, rows: rows)
        case .deleteBucket(let c, let n): DeleteBucketSheet(connectionId: c, name: n)
        case .exportList(let loc, let file): ExportListSheet(location: loc, file: file)
        case .findByList(let loc, let initial): FindByListSheet(location: loc, text: initial)
        }
    }
}

/// A name checked by the backend as it is typed (`check`), with the text of
/// the first problem.
private struct CheckedName: View {
    let label: String
    let prompt: String
    @Binding var name: String
    let problem: CheckResult?

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            TextField(label, text: $name, prompt: Text(prompt))
                .textFieldStyle(.roundedBorder)
                .invalid(text != nil)
            if let text {
                Text(text)
                    .errorText()
            }
        }
    }

    private var text: String? {
        guard let p = problem, let reason = p.reason, !name.isEmpty else { return nil }
        return BackendTexts.detail(reason, p.params) ?? reason
    }
}

private struct SheetButtons: View {
    @Environment(\.dismiss) private var dismiss
    let title: String
    var role: ButtonRole?
    let enabled: Bool
    let busy: Bool
    let action: () async -> Void

    var body: some View {
        Button("Cancel", role: .cancel) { dismiss() }
            .keyboardShortcut(.cancelAction)
        Button(title, role: role) { Task { await action() } }
            .keyboardShortcut(.defaultAction)
            .disabled(!enabled || busy)
    }
}

// MARK: New folder

private struct NewFolderSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let location: Location
    @State private var name = ""
    @State private var problem: CheckResult?
    @State private var busy = false
    @State private var error: RPCError?

    var body: some View {
        SheetScaffold(String(localized: "New Folder")) {
            CheckedName(label: String(localized: "Name"), prompt: String(localized: "Folder name"), name: $name, problem: problem)
            if let error {
                Text(BackendTexts.errorText(error)).errorText()
            }
        } leading: {
            if busy {
                ProgressView().controlSize(.small)
            }
        } buttons: {
            SheetButtons(title: String(localized: "Create"), enabled: valid, busy: busy) { await create() }
        }
        .task(id: name) {
            try? await Task.sleep(for: .milliseconds(150))
            guard !Task.isCancelled, !name.isEmpty else { return }
            problem = try? await model.api.objectCheckFolderName(
                connectionId: location.connectionId, bucket: location.bucket, prefix: location.prefix, name: name)
        }
    }

    private var valid: Bool {
        !name.trimmingCharacters(in: .whitespaces).isEmpty && problem?.reason == nil
    }

    private func create() async {
        busy = true
        defer { busy = false }
        do {
            let key = try await model.api.objectCreateFolder(
                connectionId: location.connectionId, bucket: location.bucket, prefix: location.prefix, name: name)
            if model.browser.location == location {
                model.browser.open(location, focus: key)
            }
            dismiss()
        } catch {
            self.error = error as? RPCError
        }
    }
}

// MARK: Find by list

/// A list of keys to show together (`object.list` `list`): the backend reads
/// the lines and judges them, the sheet only shows its verdict.
private struct FindByListSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let location: Location
    @State var text: String
    @State private var problem: CheckResult?
    @State private var checked = false

    var body: some View {
        SheetScaffold(String(localized: "Find by List"), width: 480) {
            Text("Keys from the top of the bucket, one per line:")
            TextEditor(text: $text)
                .font(.body.monospaced())
                .frame(minHeight: 180)
                .invalid(problemText != nil)
            if let problemText {
                Text(problemText).errorText()
            }
            Text(
                "A line ending in * finds every key that begins so, a line ending in / everything in that folder. Select the objects found to download them."
            )
            .noteText()
            .fixedSize(horizontal: false, vertical: true)
        } buttons: {
            SheetButtons(title: String(localized: "Show"), enabled: checked && problem?.reason == nil, busy: false) {
                show()
            }
        }
        .task(id: text) {
            checked = false
            try? await Task.sleep(for: .milliseconds(250))
            guard !Task.isCancelled else { return }
            problem = try? await model.api.objectCheckList(text)
            checked = problem != nil
        }
    }

    private var problemText: String? {
        guard let p = problem, let reason = p.reason,
            !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        else { return nil }
        return BackendTexts.detail(reason, p.params) ?? reason
    }

    private func show() {
        if model.browser.location == location {
            model.browser.setKeyList(text)
        }
        dismiss()
    }
}

// MARK: New bucket

private struct NewBucketSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let connectionId: String
    @State private var name = ""
    @State private var objectLock = false
    @State private var problem: CheckResult?
    @State private var busy = false
    @State private var error: RPCError?

    var body: some View {
        let profile = model.connections.profiles[connectionId]?.value
        SheetScaffold(String(localized: "New Bucket")) {
            CheckedName(label: String(localized: "Name"), prompt: String(localized: "Bucket name"), name: $name, problem: problem)
            if profile?.offers("objectLock") == true {
                Toggle("Object Lock", isOn: $objectLock)
                Text("Object Lock can only be turned on now, when the bucket is created; it turns versioning on and cannot be turned off.")
                    .noteText()
                    .fixedSize(horizontal: false, vertical: true)
            }
            if let error {
                Text(BackendTexts.errorText(error)).errorText()
            }
        } leading: {
            if busy {
                ProgressView().controlSize(.small)
            }
        } buttons: {
            SheetButtons(title: String(localized: "Create"), enabled: !name.isEmpty && problem?.reason == nil, busy: busy) {
                await create()
            }
        }
        .task(id: name) {
            try? await Task.sleep(for: .milliseconds(150))
            guard !Task.isCancelled, !name.isEmpty else { return }
            problem = try? await model.api.bucketCheckName(connectionId: connectionId, name: name)
        }
    }

    private func create() async {
        busy = true
        defer { busy = false }
        do {
            let b = try await model.api.bucketCreate(connectionId: connectionId, name: name, objectLock: objectLock)
            await model.bucketsChanged(connectionId)
            model.open(Location(connectionId: connectionId, bucket: b.name))
            dismiss()
        } catch {
            let e = error as? RPCError
            self.error = e
            // bucketExists and the like: the list may hold it now.
            await model.bucketsChanged(connectionId)
        }
    }
}

// MARK: Deleting objects

private struct DeleteObjectsSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let location: Location
    let rows: [ObjectBrowser.Row]
    @State private var objects = 0
    @State private var bytes: Int64 = 0
    @State private var counted = false
    @State private var refusal: String?
    @State private var countError: RPCError?
    @State private var opId: String?
    @State private var run: Task<Void, Never>?

    var body: some View {
        SheetScaffold(title) {
            if !counted {
                ProgressView("Counting…").controlSize(.small)
            } else if let refusal {
                Label(BackendTexts.detail(refusal) ?? refusal, systemImage: "nosign")
            } else {
                Text(
                    String(
                        AttributedString(
                            localized:
                                "^[\(objects) object](inflect: true), \(bytes.formatted(.byteCount(style: .file))), will be deleted."
                        ).characters))
                if versioned {
                    Text("Versioning is on: the objects get delete markers, their versions stay and can be restored.")
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                } else {
                    Text("This cannot be undone.")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                }
            }
            if let countError {
                Text(BackendTexts.errorText(countError)).errorText()
            }
            if let id = opId, let p = model.operations.progress[id] {
                if p.total > 0 {
                    ProgressView(value: Double(p.done), total: Double(p.total))
                } else {
                    HStack(spacing: 8) {
                        ProgressView().controlSize(.small)
                        Text(String(AttributedString(localized: "^[\(p.done) object](inflect: true) deleted").characters))
                    }
                }
            }
        } buttons: {
            if run != nil {
                Button("Stop") { run?.cancel() }
            } else {
                Button("Cancel", role: .cancel) { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Button("Delete", role: .destructive) { start() }
                    .keyboardShortcut(.defaultAction)
                    .dangerProminent()
                    .disabled(!counted || refusal != nil || countError != nil)
            }
        }
        .interactiveDismissDisabled(run != nil)
        .task { await count() }
    }

    private var title: String {
        if rows.count == 1, let r = rows.first {
            return String(localized: "Delete “\(r.name)”?")
        }
        return String(AttributedString(localized: "Delete ^[\(rows.count) item](inflect: true)?").characters)
    }

    private var versioned: Bool {
        guard let b = location.bucket else { return false }
        return model.connections.bucketInfo[.init(connectionId: location.connectionId, bucket: b)]?.value?.versioning == "Enabled"
    }

    private func count() async {
        objects = rows.filter { !$0.isFolder }.count
        bytes = rows.reduce(0) { $0 + ($1.size ?? 0) }
        for f in rows where f.isFolder {
            do {
                let c = try await model.api.objectCount(
                    connectionId: location.connectionId, bucket: location.bucket, prefix: f.id)
                objects += c.objects
                bytes += c.bytes
                if let r = c.deleteReason {
                    refusal = r
                }
            } catch {
                countError = error as? RPCError
            }
        }
        counted = true
    }

    private func start() {
        let id = model.operations.start()
        opId = id
        run = Task {
            defer {
                model.operations.end(id)
                run = nil
            }
            let keys = rows.filter { !$0.isFolder }.map(\.id)
            let prefixes = rows.filter(\.isFolder).map(\.id)
            do {
                let r = try await model.api.objectDelete(
                    connectionId: location.connectionId, bucket: location.bucket, keys: keys, prefixes: prefixes, opId: id)
                model.deleted(r, in: location)
            } catch {
                let e = error as? RPCError ?? RPCError(message: "\(error)", kind: RPCError.Kind.internal)
                model.deleteStopped(e, in: location)
            }
            dismiss()
        }
    }
}

// MARK: Exporting the file list

/// Writes the list of the objects of a folder to the file picked before; it
/// starts on its own and shows how far the listing got.
private struct ExportListSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let location: Location
    let file: URL

    @State private var opId: String?
    @State private var run: Task<Void, Never>?
    @State private var result: ExportListResult?
    @State private var failure: String?

    var body: some View {
        SheetScaffold(String(localized: "Export File List")) {
            if let result {
                Text(
                    String(
                        AttributedString(
                            localized:
                                "^[\(result.objects) object](inflect: true), \(result.bytes.formatted(.byteCount(style: .file))), written to “\(file.lastPathComponent)”."
                        ).characters))
            } else if let failure {
                Text(failure).errorText()
            } else {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    let done = opId.flatMap { model.operations.progress[$0]?.done } ?? 0
                    Text(String(AttributedString(localized: "^[\(done) object](inflect: true) listed").characters))
                }
            }
        } buttons: {
            if run != nil {
                Button("Stop") { run?.cancel() }
            } else {
                if result != nil {
                    Button("Show in Finder") { NSWorkspace.shared.activateFileViewerSelecting([file]) }
                }
                Button("Close", role: .cancel) { dismiss() }
                    .keyboardShortcut(.defaultAction)
            }
        }
        .interactiveDismissDisabled(run != nil)
        .onAppear(perform: start)
    }

    private func start() {
        guard run == nil, result == nil, failure == nil else { return }
        let id = model.operations.start()
        opId = id
        run = Task {
            defer {
                model.operations.end(id)
                run = nil
            }
            do {
                result = try await model.api.objectExportList(
                    connectionId: location.connectionId, bucket: location.bucket, prefix: location.prefix,
                    path: file.path, opId: id)
            } catch {
                let e = error as? RPCError ?? RPCError(message: "\(error)", kind: RPCError.Kind.internal)
                failure =
                    e.kind == RPCError.Kind.canceled
                    ? String(localized: "Stopped. No file was written.") : BackendTexts.errorText(e)
            }
        }
    }
}

// MARK: Deleting a bucket

private struct DeleteBucketSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let connectionId: String
    let name: String

    enum Choice { case now, lifecycle }

    @State private var state: EmptyState?
    @State private var loadError: RPCError?
    @State private var typed = ""
    @State private var choice = Choice.now
    @State private var error: RPCError?
    @State private var opId: String?
    @State private var run: Task<Void, Never>?
    @State private var scheduled: ScheduledEmpty?

    var body: some View {
        SheetScaffold(String(localized: "Delete Bucket “\(name)”?")) {
            if let s = scheduled {
                scheduledView(s)
            } else if let state {
                if state.empty {
                    Text("The bucket is empty.")
                } else {
                    fullView(state)
                }
                if state.empty || choice == .now {
                    Text("Type the bucket's name to confirm:")
                    TextField(name, text: $typed)
                        .textFieldStyle(.roundedBorder)
                        .disabled(run != nil)
                }
            } else if let loadError {
                Text(BackendTexts.errorText(loadError)).foregroundStyle(Palette.dangerText)
            } else {
                ProgressView().controlSize(.small)
            }
            if let error {
                Text(BackendTexts.errorText(error)).errorText()
            }
            if let id = opId, let p = model.operations.progress[id] {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text(String(AttributedString(localized: "^[\(p.done) item](inflect: true) removed").characters))
                }
            }
        } buttons: {
            buttons
        }
        .interactiveDismissDisabled(run != nil)
        .task { await load() }
    }

    private var canEmptyByRules: Bool {
        guard let p = model.connections.profile(for: Location(connectionId: connectionId, bucket: name)),
            p.offers("lifecycle")
        else { return false }
        return p.feature("lifecycle")?.params?["emptyByRules"]?.bool != false
    }

    @ViewBuilder
    private func fullView(_ s: EmptyState) -> some View {
        if s.scheduled {
            Label(
                String(
                    localized:
                        "The bucket is being emptied by lifecycle rules since \(s.since ?? "") (expected empty by \(s.expected ?? "")). Writes into it are refused."
                ),
                systemImage: "clock"
            )
            .fixedSize(horizontal: false, vertical: true)
            Button("Stop Emptying") { Task { await cancelEmptying() } }
        }
        Picker("", selection: $choice) {
            Text("Delete everything now: every object, version, delete marker and unfinished upload, then the bucket")
                .tag(Choice.now)
            if canEmptyByRules && !s.scheduled {
                Text("Empty it with lifecycle rules: the provider deletes everything within days, without traffic; delete the bucket then")
                    .tag(Choice.lifecycle)
            }
        }
        .pickerStyle(.radioGroup)
        .labelsHidden()
        .disabled(run != nil)
        .fixedSize(horizontal: false, vertical: true)
    }

    private func scheduledView(_ s: ScheduledEmpty) -> some View {
        let warnings = s.warnings ?? []
        return VStack(alignment: .leading, spacing: 6) {
            if warnings.contains("unconfirmed") {
                Text("The provider accepted the rules, but could not show what it stored: check the bucket's lifecycle settings.")
            } else {
                Text(
                    "Emptying is scheduled; writes into the bucket are refused until it is stopped. Expected empty by \(s.expected ?? "").")
            }
            ForEach(warnings.filter { $0 != "unconfirmed" }, id: \.self) { w in
                Label {
                    Text(BackendTexts.emptyWarning(w))
                } icon: {
                    Image(systemName: "exclamationmark.triangle").foregroundStyle(.orange)
                }
                .font(.callout)
            }
        }
        .fixedSize(horizontal: false, vertical: true)
    }

    @ViewBuilder
    private var buttons: some View {
        if run != nil {
            Button("Stop") { run?.cancel() }
        } else if scheduled != nil {
            Button("Done") { dismiss() }
                .keyboardShortcut(.defaultAction)
        } else {
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
            if state?.empty == false && choice == .lifecycle {
                Button("Schedule Emptying") { Task { await scheduleEmptying() } }
                    .keyboardShortcut(.defaultAction)
            } else {
                Button("Delete", role: .destructive) { start() }
                    .keyboardShortcut(.defaultAction)
                    .dangerProminent()
                    .disabled(state == nil || typed != name)
            }
        }
    }

    private func load() async {
        do {
            state = try await model.api.bucketEmptyState(connectionId: connectionId, bucket: name)
        } catch {
            loadError = error as? RPCError
        }
    }

    private func start() {
        let force = state?.empty == false
        let id = model.operations.start()
        opId = id
        error = nil
        run = Task {
            defer {
                model.operations.end(id)
                run = nil
                opId = nil
            }
            do {
                try await model.api.bucketDelete(connectionId: connectionId, name: name, force: force, opId: id)
                await model.bucketDeleted(connectionId: connectionId, name: name)
                dismiss()
            } catch {
                let e = error as? RPCError
                if e?.isCanceled != true {
                    self.error = e
                }
                await load()
            }
        }
    }

    private func scheduleEmptying() async {
        do {
            scheduled = try await model.api.bucketScheduleEmpty(connectionId: connectionId, bucket: name)
            await model.emptyingChanged(connectionId: connectionId, bucket: name)
        } catch {
            self.error = error as? RPCError
        }
    }

    private func cancelEmptying() async {
        do {
            try await model.api.bucketCancelEmpty(connectionId: connectionId, bucket: name)
            await model.emptyingChanged(connectionId: connectionId, bucket: name)
            await load()
        } catch {
            self.error = error as? RPCError
        }
    }
}

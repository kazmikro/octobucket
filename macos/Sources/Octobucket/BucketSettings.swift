import OctoKit
import OctoRPC
import SwiftUI

/// Bucket Settings (like the Qt BucketSettingsPage): a tab per feature the
/// bucket's profile offers; a tab is hidden only for `unsupported`, a
/// `partial` or `disabled` one shows the text of its reason.
struct BucketSettingsSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let connectionId: String
    let bucket: String
    /// Starts with the editor of a new lifecycle rule open (snapshots).
    var opensNewRule = false
    @State private var tab = "lifecycle"

    private static let tabs: [(id: String, title: LocalizedStringKey)] = [
        ("lifecycle", "Lifecycle"), ("objectLock", "Object Lock"), ("policies", "Policy"),
        ("multipartUploads", "Unfinished Uploads"), ("sseC", "Encryption"),
    ]

    var body: some View {
        let shown = Self.tabs.filter { offered($0.id) }
        VStack(spacing: 0) {
            HStack {
                VStack(alignment: .leading) {
                    Text("Bucket Settings").font(.sheetTitle)
                    Text("\(model.connections.connection(connectionId)?.name ?? "") › \(bucket)")
                        .font(.callout).foregroundStyle(.secondary)
                }
                Spacer()
                Button("Done") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                    .controlSize(.large)
            }
            .padding(16)
            Picker("", selection: $tab) {
                ForEach(shown, id: \.id) { t in
                    Text(t.title).tag(t.id)
                }
            }
            .pickerStyle(.segmented)
            .labelsHidden()
            .padding(.horizontal, 16)
            if let note = note(tab) {
                Label(note, systemImage: "info.circle")
                    .font(.body)
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, 10)
            }
            Divider().padding(.top, 10)
            // Every tab stays alive while the sheet is open (like the Qt
            // StackLayout): switching tabs keeps what was edited in them.
            ZStack(alignment: .top) {
                ForEach(shown, id: \.id) { t in
                    tabView(t.id)
                        .opacity(t.id == tab ? 1 : 0)
                        .allowsHitTesting(t.id == tab)
                        .accessibilityHidden(t.id != tab)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        }
        .frame(width: 860, height: 640)
        .onAppear {
            if !offered(tab), let first = shown.first {
                tab = first.id
            }
        }
    }

    @ViewBuilder
    private func tabView(_ id: String) -> some View {
        switch id {
        case "objectLock": ObjectLockTab(connectionId: connectionId, bucket: bucket)
        case "policies":
            PolicyTab(
                connectionId: connectionId, bucket: bucket, delaySeconds: param("policies", "delaySeconds"),
                keyGrants: profile?.offers("keyGrants") == true
                    ? KeyGrantParams(profile?.feature("keyGrants")?.params) : nil,
                keyGrantsNote: note("keyGrants"))
        case "multipartUploads":
            UploadsTab(
                connectionId: connectionId, bucket: bucket,
                maxOlderThanDays: param("multipartUploads", "maxOlderThanDays"))
        case "sseC":
            // The profile's note above the tabs says why; there is no key to choose.
            if profile?.feature("sseC")?.status == .disabled {
                Color.clear
            } else {
                EncryptionTab(connectionId: connectionId, bucket: bucket)
            }
        default: LifecycleTab(connectionId: connectionId, bucket: bucket, opensNewRule: opensNewRule)
        }
    }

    private var profile: Profile? {
        model.connections.profile(for: Location(connectionId: connectionId, bucket: bucket))
    }

    /// Without the profile every tab is offered; the tabs report their own errors.
    private func offered(_ id: String) -> Bool {
        guard let p = profile else { return true }
        return p.offers(id)
    }

    private func note(_ id: String) -> String? {
        guard let f = profile?.feature(id), f.status == .partial || f.status == .disabled else { return nil }
        return BackendTexts.reason(f.reason, f.params)
    }

    private func param(_ feature: String, _ name: String) -> Int {
        profile?.feature(feature)?.params?[name]?.int ?? 0
    }
}

/// A row of a settings tab: an error under the content, from a call.
struct TabError: View {
    let error: RPCError?

    var body: some View {
        if let error {
            Label(BackendTexts.errorText(error), systemImage: "exclamationmark.triangle")
                .errorText()
        }
    }
}

// MARK: Object Lock

private struct ObjectLockTab: View {
    @Environment(AppModel.self) private var model
    let connectionId: String
    let bucket: String

    enum Unit: String { case days, years }

    @State private var config: ObjectLockConfig?
    @State private var mode = ""
    @State private var amount = 30
    @State private var unit = Unit.days
    @State private var check: ObjectLockDefaultCheck?
    @State private var confirmed = false
    @State private var error: RPCError?
    @State private var saved = false

    var body: some View {
        Form {
            if let c = config {
                if !c.enabled {
                    Text("Object Lock is off for this bucket. It can only be turned on when a bucket is created.")
                        .foregroundStyle(.secondary)
                } else {
                    Section {
                        Picker("Default retention", selection: $mode) {
                            Text("None").tag("")
                            ForEach(modes, id: \.self) { m in
                                Text(m.capitalized).tag(m)
                            }
                        }
                        if !mode.isEmpty {
                            LabeledContent("Period") {
                                HStack {
                                    TextField("Period", value: $amount, format: .number)
                                        .labelsHidden()
                                        .multilineTextAlignment(.trailing)
                                        .frame(width: 70)
                                    Picker("", selection: unitBinding) {
                                        Text("days").tag(Unit.days)
                                        Text("years").tag(Unit.years)
                                    }
                                    .labelsHidden()
                                    .fixedSize()
                                }
                            }
                            if let until = check?.retainUntil {
                                LabeledContent(
                                    "An object written now is kept until",
                                    value: Formats.date(until, month: .wide))
                            }
                            if check?.requiresConfirmation == true {
                                Toggle(
                                    "I understand that nobody, not even the bucket's owner, can shorten the retention of the objects it locks",
                                    isOn: $confirmed)
                            }
                        }
                        if let r = check?.reason {
                            Text(BackendTexts.detail(r, check?.params) ?? r).foregroundStyle(Palette.dangerText)
                        }
                    } footer: {
                        Text("New objects get this retention; existing ones keep theirs.").noteText()
                    }
                    HStack {
                        if saved { Label("Saved", systemImage: "checkmark").foregroundStyle(Tone.success.ink) }
                        Spacer()
                        Button("Save") { Task { await save() } }
                            .controlSize(.large)
                            .disabled(check?.reason != nil || (check?.requiresConfirmation == true && !confirmed))
                    }
                }
            } else if error == nil {
                ProgressView()
            }
            TabError(error: error)
        }
        .formStyle(.grouped)
        .task { await load() }
        .task(id: "\(mode)|\(amount)|\(unit)") {
            saved = false
            confirmed = false
            check = nil
            guard config?.enabled == true, !mode.isEmpty else {
                check = nil
                return
            }
            try? await Task.sleep(for: .milliseconds(200))
            guard !Task.isCancelled else { return }
            check = try? await model.api.bucketCheckObjectLockDefault(
                connectionId: connectionId, bucket: bucket, mode: mode,
                days: unit == .days ? amount : nil, years: unit == .years ? amount : nil)
        }
    }

    private var modes: [String] {
        let p = model.connections.profile(for: Location(connectionId: connectionId, bucket: bucket))
        let listed = p?.feature("objectLock")?.params?["modes"].flatMap { v -> [String]? in
            if case .array(let a) = v { return a.compactMap(\.string) }
            return nil
        }
        return listed ?? ["GOVERNANCE", "COMPLIANCE"]
    }

    /// Switching the unit takes the same period in the other unit from the
    /// backend's last answer.
    private var unitBinding: Binding<Unit> {
        Binding {
            unit
        } set: { u in
            if u == .years, let y = check?.years { amount = y }
            if u == .days, let d = check?.days { amount = d }
            unit = u
        }
    }

    private func load() async {
        do {
            let c = try await model.api.bucketGetObjectLock(connectionId: connectionId, bucket: bucket)
            config = c
            mode = c.mode ?? ""
            if let y = c.years, y > 0 {
                amount = y
                unit = .years
            } else if let d = c.days, d > 0 {
                amount = d
            }
        } catch {
            self.error = error as? RPCError
        }
    }

    private func save() async {
        do {
            try await model.api.bucketSetObjectLockDefault(
                connectionId: connectionId, bucket: bucket, mode: mode,
                days: mode.isEmpty || unit == .years ? nil : amount, years: mode.isEmpty || unit == .days ? nil : amount)
            saved = true
            error = nil
        } catch {
            self.error = error as? RPCError
        }
    }
}

// MARK: Unfinished uploads

private struct UploadsTab: View {
    @Environment(AppModel.self) private var model
    let connectionId: String
    let bucket: String
    let maxOlderThanDays: Int

    struct Pending: Identifiable {
        let id = UUID()
        var uploads: [UploadRef]?
        var olderThanDays: Int?
        var plan: AbortPlan
        var changedFrom: Int?
    }

    @State private var uploads: [MultipartUpload] = []
    @State private var loaded = false
    @State private var selection: Set<String> = []
    @State private var olderThan = 7
    @State private var pending: Pending?
    @State private var error: RPCError?
    @State private var result: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Table(uploads, selection: $selection) {
                TableColumn("Object") { u in Text(u.key).lineLimit(1).truncationMode(.middle) }
                TableColumn("Started") { u in Text(u.initiated.map { Formats.date($0) } ?? "—") }
                TableColumn("Parts") { u in
                    Text(u.parts.map { Formats.integer($0) } ?? "—").monospacedDigit()
                        .frame(maxWidth: .infinity, alignment: .trailing)
                }
                .width(60)
                TableColumn("Size") { u in
                    Text((u.size ?? 0).formatted(.byteCount(style: .file))).monospacedDigit()
                        .frame(maxWidth: .infinity, alignment: .trailing)
                }
                .width(90)
            }
            .overlay {
                if loaded && uploads.isEmpty {
                    ContentUnavailableView("No Unfinished Uploads", systemImage: "checkmark.circle")
                }
            }
            HStack {
                Button("Abort Selected…") {
                    let refs = uploads.filter { selection.contains($0.id) }.map { UploadRef(key: $0.key, uploadId: $0.uploadId) }
                    Task { await plan(uploads: refs, olderThanDays: nil) }
                }
                .disabled(selection.isEmpty)
                Spacer()
                Text("Older than")
                TextField("", value: $olderThan, format: .number)
                    .multilineTextAlignment(.trailing)
                    .frame(width: 50)
                Text("days")
                Button("Abort…") { Task { await plan(uploads: nil, olderThanDays: olderThan) } }
                    .disabled(olderThan < 1 || (maxOlderThanDays > 0 && olderThan > maxOlderThanDays))
            }
            .controlSize(.large)
            if let result { Text(result).font(.body).foregroundStyle(.secondary) }
            TabError(error: error)
        }
        .padding(16)
        .task { await load() }
        .alert(
            String(AttributedString(localized: "Abort ^[\(pending?.plan.count ?? 0) unfinished upload](inflect: true)?").characters),
            isPresented: Binding {
                pending != nil
            } set: {
                if !$0 { pending = nil }
            }, presenting: pending
        ) { p in
            Button("Abort", role: .destructive) { Task { await abort(p) } }
                .disabled(p.plan.count == 0)
            Button("Cancel", role: .cancel) {}
                .keyboardShortcut(.defaultAction)
        } message: { p in
            Text(planText(p))
        }
    }

    private func planText(_ p: Pending) -> String {
        var lines: [String] = []
        if let was = p.changedFrom {
            lines.append(String(localized: "The uploads changed since you looked (\(was) then)."))
        }
        let size = (p.plan.size ?? 0).formatted(.byteCount(style: .file))
        lines.append(String(localized: "\(p.plan.parts ?? 0) parts, \(size), are removed. Uploads of other programs count too."))
        if let o = p.plan.oldest, let n = p.plan.newest {
            lines.append(String(localized: "Started between \(Formats.date(o, time: false)) and \(Formats.date(n, time: false))."))
        }
        if let u = p.plan.uncounted, u > 0 {
            lines.append(String(localized: "The parts of \(u) of them were not counted."))
        }
        return lines.joined(separator: "\n")
    }

    private func load() async {
        do {
            uploads = try await model.api.bucketListUploads(connectionId: connectionId, bucket: bucket)
            error = nil
        } catch {
            self.error = error as? RPCError
        }
        loaded = true
    }

    private func plan(uploads refs: [UploadRef]?, olderThanDays: Int?, changedFrom: Int? = nil) async {
        do {
            let p = try await model.api.bucketPlanAbortUploads(
                connectionId: connectionId, bucket: bucket, uploads: refs, olderThanDays: olderThanDays)
            pending = Pending(uploads: refs, olderThanDays: olderThanDays, plan: p, changedFrom: changedFrom)
        } catch {
            self.error = error as? RPCError
        }
    }

    private func abort(_ p: Pending) async {
        do {
            let r = try await model.api.bucketAbortUploads(
                connectionId: connectionId, bucket: bucket, uploads: p.uploads, olderThanDays: p.olderThanDays, plan: p.plan.plan)
            result =
                String(localized: "\(r.aborted) aborted, \(r.alreadyGone ?? 0) were gone already.")
                + ((r.errors ?? []).isEmpty ? "" : " " + String(localized: "\((r.errors ?? []).count) could not be aborted."))
            selection = []
            await load()
        } catch let e as RPCError where e.detail == "abortPlanChanged" {
            // Another set now: plan again and ask again.
            await plan(uploads: p.uploads, olderThanDays: p.olderThanDays, changedFrom: p.plan.count)
        } catch {
            self.error = error as? RPCError
        }
    }
}

// MARK: Encryption (the bucket's default key)

private struct EncryptionTab: View {
    @Environment(AppModel.self) private var model
    let connectionId: String
    let bucket: String

    /// Follow the connection, no key, or a key id.
    @State private var choice = ""
    @State private var connectionKey: String?
    @State private var loaded = false
    @State private var error: RPCError?

    private static let follow = "\u{0}follow"
    private static let none = "\u{0}none"

    var body: some View {
        Form {
            Section {
                Picker(
                    "New objects are encrypted with",
                    selection: Binding {
                        choice
                    } set: { c in
                        guard c != choice else { return }
                        choice = c
                        // Only the user's choice writes: opening the tab changes nothing.
                        Task { await save(c) }
                    }
                ) {
                    Text("The connection's key (\(model.keys.key(connectionKey)?.name ?? String(localized: "none")))").tag(Self.follow)
                    Text("No key").tag(Self.none)
                    ForEach(model.keys.items) { k in
                        Text(verbatim: "\(k.name) — \(fingerprint(k.fingerprint).prefix(9))").tag(k.id)
                    }
                }
                .disabled(!loaded)
            } footer: {
                Text(
                    "The key is also tried on objects that need one. A bucket has one key: to change it, copy the objects into another bucket."
                )
                .noteText()
            }
            TabError(error: error)
        }
        .formStyle(.grouped)
        .task { await load() }
    }

    private func load() async {
        do {
            let defaults = try await model.api.keyDefaults(connectionId: connectionId)
            connectionKey = defaults.first { $0.bucket == nil }?.keyId
            if let own = defaults.first(where: { $0.bucket == bucket }) {
                choice = own.keyId ?? Self.none
            } else {
                choice = Self.follow
            }
            loaded = true
        } catch {
            self.error = error as? RPCError
        }
    }

    private func save(_ c: String) async {
        do {
            switch c {
            case Self.follow: try await model.api.keyClearDefault(connectionId: connectionId, bucket: bucket)
            case Self.none: try await model.api.keySetDefault(connectionId: connectionId, bucket: bucket, keyId: nil)
            default: try await model.api.keySetDefault(connectionId: connectionId, bucket: bucket, keyId: c)
            }
            error = nil
            await model.keys.reload()
            await model.connections.reloadBucket(.init(connectionId: connectionId, bucket: bucket))
            if model.browser.location?.bucket == bucket {
                model.browser.reload()
            }
        } catch {
            self.error = error as? RPCError
        }
    }
}

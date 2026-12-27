import OctoKit
import OctoRPC
import SwiftUI

/// The Jobs window (design: Sync): saved jobs on the left, the selected one
/// with its dry run and last run on the right.
struct JobsWindow: View {
    @Environment(AppModel.self) private var model
    @State private var selection: String?
    @State private var editor: JobEditorTarget?
    @State private var deleting: Job?

    var body: some View {
        let jobs = model.jobs
        NavigationSplitView {
            List(jobs.items, selection: $selection) { j in
                JobCard(model: model, job: j)
                    .tag(j.id)
                    .contextMenu {
                        Button("Edit…") { editor = .edit(j) }
                            .disabled(j.run?.active == true)
                        Button("Delete…", role: .destructive) { deleting = j }
                            .disabled(j.run?.active == true)
                    }
            }
            .listStyle(.sidebar)
            .navigationSplitViewColumnWidth(min: 240, ideal: 300, max: 400)
            .overlay {
                if jobs.loaded && jobs.items.isEmpty {
                    ContentUnavailableView {
                        Label("No Jobs", systemImage: "arrow.triangle.2.circlepath")
                    } description: {
                        Text("A job copies, moves or synchronizes a folder of this Mac and a place of a connection, or two places.")
                    } actions: {
                        Button("New Job…") { editor = .new }
                            .controlSize(.large)
                    }
                }
            }
        } detail: {
            if let j = jobs.job(selection) {
                JobDetail(job: j, edit: { editor = .edit(j) })
                    .id(j.id)
            } else {
                ContentUnavailableView("No Job Selected", systemImage: "arrow.triangle.2.circlepath")
            }
        }
        .navigationTitle("Jobs")
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button {
                    editor = .new
                } label: {
                    Label("New Job", systemImage: "plus")
                }
                .help("New Job")
            }
        }
        .sheet(item: $editor) { target in
            JobEditorSheet(target: target) { saved in selection = saved.id }
                .environment(model)
        }
        .alert(
            "Delete Job “\(deleting?.name ?? "")”?",
            isPresented: Binding {
                deleting != nil
            } set: {
                if !$0 { deleting = nil }
            },
            presenting: deleting
        ) { j in
            Button("Delete", role: .destructive) {
                Task {
                    do {
                        try await model.api.jobDelete(id: j.id)
                    } catch {
                        model.alertError = error as? RPCError
                    }
                }
            }
            Button("Cancel", role: .cancel) {}
                .keyboardShortcut(.defaultAction)
        } message: { _ in
            Text("Only the job is deleted, not what it copied.")
        }
        .frame(minWidth: 900, minHeight: 560)
        .task(id: model.backend.readyCount) {
            await jobs.reload()
            if selection == nil {
                selection = jobs.items.first?.id
            }
        }
    }
}

enum JobEditorTarget: Identifiable {
    case new
    case edit(Job)

    var id: String {
        switch self {
        case .new: "new"
        case .edit(let j): j.id
        }
    }
}

// MARK: The list

private struct JobCard: View {
    /// Passed in: table cells and list rows are hosted apart from the window's environment.
    let model: AppModel
    @Environment(\.backgroundProminence) private var prominence
    let job: Job

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack(spacing: 6) {
                Circle().fill(prominence == .increased ? Color.white : color)
                    .frame(width: 8, height: 8).accessibilityHidden(true)
                Text(job.name).fontWeight(.semibold).lineLimit(1)
                Spacer()
                Text(JobTexts.state(job.run)).noteText()
            }
            Text(JobTexts.route(job, model))
                .font(.noteMono)
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .truncationMode(.tail)
            if job.run?.state == "running", let p = JobTexts.progress(job.run) {
                ThinProgress(value: p)
            }
            Text(JobTexts.detailLine(job))
                .noteText()
                .lineLimit(1)
        }
        .padding(.vertical, 6)
    }

    private var color: Color {
        switch job.run?.state {
        case "running", "queued": .blue
        case "failed", "interrupted": .red
        case "done": .green
        default: job.plan != nil ? .orange : .secondary
        }
    }
}

// MARK: A job

private struct JobDetail: View {
    @Environment(AppModel.self) private var model
    let job: Job
    let edit: () -> Void
    @State private var dryRun: Task<Void, Never>?
    @State private var dryRunError: RPCError?
    @State private var confirmText = ""
    @State private var runError: RPCError?

    var body: some View {
        VStack(spacing: 0) {
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    header
                    HStack(alignment: .center, spacing: 12) {
                        EndpointCard(title: String(localized: "From"), endpoint: job.source)
                        Image(systemName: "arrow.right").font(.system(size: 18)).foregroundStyle(.secondary)
                        EndpointCard(title: String(localized: "To"), endpoint: job.dest)
                    }
                    if job.run?.active == true || job.run?.started != nil {
                        RunSection(job: job)
                    }
                    PlanSection(job: job, dryRunning: dryRun != nil, error: dryRunError, confirmText: $confirmText)
                    OptionsSummary(job: job)
                }
                .padding(20)
            }
            Divider()
            footer
        }
    }

    private var header: some View {
        HStack(alignment: .firstTextBaseline) {
            VStack(alignment: .leading, spacing: 2) {
                Text(job.name).font(.system(size: 18, weight: .bold))
                Text(JobTexts.route(job, model)).foregroundStyle(.secondary)
            }
            Spacer()
            StatusChip(JobTexts.mode(job.mode))
            Button("Edit…", action: edit)
                .controlSize(.large)
                .disabled(job.run?.active == true)
        }
    }

    private var footer: some View {
        HStack(spacing: 10) {
            if let blocked = job.runBlocked, job.canRun != true, job.run?.active != true {
                Text(BackendTexts.detail(blocked) ?? blocked)
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            }
            if let e = runError {
                Text(BackendTexts.errorText(e)).errorText().lineLimit(2)
            }
            Spacer()
            if dryRun != nil {
                Button("Stop Dry Run") { dryRun?.cancel() }
            } else {
                Button(job.plan == nil ? "Dry Run" : "Dry Run Again") { startDryRun() }
                    .disabled(job.run?.active == true)
            }
            if job.run?.active == true {
                Button("Stop") {
                    Task {
                        do { try await model.api.jobCancel(id: job.id) } catch { runError = error as? RPCError }
                    }
                }
            } else {
                Button(JobTexts.runTitle(job.mode)) { Task { await run() } }
                    .keyboardShortcut(.defaultAction)
                    .disabled(!canRun)
            }
        }
        .controlSize(.large)
        .padding(.horizontal, 20)
        .padding(.vertical, 12)
    }

    /// The backend says whether it can run; a plan with a confirmReason also
    /// needs the user to type the number of deletions.
    private var canRun: Bool {
        guard job.canRun == true else { return false }
        if let plan = job.plan, plan.confirmReason != nil {
            return Int(confirmText.trimmingCharacters(in: .whitespaces)) == plan.delete
        }
        return true
    }

    private func startDryRun() {
        dryRunError = nil
        confirmText = ""
        dryRun = Task {
            defer { dryRun = nil }
            do {
                _ = try await model.api.jobDryRun(id: job.id)
                if let j = try? await model.api.jobGet(id: job.id) {
                    model.jobs.put(j)
                }
            } catch {
                let e = error as? RPCError
                if e?.isCanceled != true {
                    dryRunError = e
                }
            }
        }
    }

    private func run() async {
        runError = nil
        let confirm = job.plan?.confirmReason != nil ? job.plan?.delete : nil
        do {
            model.jobs.put(try await model.api.jobRun(id: job.id, confirmDeletes: confirm))
            confirmText = ""
        } catch {
            runError = error as? RPCError
        }
    }
}

private struct EndpointCard: View {
    @Environment(AppModel.self) private var model
    let title: String
    let endpoint: JobEndpoint

    var body: some View {
        Card {
            VStack(alignment: .leading, spacing: 4) {
                Text(title).noteText()
                Label {
                    Text(JobTexts.endpointName(endpoint, model))
                } icon: {
                    if endpoint.type == .local {
                        ObjectIcon(isFolder: true)
                    } else {
                        Image(systemName: "externaldrive.connected.to.line.below").foregroundStyle(.tint)
                    }
                }
                .font(.body.weight(.semibold))
                Text(JobTexts.endpointPath(endpoint))
                    .font(.noteMono)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
                    .truncationMode(.middle)
                if let k = model.keys.key(endpoint.keyId) {
                    Text("SSE-C · \(k.name)").font(.note).foregroundStyle(Tone.success.ink)
                }
            }
        }
    }
}

private struct PlanSection: View {
    let job: Job
    let dryRunning: Bool
    let error: RPCError?
    @Binding var confirmText: String

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 10) {
                Text(title).font(.headline)
                if let p = job.plan, !dryRunning {
                    StatusChip("+\(Formats.integer(p.add)) \(String(localized: "add"))" as String, tone: .success)
                    StatusChip("\(Formats.integer(p.update)) \(String(localized: "update"))" as String, tone: .info)
                    if p.delete > 0 {
                        StatusChip("−\(Formats.integer(p.delete)) \(String(localized: "delete"))" as String, tone: .danger)
                    }
                    if let ds = p.deleteSource, ds > 0 {
                        StatusChip(String(localized: "\(ds) removed from the source"), tone: .warning)
                    }
                }
                if dryRunning {
                    ProgressView().controlSize(.small)
                    Text("Checking…").foregroundStyle(.secondary)
                }
            }
            if let error {
                Label(BackendTexts.errorText(error), systemImage: "exclamationmark.triangle").foregroundStyle(Palette.dangerText)
            }
            if let p = job.plan, !dryRunning {
                if let items = p.items, !items.isEmpty {
                    PlanItems(items: items)
                    if p.truncated == true {
                        Text("Only the first \(items.count) changes are listed.").noteText()
                    }
                } else {
                    Text("Nothing to change.").foregroundStyle(.secondary)
                }
                notes(p)
                if let reason = p.confirmReason {
                    Banner(.danger, showsIcon: false) {
                        Text(BackendTexts.detail(reason, .object(["delete": .number(Double(p.delete))])) ?? reason)
                            .fixedSize(horizontal: false, vertical: true)
                        HStack {
                            Text("Type the number of files to delete to confirm:")
                            TextField(String(p.delete), text: $confirmText)
                                .textFieldStyle(.roundedBorder)
                                .frame(width: 80)
                                .foregroundStyle(.primary)
                        }
                    }
                }
            } else if !dryRunning {
                Text(
                    job.mode == .sync
                        ? "A sync runs only after a fresh dry run: it shows what will be copied and deleted."
                        : "Run a dry run to see what the job would change."
                )
                .foregroundStyle(.secondary)
            }
        }
    }

    private var title: String {
        guard let at = job.plan?.at else { return String(localized: "Dry Run") }
        return String(localized: "Dry Run · \(at.formatted(.relative(presentation: .named)))")
    }

    @ViewBuilder
    private func notes(_ p: PlanSummary) -> some View {
        if p.delete > 0 {
            Text(
                p.deletesRecoverable == true
                    ? "The destination keeps versions: deleted files become delete markers and can be restored."
                    : "Deleted files cannot be restored."
            )
            .foregroundStyle(.secondary)
        }
        ForEach(p.keyChecks ?? [], id: \.self) { k in
            if k.needKey > 0 || k.otherKey > 0 {
                Label(
                    String(
                        localized:
                            "\(k.side == "source" ? String(localized: "Source") : String(localized: "Destination")): \(k.needKey) of \(k.checked) checked objects need a key, \(k.otherKey) another key"
                    ) + ((k.examples ?? []).isEmpty ? "" : " — " + (k.examples ?? []).joined(separator: ", ")),
                    systemImage: "key"
                )
                .font(.callout)
                .foregroundStyle(Tone.warning.ink)
            }
        }
        ForEach((p.skipped?.counts ?? [:]).sorted(by: { $0.key < $1.key }), id: \.key) { code, n in
            Label(BackendTexts.jobSkipped(code, n) ?? "\(code): \(n)", systemImage: "arrow.uturn.right")
                .font(.callout)
                .foregroundStyle(.secondary)
        }
        ForEach(Array((p.errors ?? []).prefix(5).enumerated()), id: \.offset) { _, e in
            Label((e.path.map { $0 + ": " } ?? "") + e.message, systemImage: "exclamationmark.triangle")
                .errorText()
        }
    }
}

private struct PlanItems: View {
    let items: [PlanSummary.Item]

    var body: some View {
        Card(inset: false) {
            ForEach(Array(items.prefix(200).enumerated()), id: \.offset) { i, item in
                HStack(spacing: 8) {
                    OpMark(mark(item.op), tone: tone(item.op))
                        .accessibilityLabel(Self.opLabel(item.op))
                    Text(item.path).font(.callout.monospaced()).lineLimit(1).truncationMode(.middle)
                    Spacer()
                    if let size = item.size {
                        Text(size.formatted(.byteCount(style: .file))).foregroundStyle(.secondary).monospacedDigit()
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 4)
                .background(i.isMultiple(of: 2) ? Color.clear : Color.secondary.opacity(0.06))
            }
            if items.count > 200 {
                Text("… \(items.count - 200) more").noteText().padding(6)
            }
        }
    }

    private static func opLabel(_ op: String) -> String {
        switch op {
        case "add": String(localized: "Add")
        case "update": String(localized: "Update")
        case "delete": String(localized: "Delete")
        default: op
        }
    }

    private func mark(_ op: String) -> String {
        switch op {
        case "add": "+"
        case "update": "~"
        default: "−"
        }
    }

    private func tone(_ op: String) -> Tone {
        switch op {
        case "add": .success
        case "update": .info
        default: .danger
        }
    }
}

private struct RunSection: View {
    let job: Job

    var body: some View {
        let run = job.run
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("Run").font(.headline)
                Text(JobTexts.state(run)).foregroundStyle(.secondary)
                if let f = run?.finished {
                    Text("· \(Formats.date(f))").foregroundStyle(.secondary)
                }
            }
            if run?.state == "running", let p = JobTexts.progress(run) {
                ThinProgress(value: p)
            }
            Text(JobTexts.stats(run?.stats)).foregroundStyle(.secondary).monospacedDigit()
            if let d = run?.detail {
                Text(BackendTexts.detail(d) ?? d).errorText()
            } else if run?.state == "failed", let m = run?.message {
                Text(m).errorText()
            }
            ForEach(Array((run?.errors ?? []).prefix(5).enumerated()), id: \.offset) { _, e in
                Text((e.path.map { $0 + ": " } ?? "") + e.message).errorText()
            }
            ForEach((run?.skipped?.counts ?? [:]).sorted(by: { $0.key < $1.key }), id: \.key) { code, n in
                Text(BackendTexts.jobSkipped(code, n) ?? "\(code): \(n)").foregroundStyle(.secondary)
            }
        }
    }
}

private struct OptionsSummary: View {
    let job: Job

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            Text("Options").font(.headline)
            let o = job.options
            LabeledContent("Parallel transfers", value: Formats.integer(o.transfers))
            LabeledContent(
                "Bandwidth limit",
                value: o.bwLimitMBps > 0 ? String(localized: "\(o.bwLimitMBps.formatted()) MB/s") : String(localized: "None"))
            LabeledContent("Compare by checksum", value: o.checksum ? String(localized: "Yes") : String(localized: "No"))
            if job.mode == .sync {
                LabeledContent("Delete threshold", value: o.maxDelete > 0 ? Formats.integer(o.maxDelete) : String(localized: "None"))
            }
            if let f = job.filters, !f.isEmpty {
                if let inc = f.include, !inc.isEmpty { LabeledContent("Include", value: inc.joined(separator: ", ")) }
                if let exc = f.exclude, !exc.isEmpty { LabeledContent("Exclude", value: exc.joined(separator: ", ")) }
            }
        }
    }
}

/// Texts of jobs that are not codes of the backend.
enum JobTexts {
    @MainActor
    static func route(_ j: Job, _ model: AppModel) -> String {
        "\(endpointName(j.source, model)) → \(endpointName(j.dest, model))"
    }

    @MainActor
    static func endpointName(_ e: JobEndpoint, _ model: AppModel) -> String {
        switch e.type {
        case .local:
            return ((e.path ?? "") as NSString).lastPathComponent
        case .connection:
            let name = model.connections.connection(e.connectionId ?? "")?.name ?? e.connectionId ?? ""
            return e.bucket.map { "\(name) › \($0)" } ?? name
        }
    }

    @MainActor
    static func endpointPath(_ e: JobEndpoint) -> String {
        switch e.type {
        case .local: return ((e.path ?? "") as NSString).abbreviatingWithTildeInPath
        case .connection:
            let bucket = e.bucket.map { $0 + "/" } ?? ""
            return bucket + (e.prefix ?? "")
        }
    }

    static func mode(_ m: JobInput.Mode) -> String {
        switch m {
        case .sync: String(localized: "Sync")
        case .copy: String(localized: "Copy")
        case .move: String(localized: "Move")
        }
    }

    static func runTitle(_ m: JobInput.Mode) -> String {
        switch m {
        case .sync: String(localized: "Synchronize")
        case .copy: String(localized: "Copy")
        case .move: String(localized: "Move")
        }
    }

    static func state(_ run: JobRun?) -> String {
        switch run?.state {
        case "queued": String(localized: "Queued")
        case "running": String(localized: "Running")
        case "done": String(localized: "Done")
        case "failed": String(localized: "Failed")
        case "canceled": String(localized: "Stopped")
        case "interrupted": String(localized: "Interrupted")
        default: String(localized: "Not run yet")
        }
    }

    static func progress(_ run: JobRun?) -> Double? {
        guard let s = run?.stats, let total = s.totalBytes, total > 0 else { return nil }
        return min(1, Double(s.bytes ?? 0) / Double(total))
    }

    static func stats(_ s: RunStats?) -> String {
        guard let s else { return "" }
        var parts = [
            String(
                localized:
                    "\((s.bytes ?? 0).formatted(.byteCount(style: .file))) of \((s.totalBytes ?? 0).formatted(.byteCount(style: .file)))"),
            String(localized: "\(s.transfers ?? 0) of \(s.totalTransfers ?? 0) files"),
        ]
        if let d = s.deletes, d > 0 { parts.append(String(localized: "\(d) deleted")) }
        if let sp = s.speed, sp > 0 { parts.append("\(Int64(sp).formatted(.byteCount(style: .file)))/s") }
        if let e = s.errors, e > 0 { parts.append(String(localized: "\(e) errors")) }
        return parts.joined(separator: " · ")
    }

    static func sidebarStats(_ s: RunStats?) -> String {
        guard let s else { return "" }
        var parts = [
            String(
                localized:
                    "\((s.bytes ?? 0).formatted(.byteCount(style: .file))) of \((s.totalBytes ?? 0).formatted(.byteCount(style: .file)))")
        ]
        if let sp = s.speed, sp > 0 { parts.append("\(Int64(sp).formatted(.byteCount(style: .file)))/s") }
        return parts.joined(separator: " · ")
    }

    static func detailLine(_ j: Job) -> String {
        if j.run?.state == "running" {
            return sidebarStats(j.run?.stats)
        }
        if let p = j.plan, j.run?.active != true {
            return String(localized: "Dry run: \(p.add + p.update + p.delete) changes")
        }
        if let f = j.run?.finished {
            return Formats.date(f)
        }
        return ""
    }
}

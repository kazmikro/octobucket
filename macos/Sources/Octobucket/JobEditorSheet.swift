import OctoKit
import OctoRPC
import SwiftUI

/// A new or saved job, judged by `job.validate` as it is set up; saved only
/// when the user says so (a saved change drops the job's dry run).
struct JobEditorSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let target: JobEditorTarget
    let saved: (Job) -> Void

    @State private var input: JobInput?
    @State private var defaults: JobDefaults?
    @State private var check: JobCheck?
    @State private var includeText = ""
    @State private var excludeText = ""
    @State private var busy = false
    @State private var error: RPCError?

    var body: some View {
        SheetScaffold(
            editing == nil ? String(localized: "New Job") : String(localized: "Edit Job"),
            layout: .sectioned, width: 580
        ) {
            if input != nil {
                form
            } else {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        } leading: {
            if let w = check?.warning {
                Label(BackendTexts.detail(w.reason, w.params) ?? w.reason, systemImage: "exclamationmark.triangle")
                    .font(.callout).foregroundStyle(Tone.warning.ink).lineLimit(2)
            } else if let e = error {
                Text(BackendTexts.errorText(e)).errorText().lineLimit(2)
            } else if editing != nil {
                Text("Saving a change needs a new dry run.").font(.callout).foregroundStyle(.secondary)
            }
        } buttons: {
            if busy { ProgressView().controlSize(.small) }
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
            Button("Save") { Task { await save() } }
                .keyboardShortcut(.defaultAction)
                .disabled(input == nil || check?.reason != nil || busy)
        }
        .frame(maxHeight: 680)
        .task { await load() }
        .task(id: input) {
            check = nil
            try? await Task.sleep(for: .milliseconds(250))
            guard !Task.isCancelled, let input else { return }
            check = try? await model.api.jobValidate(input, id: editing?.id)
        }
    }

    private var editing: Job? {
        if case .edit(let j) = target { return j }
        return nil
    }

    private var form: some View {
        Form {
            Section {
                TextField("Name", text: bind(\.name), prompt: Text("e.g. Site → static-site"))
                problem("name")
                Picker("Mode", selection: bind(\.mode)) {
                    ForEach(JobInput.Mode.allCases, id: \.self) { m in
                        Text(JobTexts.mode(m)).tag(m)
                    }
                }
                .pickerStyle(.segmented)
                Text(modeHint).noteText()
            }
            Section("From") {
                EndpointEditor(endpoint: bind(\.source), filters: input?.filters)
                problem("source")
            }
            Section("To") {
                EndpointEditor(endpoint: bind(\.dest), filters: nil)
                problem("dest")
            }
            Section("Options") {
                Stepper(
                    "Parallel transfers: \(input?.options.transfers ?? 0)", value: bind(\.options.transfers),
                    in: range(defaults?.limits.transfers))
                problem("transfers")
                LabeledContent("Bandwidth limit, MB/s (0: none)") {
                    TextField("Bandwidth limit, MB/s (0: none)", value: bind(\.options.bwLimitMBps), format: .number)
                        .labelsHidden()
                        .multilineTextAlignment(.trailing)
                        .frame(width: 64)
                }
                problem("bwLimitMBps")
                Stepper(
                    "Retries: \(input?.options.retries ?? 0)", value: bind(\.options.retries),
                    in: range(defaults?.limits.retries))
                Toggle("Compare by checksum", isOn: bind(\.options.checksum))
                if input?.mode == .sync {
                    LabeledContent("Delete threshold (0: none)") {
                        TextField("Delete threshold (0: none)", value: bind(\.options.maxDelete), format: .number)
                            .labelsHidden()
                            .multilineTextAlignment(.trailing)
                            .frame(width: 64)
                    }
                    problem("maxDelete")
                }
            }
            Section {
                VStack(alignment: .leading) {
                    Text("Include (one pattern a line)").font(.note)
                    TextEditor(text: $includeText).font(.callout.monospaced()).frame(height: 44)
                }
                VStack(alignment: .leading) {
                    Text("Exclude (one pattern a line)").font(.note)
                    TextEditor(text: $excludeText).font(.callout.monospaced()).frame(height: 44)
                }
                problem("filters")
                if input?.mode == .sync {
                    Toggle(
                        "Delete excluded files in the destination",
                        isOn: Binding {
                            input?.filters?.deleteExcluded ?? false
                        } set: { on in
                            var f = input?.filters ?? JobFilters()
                            f.deleteExcluded = on ? true : nil
                            input?.filters = f.isEmpty ? nil : f
                        })
                }
            } header: {
                Text("Filters")
            } footer: {
                Text("rclone patterns below each side's folder: * within a name, ** across folders; a leading / anchors to the folder.")
                    .noteText()
            }
        }
        .formStyle(.grouped)
        .onChange(of: includeText) { setPatterns() }
        .onChange(of: excludeText) { setPatterns() }
    }

    private var modeHint: String {
        switch input?.mode {
        case .sync:
            String(
                localized: "Makes the destination like the source: copies what is new or changed and deletes what the source no longer has."
            )
        case .move: String(localized: "Copies files to the destination and removes them from the source.")
        default: String(localized: "Copies what is new or changed; deletes nothing.")
        }
    }

    @ViewBuilder
    private func problem(_ field: String) -> some View {
        if let c = check, let reason = c.reason, let f = c.field, f == field || f.hasPrefix(field + ".") {
            Text(BackendTexts.detail(reason, c.params) ?? reason)
                .errorText()
        }
    }

    private func bind<T>(_ path: WritableKeyPath<JobInput, T>) -> Binding<T> {
        Binding {
            input![keyPath: path]
        } set: {
            input?[keyPath: path] = $0
        }
    }

    private func range(_ l: JobDefaults.Limit?) -> ClosedRange<Int> {
        guard let l else { return 0...64 }
        return Int(l.min)...Int(l.max)
    }

    private func setPatterns() {
        func lines(_ t: String) -> [String]? {
            let l = t.split(separator: "\n").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
            return l.isEmpty ? nil : l
        }
        var f = input?.filters ?? JobFilters()
        f.include = lines(includeText)
        f.exclude = lines(excludeText)
        input?.filters = f.isEmpty ? nil : f
    }

    private func load() async {
        defaults = try? await model.api.jobDefaults()
        if let j = editing {
            var i = j.input
            // A saved prefix is an address, not text the user typed.
            i.source.prefixTyped = nil
            i.dest.prefixTyped = nil
            input = i
            includeText = (j.filters?.include ?? []).joined(separator: "\n")
            excludeText = (j.filters?.exclude ?? []).joined(separator: "\n")
        } else {
            let loc = model.browser.location
            input = JobInput(
                name: "", mode: defaults?.mode ?? .sync, source: .local(""),
                dest: loc.map { .connection($0.connectionId, bucket: $0.bucket, prefix: $0.prefix) }
                    ?? .connection(model.connections.items.first?.id ?? "", bucket: nil, prefix: ""),
                options: defaults?.options ?? JobOptions())
        }
    }

    private func save() async {
        guard let input else { return }
        busy = true
        defer { busy = false }
        do {
            let j =
                if let e = editing {
                    try await model.api.jobUpdate(id: e.id, input)
                } else {
                    try await model.api.jobCreate(input)
                }
            model.jobs.put(j)
            saved(j)
            dismiss()
        } catch {
            self.error = error as? RPCError
        }
    }
}

/// One side of a job: a folder of this Mac or a place of a connection.
private struct EndpointEditor: View {
    @Environment(AppModel.self) private var model
    @Binding var endpoint: JobEndpoint
    let filters: JobFilters?
    @State private var stat: LocalStat?

    var body: some View {
        Picker("Where", selection: kind) {
            Text("This Mac").tag(JobEndpoint.Kind.local)
            Text("Connection").tag(JobEndpoint.Kind.connection)
        }
        .pickerStyle(.segmented)
        .labelsHidden()
        if endpoint.type == .local {
            LabeledContent("Folder") {
                HStack {
                    TextField(
                        "Folder",
                        text: Binding {
                            endpoint.path ?? ""
                        } set: {
                            endpoint.path = $0
                        },
                        prompt: Text("/Users/…")
                    )
                    .labelsHidden()
                    .font(.callout.monospaced())
                    .frame(width: 260)
                    Button("Choose…") {
                        if let url = Panels.chooseFolder() {
                            endpoint.path = url.path
                        }
                    }
                    .controlSize(.small)
                }
            }
            if let s = stat, s.exists {
                Text(s.isDir ? folderHint(s) : String(localized: "Not a folder"))
                    .noteText()
            }
        } else {
            let connections = model.connections
            Picker(
                "Connection",
                selection: Binding {
                    endpoint.connectionId ?? ""
                } set: { id in
                    endpoint.connectionId = id
                    endpoint.bucket = nil
                    endpoint.keyId = nil
                }
            ) {
                ForEach(connections.items) { c in
                    Text(c.name).tag(c.id)
                }
            }
            if let id = endpoint.connectionId, model.hasBuckets(id) {
                Picker(
                    "Bucket",
                    selection: Binding {
                        endpoint.bucket ?? ""
                    } set: {
                        endpoint.bucket = $0.isEmpty ? nil : $0
                        endpoint.keyId = nil
                    }
                ) {
                    Text("Choose…").tag("")
                    ForEach(connections.buckets[id]?.value ?? [], id: \.name) { b in
                        Text(b.name).tag(b.name)
                    }
                }
                .task(id: id) {
                    if connections.buckets[id]?.value == nil {
                        await connections.loadBuckets(id)
                    }
                }
            }
            LabeledContent("Folder") {
                TextField(
                    "Folder",
                    text: Binding {
                        endpoint.prefix ?? ""
                    } set: {
                        endpoint.prefix = $0
                        // Text the user edited is read as typed (`\` separates folders of a path).
                        endpoint.prefixTyped = true
                    }, prompt: Text("The top")
                )
                .labelsHidden()
                .font(.callout.monospaced())
            }
            if offersKeys {
                Picker(
                    "SSE-C key",
                    selection: Binding {
                        endpoint.keyId ?? ""
                    } set: {
                        endpoint.keyId = $0.isEmpty ? nil : $0
                    }
                ) {
                    Text("None").tag("")
                    ForEach(model.keys.items) { k in
                        Text(k.name).tag(k.id)
                    }
                }
            }
        }
        EmptyView()
            .task(id: "\(endpoint.path ?? "")|\(String(describing: filters))") {
                guard endpoint.type == .local, let p = endpoint.path, p.hasPrefix("/") else {
                    stat = nil
                    return
                }
                try? await Task.sleep(for: .milliseconds(300))
                guard !Task.isCancelled else { return }
                stat = try? await model.api.localStat(path: p, filters: filters)
            }
    }

    private func folderHint(_ s: LocalStat) -> String {
        let size = s.bytes.formatted(.byteCount(style: .file))
        let files =
            s.truncated
            ? String(localized: "Files: more than \(s.files) · \(size)")
            : String(localized: "Files: \(s.files) · \(size)")
        return s.filtered == true ? String(localized: "\(files) (selected by the filters)") : files
    }

    /// A key for a side only where the bucket offers both syncKeys and sseC.
    private var offersKeys: Bool {
        guard let id = endpoint.connectionId, let b = endpoint.bucket else { return false }
        let loc = Location(connectionId: id, bucket: b)
        guard let p = model.connections.profile(for: loc) else { return false }
        return p.offers("syncKeys") && p.offers("sseC")
    }

    private var kind: Binding<JobEndpoint.Kind> {
        Binding {
            endpoint.type
        } set: { k in
            guard k != endpoint.type else { return }
            endpoint = k == .local ? .local("") : .connection(model.connections.items.first?.id ?? "", bucket: nil, prefix: "")
        }
    }
}

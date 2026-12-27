import AppKit
import OctoKit
import OctoRPC
import SwiftUI
import UniformTypeIdentifiers

/// What the connection sheet edits: a new connection, or a saved one.
enum ConnectionEditor: Identifiable, Hashable {
    case new
    case edit(String)

    var id: String {
        switch self {
        case .new: "new"
        case .edit(let c): c
        }
    }

    var connectionId: String? {
        if case .edit(let c) = self { return c }
        return nil
    }
}

/// The sheet of a new or saved connection (design: Sheet · New connection):
/// providers to choose from, the provider's form, the test and its result.
struct ConnectionSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var form: ConnectionForm
    @State private var trustOffer: RPCError?

    init(form: ConnectionForm) {
        _form = State(initialValue: form)
    }

    var body: some View {
        SheetScaffold(
            form.editing ? String(localized: "Edit Connection") : String(localized: "New Connection"),
            subtitle: String(localized: "Access keys are kept in the macOS Keychain, not in the settings file."),
            layout: .sectioned, width: 600
        ) {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if let e = form.loadError {
                        Label(BackendTexts.errorText(e), systemImage: "exclamationmark.triangle")
                            .foregroundStyle(.secondary)
                    } else if !form.loaded {
                        ProgressView()
                            .frame(maxWidth: .infinity)
                    } else {
                        if !form.editing {
                            ProviderGrid(form: form)
                        }
                        ConnectionFields(form: form)
                        WarningsView(form: form)
                        TestResultView(form: form)
                    }
                }
                .padding(.horizontal, 20)
                .padding(.vertical, 16)
            }
            .frame(maxHeight: 620)
        } leading: {
            footerLeading
        } buttons: {
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
            Button(form.editing ? "Save" : "Add") {
                Task {
                    if let c = await form.save() {
                        await model.connectionSaved(c, edited: form.editing)
                        dismiss()
                    }
                }
            }
            .keyboardShortcut(.defaultAction)
            .disabled(!form.canSave)
        }
        .task { await form.load() }
        .onDisappear { Task { await form.close() } }
        .onChange(of: testFailure) {
            if let e = testFailure, e.kind == "untrusted", e.detail == "identityUnknown" {
                trustOffer = e
            }
        }
        .alert("Trust This Server?", isPresented: trusting, presenting: trustOffer) { e in
            Button("Trust") { Task { await form.trust(e) } }
            Button("Cancel", role: .cancel) {}
                .keyboardShortcut(.defaultAction)
        } message: { e in
            Text(BackendTexts.errorText(e) + "\n\n" + (e.params?["pin"]?["fingerprint"]?.string ?? ""))
        }
    }

    @ViewBuilder
    private var footerLeading: some View {
        Button(isTested ? "Test Again" : "Test Connection") {
            Task { await form.runTest() }
        }
        .disabled(!form.canTest)
        if form.isTesting || form.resolving {
            ProgressView()
                .controlSize(.small)
        }
        if let e = form.saveError {
            Text(BackendTexts.errorText(e))
                .errorText()
                .lineLimit(2)
                .help(BackendTexts.errorText(e))
        }
    }

    private var isTested: Bool {
        switch form.test {
        case .passed, .failed: true
        default: false
        }
    }

    private var testFailure: RPCError? {
        if case .failed(let e) = form.test { return e }
        return nil
    }

    private var trusting: Binding<Bool> {
        Binding {
            trustOffer != nil
        } set: {
            if !$0 { trustOffer = nil }
        }
    }
}

// MARK: Providers

private struct ProviderGrid: View {
    let form: ConnectionForm

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("Provider")
                .font(.groupHeader)
            LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 8), count: 3), spacing: 8) {
                ForEach(form.providers) { p in
                    ProviderTile(provider: p, selected: p.id == form.descriptor?.id) {
                        form.selectProvider(p.id)
                    }
                }
            }
            if let url = form.descriptor?.keysUrl.flatMap(URL.init(string:)) {
                Link("Where to get access keys", destination: url)
                    .padding(.top, 2)
            }
        }
    }
}

private struct ProviderTile: View {
    let provider: ProviderDescriptor
    let selected: Bool
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 10) {
                Text(provider.badge ?? String(BackendTexts.providerText(provider.name).prefix(2)))
                    .font(.note.weight(.bold))
                    .foregroundStyle(.white)
                    .frame(width: 28, height: 28)
                    .background(selected ? AnyShapeStyle(.tint) : AnyShapeStyle(.gray), in: .rect(cornerRadius: 7))
                VStack(alignment: .leading, spacing: 1) {
                    Text(BackendTexts.providerText(provider.name))
                        .fontWeight(.semibold)
                        .lineLimit(1)
                    Text(BackendTexts.providerText(provider.hint))
                        .noteText()
                        .lineLimit(1)
                }
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 10)
            .frame(minHeight: 48)
            .background(Color(nsColor: .controlBackgroundColor), in: .rect(cornerRadius: 10))
            .overlay {
                RoundedRectangle(cornerRadius: 10)
                    .strokeBorder(
                        selected ? AnyShapeStyle(.tint) : AnyShapeStyle(.separator),
                        lineWidth: selected ? 2 : 0.5)
            }
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(selected ? .isSelected : [])
        .help(BackendTexts.providerText(provider.hint))
    }
}

// MARK: Fields

private struct ConnectionFields: View {
    @Bindable var form: ConnectionForm

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            GroupedRows {
                FormRow(String(localized: "Name"), problem: problemText(form.nameProblem)) {
                    TextField("Name", text: $form.name, prompt: Text("e.g. backups-eu"))
                        .textFieldStyle(.roundedBorder)
                        .labelsHidden()
                        .multilineTextAlignment(.trailing)
                        .frame(width: 300)
                        .invalid(form.nameProblem != nil)
                }
                ForEach(form.groups.first { $0.id.isEmpty }?.fields ?? []) { f in
                    Divider()
                    SchemaField(form: form, field: f)
                }
            }
            ForEach(form.groups.filter { !$0.id.isEmpty }) { g in
                SectionView(form: form, group: g)
            }
            ForEach(form.otherProblems, id: \.self) { p in
                Label(BackendTexts.detail(p.reason, p.params) ?? p.reason, systemImage: "exclamationmark.circle")
                    .errorText()
            }
            if let e = form.resolveError {
                Label(BackendTexts.errorText(e), systemImage: "exclamationmark.triangle")
                    .errorText()
            }
            if !form.secretsMissing.isEmpty {
                Label {
                    Text("Some secrets of this connection are missing from the Keychain; enter them again.")
                } icon: {
                    Image(systemName: "key").foregroundStyle(.orange)
                }
                .font(.callout)
            }
        }
    }
}

private struct SectionView: View {
    let form: ConnectionForm
    let group: ConnectionForm.Group

    var body: some View {
        if group.collapsible {
            DisclosureGroup(isExpanded: open) {
                card
                    .padding(.top, 6)
            } label: {
                title
            }
        } else {
            VStack(alignment: .leading, spacing: 6) {
                title
                card
            }
        }
    }

    private var title: some View {
        Text(group.title.map(BackendTexts.providerText) ?? "")
            .font(.groupHeader)
    }

    private var card: some View {
        GroupedRows {
            ForEach(Array(group.fields.enumerated()), id: \.element.id) { i, f in
                if i > 0 { Divider() }
                SchemaField(form: form, field: f)
            }
        }
    }

    private var open: Binding<Bool> {
        Binding {
            form.openSections.contains(group.id)
        } set: { on in
            if on {
                form.openSections.insert(group.id)
            } else {
                form.openSections.remove(group.id)
            }
        }
    }
}

private func problemText(_ p: FieldProblem?) -> String? {
    p.map { BackendTexts.detail($0.reason, $0.params) ?? $0.reason }
}

/// An input of the provider's form, by the type of its field.
private struct SchemaField: View {
    let form: ConnectionForm
    let field: FormField

    var body: some View {
        let label = BackendTexts.providerText(field.label)
        switch field.type {
        case .bool:
            FormRow(
                label, problem: problemText(form.problem(field)),
                hint: form.value(field.id)?.bool == true ? field.warning.map(BackendTexts.providerText) : nil
            ) {
                Toggle(label, isOn: boolBinding)
                    .labelsHidden()
                    .toggleStyle(.switch)
                    .controlSize(.small)
            }
        case .choice where field.editable != true:
            FormRow(label, problem: problemText(form.problem(field))) {
                Picker(label, selection: stringBinding) {
                    if !(field.choices ?? []).contains(where: { $0.id == form.string(field.id) }) {
                        Text(form.string(field.id)).tag(form.string(field.id))
                    }
                    ForEach(field.choices ?? [], id: \.id) { c in
                        Text(BackendTexts.providerText(c.label)).tag(c.id)
                    }
                }
                .labelsHidden()
                .fixedSize()
            }
        case .pem:
            pem(label)
        case .pin:
            FormRow(label, problem: problemText(form.problem(field))) {
                HStack {
                    if let fp = form.shown(field)?["fingerprint"]?.string {
                        Text(fp)
                            .font(.noteMono)
                            .textSelection(.enabled)
                            .lineLimit(1)
                            .truncationMode(.middle)
                        if let clear = field.clear {
                            Button(BackendTexts.providerText(clear)) { form.setValue(field.id, nil) }
                                .controlSize(.small)
                        }
                    } else {
                        Text("Not trusted yet: test the connection")
                            .foregroundStyle(.secondary)
                    }
                }
            }
        case .signIn:
            SignInField(form: form, field: field)
        default:
            // A derived value and its button take one line, as in the design: a
            // narrower label leaves them the room.
            FormRow(
                label, problem: problemText(form.problem(field)),
                hint: form.isDerived(field) ? field.derived.map { BackendTexts.providerText($0.hint) } : nil,
                labelWidth: form.isDerived(field) ? 90 : 150
            ) {
                HStack(spacing: 6) {
                    textInput
                        .invalid(form.problem(field) != nil && !form.isDerived(field))
                    if form.isDerived(field), let d = field.derived {
                        Button(BackendTexts.providerText(d.edit)) { form.takeOver(field.id) }
                            .controlSize(.small)
                    }
                    if field.type == .path {
                        Button("Choose…") {
                            if let url = Panels.chooseFolder() {
                                form.setValue(field.id, .string(url.path))
                            }
                        }
                        .controlSize(.small)
                    }
                    if field.isSecret {
                        secretActions
                    }
                }
            }
        }
    }

    @ViewBuilder
    private var textInput: some View {
        let prompt = Text(placeholder)
        let font: Font = field.monospace == true || form.isDerived(field) ? .system(size: 12, design: .monospaced) : .body
        Group {
            if form.isDerived(field) {
                Text(form.shown(field)?.string ?? "")
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(form.shown(field)?.string ?? "")
            } else if field.type == .password {
                SecureField(placeholder, text: stringBinding, prompt: prompt)
                    .disabled(form.files[field.id] != nil)
            } else if field.type == .number {
                TextField(placeholder, text: numberBinding, prompt: prompt)
            } else if field.type == .choice {
                // An editable choice: any value typed in, or one of the choices.
                HStack(spacing: 2) {
                    TextField(placeholder, text: stringBinding, prompt: prompt)
                    Menu {
                        ForEach(field.choices ?? [], id: \.id) { c in
                            Button(BackendTexts.providerText(c.label)) { form.setValue(field.id, .string(c.id)) }
                        }
                    } label: {
                        EmptyView()
                    }
                    .menuStyle(.borderlessButton)
                    .fixedSize()
                    .accessibilityLabel("Select Region")
                }
            } else {
                TextField(placeholder, text: stringBinding, prompt: prompt)
            }
        }
        .font(font)
        .labelsHidden()
        .multilineTextAlignment(.trailing)
        .textFieldStyle(.roundedBorder)
        .frame(width: form.isDerived(field) ? nil : 300, alignment: .trailing)
    }

    private func pem(_ label: String) -> some View {
        FormRow(label, problem: problemText(form.problem(field)), vertical: true) {
            VStack(alignment: .leading, spacing: 6) {
                if let path = form.files[field.id] {
                    Label(path, systemImage: "doc")
                        .font(.callout)
                        .lineLimit(1)
                        .truncationMode(.middle)
                } else {
                    TextEditor(text: stringBinding)
                        .font(.noteMono)
                        .frame(height: 72)
                        .scrollContentBackground(.hidden)
                        .padding(4)
                        .background(.quaternary.opacity(0.5), in: .rect(cornerRadius: 6))
                        .overlay(alignment: .topLeading) {
                            if form.string(field.id).isEmpty {
                                Text(placeholder)
                                    .font(.noteMono)
                                    .foregroundStyle(.tertiary)
                                    .padding(8)
                                    .allowsHitTesting(false)
                            }
                        }
                }
                HStack {
                    if field.isSecret {
                        secretActions
                    } else {
                        Button("From File…") { pickFileIntoValue() }
                            .controlSize(.small)
                    }
                }
            }
        }
    }

    @ViewBuilder
    private var secretActions: some View {
        if let from = field.fromFile {
            if form.files[field.id] != nil {
                Button("Type In") { form.setFile(field.id, path: nil) }
                    .controlSize(.small)
            } else {
                Button(BackendTexts.providerText(from)) {
                    if let url = Panels.chooseFile() {
                        form.setFile(field.id, path: url.path)
                    }
                }
                .controlSize(.small)
            }
        }
        if let clear = field.clear, form.editing, form.isStored(field.id) {
            Toggle(
                BackendTexts.providerText(clear),
                isOn: Binding {
                    form.clears.contains(field.id)
                } set: {
                    form.setClear(field.id, $0)
                }
            )
            .toggleStyle(.checkbox)
            .controlSize(.small)
        }
    }

    /// A PEM that is not secret goes into the form as text (the backend never
    /// reads it from a file).
    private func pickFileIntoValue() {
        guard let url = Panels.chooseFile(), let data = try? Data(contentsOf: url),
            data.count <= 64 << 10, let text = String(data: data, encoding: .utf8)
        else { return }
        form.setValue(field.id, .string(text))
    }

    private var placeholder: String {
        if field.isSecret, form.editing, form.isStored(field.id), form.files[field.id] == nil {
            return String(localized: "Stored — leave empty to keep")
        }
        return field.placeholderText.map(BackendTexts.providerText) ?? field.placeholder ?? ""
    }

    private var stringBinding: Binding<String> {
        Binding {
            form.string(field.id)
        } set: {
            form.setValue(field.id, .string($0))
        }
    }

    private var boolBinding: Binding<Bool> {
        Binding {
            form.value(field.id)?.bool ?? false
        } set: {
            form.setValue(field.id, .bool($0))
        }
    }

    /// A whole number; empty is the backend's default (not sent).
    private var numberBinding: Binding<String> {
        Binding {
            form.value(field.id)?.int.map(String.init) ?? ""
        } set: { text in
            let t = text.trimmingCharacters(in: .whitespaces)
            if t.isEmpty {
                form.setValue(field.id, nil)
            } else if let n = Int(t) {
                form.setValue(field.id, .number(Double(n)))
            }
        }
    }
}

private struct SignInField: View {
    @Environment(\.openURL) private var openURL
    let form: ConnectionForm
    let field: FormField
    @State private var code = ""

    var body: some View {
        let label = BackendTexts.providerText(field.label)
        FormRow(label, problem: problemText(form.signInFlow == nil ? form.problem(field) : nil)) {
            VStack(alignment: .trailing, spacing: 6) {
                HStack {
                    if let account = form.shown(field)?.string, !account.isEmpty {
                        Text(account)
                            .textSelection(.enabled)
                    }
                    if form.signInFlow == nil {
                        Button(field.action.map(BackendTexts.providerText) ?? String(localized: "Sign In…")) {
                            Task { await form.startSignIn { openURL($0) } }
                        }
                        .controlSize(.small)
                    }
                }
                if let flow = form.signInFlow {
                    HStack(spacing: 6) {
                        ProgressView().controlSize(.small)
                        Text("Waiting for the browser…")
                            .foregroundStyle(.secondary)
                        if let url = URL(string: flow.url) {
                            Link("Open Again", destination: url)
                        }
                        Button("Cancel") { Task { await form.cancelSignIn() } }
                            .controlSize(.small)
                    }
                    HStack(spacing: 6) {
                        TextField(
                            "Code", text: $code,
                            prompt: Text(
                                flow.modes.contains("code")
                                    ? "Code from the page" : "Address the browser could not open")
                        )
                        .textFieldStyle(.roundedBorder)
                        Button("Continue") { Task { await form.completeSignIn(code: code) } }
                            .disabled(code.isEmpty)
                            .controlSize(.small)
                    }
                }
                if let e = form.signInError {
                    Text(BackendTexts.errorText(e))
                        .errorText()
                }
                if form.accountChanged {
                    Text("Signed in with another account: this connection will reach other storage.")
                        .font(.note)
                        .foregroundStyle(Tone.warning.ink)
                }
            }
        }
    }
}

// MARK: Warnings and the test

private struct WarningsView: View {
    @Bindable var form: ConnectionForm

    var body: some View {
        if !form.warnings.isEmpty {
            Banner(.warning, showsIcon: false) {
                ForEach(form.warnings, id: \.self) { w in
                    Label {
                        Text(BackendTexts.connectionWarning(w.code))
                    } icon: {
                        Image(systemName: "exclamationmark.triangle").foregroundStyle(.orange)
                    }
                    .fixedSize(horizontal: false, vertical: true)
                }
                if !form.ackCodes.isEmpty {
                    Toggle("I understand: save the connection like this", isOn: $form.acknowledged)
                        .toggleStyle(.checkbox)
                        .foregroundStyle(.primary)
                }
            }
        }
    }
}

private struct TestResultView: View {
    let form: ConnectionForm

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            switch form.test {
            case .passed(let r):
                banner(ok: true, title: String(localized: "Connection works."), text: summary(r))
            case .failed(let e):
                banner(ok: false, title: String(localized: "Could not connect."), text: BackendTexts.errorText(e))
            case .running:
                Label("Checking…", systemImage: "hourglass")
                    .foregroundStyle(.secondary)
            case .idle:
                EmptyView()
            }
            FeatureList(features: form.features, probed: isPassed, provider: form.descriptor)
        }
    }

    private var isPassed: Bool {
        if case .passed = form.test { return true }
        return false
    }

    private func banner(ok: Bool, title: String, text: String) -> some View {
        Banner(ok ? .success : .danger, systemImage: ok ? nil : "nosign") {
            Text(title).bold() + Text(" ") + Text(text)
        }
    }

    private func summary(_ r: TestResult) -> String {
        var parts: [String] = []
        if let n = r.bucketCount {
            parts.append(
                String(
                    AttributedString(
                        localized:
                            "^[\(n) bucket](inflect: true) visible · response in \(r.latencyMs) ms"
                    ).characters))
        } else {
            parts.append(String(localized: "Response in \(r.latencyMs) ms"))
        }
        for w in r.warnings ?? [] {
            parts.append(BackendTexts.connectionWarning(w))
        }
        return parts.joined(separator: " · ")
    }
}

/// What the provider supports: by its matrix, or as the test found it.
private struct FeatureList: View {
    let features: [Feature]
    let probed: Bool
    let provider: ProviderDescriptor?

    var body: some View {
        if !features.isEmpty {
            DisclosureGroup {
                VStack(alignment: .leading, spacing: 2) {
                    ForEach(features, id: \.id) { f in
                        HStack(alignment: .firstTextBaseline, spacing: 8) {
                            Image(systemName: icon(f.status))
                                .foregroundStyle(color(f.status))
                                .accessibilityHidden(true)
                            Text(BackendTexts.featureName(f.id))
                            Spacer(minLength: 8)
                            Text(statusLine(f))
                                .foregroundStyle(.secondary)
                                .multilineTextAlignment(.trailing)
                        }
                        .font(.callout)
                        .padding(.vertical, 3)
                    }
                }
                .padding(.top, 6)
            } label: {
                Text(
                    probed
                        ? "What this server supports (checked against it)"
                        : "What \(provider.map { BackendTexts.providerText($0.name) } ?? "") supports by its documentation"
                )
                .font(.groupHeader)
            }
        }
    }

    private func statusLine(_ f: Feature) -> String {
        let status = BackendTexts.statusText(f.status.rawValue)
        guard let r = BackendTexts.reason(f.reason, f.params) else { return status }
        return status + ": " + r
    }

    private func icon(_ s: Feature.Status) -> String {
        switch s {
        case .supported: "checkmark.circle"
        case .partial, .disabled: "exclamationmark.circle"
        case .unsupported: "nosign"
        case .unknown: "questionmark.circle"
        }
    }

    private func color(_ s: Feature.Status) -> Color {
        switch s {
        case .supported: .green
        case .partial, .disabled: .orange
        case .unsupported, .unknown: .secondary
        }
    }
}

@MainActor
enum Panels {
    static func chooseFolder(prompt: String? = nil) -> URL? {
        let p = NSOpenPanel()
        p.canChooseDirectories = true
        p.canChooseFiles = false
        p.canCreateDirectories = true
        p.allowsMultipleSelection = false
        if let prompt {
            p.prompt = prompt
        }
        return p.runModal() == .OK ? p.url : nil
    }

    /// Files and folders to upload.
    static func chooseForUpload() -> [URL] {
        let p = NSOpenPanel()
        p.canChooseDirectories = true
        p.canChooseFiles = true
        p.allowsMultipleSelection = true
        p.prompt = String(localized: "Upload")
        return p.runModal() == .OK ? p.urls : []
    }

    /// Where to save a CSV file; the panel asks before replacing one.
    static func chooseSaveFile(suggestedName: String) -> URL? {
        let p = NSSavePanel()
        p.allowedContentTypes = [.commaSeparatedText]
        p.canCreateDirectories = true
        p.nameFieldStringValue = suggestedName
        return p.runModal() == .OK ? p.url : nil
    }

    static func chooseFile() -> URL? {
        let p = NSOpenPanel()
        p.canChooseDirectories = false
        p.canChooseFiles = true
        p.allowsMultipleSelection = false
        return p.runModal() == .OK ? p.url : nil
    }
}

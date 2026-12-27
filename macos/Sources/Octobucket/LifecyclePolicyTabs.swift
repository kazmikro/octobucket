import AppKit
import OctoKit
import OctoRPC
import SwiftUI

// MARK: Lifecycle

/// The bucket's lifecycle rules, edited here and saved together over the
/// revision read: rules left out are removed on the server, so every rule
/// read goes back, the rules of an emptying (`managed`) included.
struct LifecycleTab: View {
    @Environment(AppModel.self) private var model
    let connectionId: String
    let bucket: String

    @State private var lifecycle: Lifecycle?
    @State private var rules: [LifecycleRule] = []
    @State private var dirty = false
    @State private var editing: RuleTarget?
    @State private var changedElsewhere = false
    @State private var warnings: [String] = []
    @State private var error: RPCError?

    struct RuleTarget: Identifiable {
        let id = UUID()
        var index: Int?
        var rule: LifecycleRule
    }

    /// `opensNewRule` starts with the editor of a new rule open (snapshots).
    init(connectionId: String, bucket: String, opensNewRule: Bool = false) {
        self.connectionId = connectionId
        self.bucket = bucket
        _editing = State(initialValue: opensNewRule ? RuleTarget(index: nil, rule: LifecycleRule()) : nil)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            if let since = lifecycle?.emptySince, !dirty {
                Banner(.warning, systemImage: "clock") {
                    HStack {
                        Text(
                            "The bucket is being emptied by lifecycle rules since \(since) (expected empty by \(lifecycle?.emptyExpected ?? "")). Writes into it are refused."
                        )
                        Spacer()
                        Button("Stop Emptying") { Task { await cancelEmptying() } }
                            .foregroundStyle(.primary)
                            .controlSize(.small)
                    }
                }
            }
            List {
                ForEach(Array(rules.enumerated()), id: \.offset) { i, r in
                    RuleRow(
                        rule: r,
                        toggle: { on in
                            rules[i].enabled = on
                            dirty = true
                        }
                    )
                    .contextMenu {
                        Button("Edit…") { editing = RuleTarget(index: i, rule: r) }
                            .disabled(r.managed != nil)
                        Button("Remove", role: .destructive) {
                            rules.remove(at: i)
                            dirty = true
                        }
                        .disabled(r.managed != nil)
                    }
                    .onTapGesture(count: 2) {
                        if r.managed == nil { editing = RuleTarget(index: i, rule: r) }
                    }
                }
            }
            .listStyle(.bordered)
            .overlay {
                if lifecycle != nil && rules.isEmpty {
                    ContentUnavailableView(
                        "No Rules", systemImage: "calendar",
                        description: Text("Rules delete objects, old versions and unfinished uploads after a number of days."))
                }
            }
            ForEach(warnings, id: \.self) { w in
                Label(BackendTexts.detail(w) ?? w, systemImage: "exclamationmark.triangle").font(.callout).foregroundStyle(Tone.warning.ink)
            }
            TabError(error: error)
            HStack {
                Button("Add Rule…") { editing = RuleTarget(index: nil, rule: LifecycleRule()) }
                Spacer()
                if dirty {
                    Button("Revert") { Task { await load() } }
                }
                // Prominent, not a default action: the other tabs are alive too.
                Button("Save") { Task { await save() } }
                    .buttonStyle(.borderedProminent)
                    .disabled(!dirty || lifecycle == nil)
            }
            .controlSize(.large)
        }
        .padding(16)
        .task { await load() }
        .sheet(item: $editing) { t in
            RuleEditor(connectionId: connectionId, bucket: bucket, rule: t.rule, isNew: t.index == nil) { r in
                if let i = t.index {
                    rules[i] = r
                } else {
                    rules.append(r)
                }
                dirty = true
            }
            .environment(model)
        }
        .alert("The Rules Changed Elsewhere", isPresented: $changedElsewhere) {
            Button("Load Them") { Task { await load() } }
            Button("Keep Editing", role: .cancel) {}
                .keyboardShortcut(.defaultAction)
        } message: {
            Text(
                "Someone changed this bucket's lifecycle rules since they were read. Nothing was saved. Load them again and redo your change."
            )
        }
    }

    private func load() async {
        do {
            let l = try await model.api.bucketGetLifecycle(connectionId: connectionId, bucket: bucket)
            lifecycle = l
            rules = l.rules
            dirty = false
            error = nil
        } catch {
            self.error = error as? RPCError
        }
    }

    private func save() async {
        guard let l = lifecycle else { return }
        do {
            let r = try await model.api.bucketPutLifecycle(
                connectionId: connectionId, bucket: bucket, revision: l.revision ?? "", rules: rules)
            warnings = r.warnings ?? []
            await load()
            await model.connections.reloadBucket(.init(connectionId: connectionId, bucket: bucket))
        } catch let e as RPCError where e.detail == "lifecycleChanged" {
            changedElsewhere = true
        } catch {
            self.error = error as? RPCError
        }
    }

    private func cancelEmptying() async {
        do {
            try await model.api.bucketCancelEmpty(connectionId: connectionId, bucket: bucket)
            await model.emptyingChanged(connectionId: connectionId, bucket: bucket)
            await load()
        } catch {
            self.error = error as? RPCError
        }
    }
}

private struct RuleRow: View {
    let rule: LifecycleRule
    let toggle: (Bool) -> Void

    var body: some View {
        HStack(alignment: .top) {
            Toggle(
                "",
                isOn: Binding {
                    rule.enabled
                } set: {
                    toggle($0)
                }
            )
            .labelsHidden()
            .toggleStyle(.checkbox)
            .disabled(rule.managed != nil)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text(rule.id).fontWeight(.semibold)
                    if rule.managed == "empty" {
                        StatusChip(String(localized: "Emptying"), tone: .warning)
                    }
                    if !(rule.extra ?? []).isEmpty {
                        Image(systemName: "info.circle")
                            .foregroundStyle(.secondary)
                            .help("Has settings not shown here (\((rule.extra ?? []).joined(separator: ", "))); they are kept.")
                    }
                }
                Text(rule.prefix.isEmpty ? String(localized: "Whole bucket") : String(localized: "Prefix \(rule.prefix)"))
                    .noteText()
                Text(actions).font(.body)
            }
        }
        .padding(.vertical, 3)
    }

    private var actions: String {
        var parts: [String] = []
        if let d = rule.expirationDays {
            parts.append(String(AttributedString(localized: "delete objects after ^[\(d) day](inflect: true)").characters))
        }
        if rule.expiredDeleteMarker == true { parts.append(String(localized: "remove orphaned delete markers")) }
        if let d = rule.noncurrentDays {
            parts.append(String(AttributedString(localized: "delete old versions after ^[\(d) day](inflect: true)").characters))
        }
        if let n = rule.noncurrentNewerVersions { parts.append(String(localized: "keep \(n) newer versions")) }
        if let d = rule.abortIncompleteDays {
            parts.append(String(AttributedString(localized: "abort unfinished uploads after ^[\(d) day](inflect: true)").characters))
        }
        return parts.joined(separator: " · ")
    }
}

/// One rule, judged by `bucket.checkLifecycleRule` as it is edited.
private struct RuleEditor: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let connectionId: String
    let bucket: String
    @State var rule: LifecycleRule
    let isNew: Bool
    let done: (LifecycleRule) -> Void
    @State private var tagsText = ""
    @State private var check: RuleCheck?

    var body: some View {
        SheetScaffold(isNew ? String(localized: "New Rule") : String(localized: "Edit Rule"), width: isNew ? 400 : 480) {
            Form {
                LabeledContent("Rule ID") {
                    TextField("Rule ID", text: $rule.id)
                        .labelsHidden()
                        .frame(width: 210)
                        .disabled(!(rule.extra ?? []).isEmpty)
                }
                Toggle("Enabled", isOn: $rule.enabled)
                LabeledContent("Prefix") {
                    TextField("Prefix", text: $rule.prefix, prompt: Text("Whole bucket"))
                        .labelsHidden()
                        .font(.callout.monospaced())
                        .frame(width: 210)
                }
                VStack(alignment: .leading) {
                    Text("Tags (key=value, a line each)").font(.note)
                    TextEditor(text: $tagsText).font(.callout.monospaced()).frame(height: 40)
                }
                days("Delete objects after (days)", $rule.expirationDays)
                Toggle(
                    "Remove orphaned delete markers",
                    isOn: Binding {
                        rule.expiredDeleteMarker ?? false
                    } set: {
                        rule.expiredDeleteMarker = $0 ? true : nil
                    })
                days("Delete old versions after (days)", $rule.noncurrentDays)
                days("Keep newer old versions", $rule.noncurrentNewerVersions)
                days("Abort unfinished uploads after (days)", $rule.abortIncompleteDays)
            }
            .formStyle(.grouped)
            .frame(height: 360)
            if let r = check?.reason {
                Text(BackendTexts.detail(r, check?.params) ?? r).errorText()
            }
            if !(rule.extra ?? []).isEmpty {
                Text("This rule has settings not shown here; they are kept as they are.").noteText()
            }
        } buttons: {
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
            Button("OK") {
                var r = rule
                if let t = check?.tags {
                    r.tags = t.isEmpty ? nil : t
                }
                done(r)
                dismiss()
            }
            .keyboardShortcut(.defaultAction)
            .disabled(check == nil || check?.reason != nil)
        }
        .onAppear {
            tagsText = (rule.tags ?? [:]).sorted { $0.key < $1.key }.map { "\($0.key)=\($0.value)" }.joined(separator: "\n")
        }
        .task(id: "\(rule.hashValue)|\(tagsText)") {
            check = nil
            try? await Task.sleep(for: .milliseconds(200))
            guard !Task.isCancelled else { return }
            check = try? await model.api.bucketCheckLifecycleRule(
                connectionId: connectionId, bucket: bucket, rule: rule, tagsText: tagsText)
        }
    }

    private func days(_ label: LocalizedStringKey, _ value: Binding<Int?>) -> some View {
        LabeledContent(label) {
            TextField(
                label,
                text: Binding {
                    value.wrappedValue.map(String.init) ?? ""
                } set: { t in
                    value.wrappedValue = Int(t.trimmingCharacters(in: .whitespaces))
                }, prompt: Text("—")
            )
            .labelsHidden()
            .multilineTextAlignment(.trailing)
            .frame(width: 70)
        }
    }
}

// MARK: Policy

/// The bucket policy in a code editor, judged by `bucket.checkPolicy` as it
/// is typed; risks are saved only confirmed, for this very text.
struct PolicyTab: View {
    @Environment(AppModel.self) private var model
    let connectionId: String
    let bucket: String
    let delaySeconds: Int
    /// Access for keys (profile keyGrants): its params, nil where the
    /// provider's policies name no keys; and the note of a partial status.
    var keyGrants: KeyGrantParams?
    var keyGrantsNote: String?

    @State private var stored: BucketPolicy?
    @State private var grants: [KeyGrant] = []
    @State private var addingGrant = false
    @State private var text = ""
    @State private var templates: [PolicyTemplate] = []
    @State private var check: PolicyCheck?
    @State private var riskConfirmed = false
    @State private var typedName = ""
    @State private var goToLine: Int?
    @State private var changedElsewhere = false
    @State private var confirmDelete = false
    @State private var saved: String?
    @State private var error: RPCError?

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Menu("Templates") {
                    ForEach(templates) { t in
                        Button(BackendTexts.policyTemplateName(t.id) ?? t.id) { text = t.policy }
                    }
                }
                .fixedSize()
                .disabled(templates.isEmpty)
                Spacer()
                if let s = saved { Text(s).font(.callout).foregroundStyle(Tone.success.ink) }
            }
            CodeEditor(text: $text, goToLine: $goToLine, errorLine: check?.reason == nil ? nil : check?.params?["line"]?.int)
                .frame(minHeight: 250)
                .overlay { RoundedRectangle(cornerRadius: 6).strokeBorder(.separator) }
            problems
            if let keyGrants {
                keyGrantsSection(keyGrants)
            }
            TabError(error: error)
            HStack {
                Button("Delete Policy…", role: .destructive) { confirmDelete = true }
                    .dangerSecondary()
                    .disabled(stored?.policy.isEmpty ?? true)
                Spacer()
                Button("Revert") { text = stored?.policy ?? "" }
                    .disabled(text == stored?.policy)
                Button("Save") { Task { await save() } }
                    .disabled(!canSave)
            }
            .controlSize(.large)
        }
        .padding(16)
        .task { await load() }
        .task(id: text) {
            riskConfirmed = false
            typedName = ""
            saved = nil
            check = nil
            guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
                check = nil
                grants = []
                return
            }
            try? await Task.sleep(for: .milliseconds(300))
            guard !Task.isCancelled else { return }
            check = try? await model.api.bucketCheckPolicy(connectionId: connectionId, bucket: bucket, policy: text)
            if keyGrants != nil {
                grants = (try? await model.api.bucketKeyGrants(connectionId: connectionId, bucket: bucket, policy: text)) ?? []
            }
        }
        .sheet(isPresented: $addingGrant) {
            if let keyGrants {
                KeyGrantSheet(connectionId: connectionId, bucket: bucket, params: keyGrants, policy: text) { text = $0 }
            }
        }
        .alert("Delete the Bucket Policy?", isPresented: $confirmDelete) {
            Button("Delete", role: .destructive) { Task { await delete() } }
            Button("Cancel", role: .cancel) {}
                .keyboardShortcut(.defaultAction)
        } message: {
            Text("Everything the policy allowed or refused goes with it, its restrictions too.")
        }
        .alert("The Policy Changed Elsewhere", isPresented: $changedElsewhere) {
            Button("Load It") { Task { await load() } }
            Button("Keep Editing", role: .cancel) {}
                .keyboardShortcut(.defaultAction)
        } message: {
            Text("Someone changed this bucket's policy since it was read. Nothing was saved.")
        }
    }

    /// The keys the text gives access, with a way to take each out, and to
    /// add one; the text changes, the server only on saving.
    private func keyGrantsSection(_ params: KeyGrantParams) -> some View {
        GroupBox {
            VStack(alignment: .leading, spacing: 6) {
                if let keyGrantsNote {
                    Text(keyGrantsNote).noteText()
                }
                if grants.isEmpty {
                    Text("No key is given access by this policy.").noteText()
                }
                ForEach(grants) { g in
                    HStack {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(keyText(g, params)).font(.callout.monospaced()).textSelection(.enabled)
                            Text(BackendTexts.keyGrantLevelName(g.level) ?? g.level).noteText()
                        }
                        Spacer()
                        Button("Revoke") { Task { await revoke(g) } }
                            .help("Take this key's access out of the policy")
                    }
                }
                Button("Give a Key Access…") { addingGrant = true }
                    .disabled(stored == nil || (check?.reason != nil && !text.isEmpty))
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        } label: {
            Text("Access for Keys")
        }
    }

    private func keyText(_ g: KeyGrant, _ params: KeyGrantParams) -> String {
        params.fields.map { "\(BackendTexts.providerText($0.label)): \(g.values[$0.id] ?? "")" }
            .joined(separator: "  ·  ")
    }

    private func revoke(_ g: KeyGrant) async {
        do {
            text = try await model.api.bucketRemoveKeyGrant(
                connectionId: connectionId, bucket: bucket, policy: text, principal: g.principal)
        } catch {
            self.error = error as? RPCError
        }
    }

    @ViewBuilder
    private var problems: some View {
        if let c = check, let r = c.reason {
            HStack {
                Text(BackendTexts.detail(r, c.params) ?? r).foregroundStyle(Palette.dangerText)
                if let line = c.params?["line"]?.int {
                    Button("Go to Line \(line)") { goToLine = line }.controlSize(.small)
                }
            }
            .font(.callout)
        } else if let risks = check?.risks, !risks.isEmpty {
            Banner(.warning, showsIcon: false) {
                ForEach(risks, id: \.self) { r in
                    Label(BackendTexts.detail(r.code, r.params) ?? r.code, systemImage: "exclamationmark.shield")
                        .fixedSize(horizontal: false, vertical: true)
                }
                if check?.confirmByName == true {
                    HStack {
                        Text("Type the bucket's name to confirm:")
                        TextField(bucket, text: $typedName).textFieldStyle(.roundedBorder).frame(width: 200)
                            .foregroundStyle(.primary)
                    }
                } else {
                    Toggle("I understand these risks: save the policy like this", isOn: $riskConfirmed)
                        .foregroundStyle(.primary)
                }
            }
        }
        if delaySeconds > 0 {
            Text("The storage takes up to \(delaySeconds) s to apply a saved policy.").noteText()
        }
    }

    private var canSave: Bool {
        guard let c = check, c.reason == nil, text != stored?.policy else { return false }
        guard !(c.risks ?? []).isEmpty else { return true }
        return c.confirmByName == true ? typedName == bucket : riskConfirmed
    }

    private func load() async {
        do {
            stored = try await model.api.bucketGetPolicy(connectionId: connectionId, bucket: bucket)
            text = stored?.policy ?? ""
            templates = (try? await model.api.bucketPolicyTemplates(connectionId: connectionId, bucket: bucket)) ?? []
            error = nil
        } catch {
            self.error = error as? RPCError
        }
    }

    private func save() async {
        guard let s = stored else { return }
        do {
            let risky = !(check?.risks ?? []).isEmpty
            let rev = try await model.api.bucketPutPolicy(
                connectionId: connectionId, bucket: bucket, revision: s.revision, policy: text,
                confirmRisks: risky ? check?.confirmation : nil)
            if rev.isEmpty {
                await load()
            } else {
                stored = BucketPolicy(policy: text, revision: rev)
            }
            saved = String(localized: "Saved")
        } catch let e as RPCError where e.detail == "policyChanged" {
            changedElsewhere = true
        } catch {
            self.error = error as? RPCError
        }
    }

    private func delete() async {
        guard let s = stored else { return }
        do {
            _ = try await model.api.bucketDeletePolicy(connectionId: connectionId, bucket: bucket, revision: s.revision)
            await load()
        } catch let e as RPCError where e.detail == "policyChanged" {
            changedElsewhere = true
        } catch {
            self.error = error as? RPCError
        }
    }
}

/// A plain-text code editor: monospaced, with the substitutions macOS makes
/// in text (smart quotes and dashes would break JSON) turned off.
struct CodeEditor: NSViewRepresentable {
    @Binding var text: String
    @Binding var goToLine: Int?
    /// The line the backend's check names: shown with a tint, not selected.
    var errorLine: Int?

    func makeNSView(context: Context) -> NSScrollView {
        let scroll = NSTextView.scrollableTextView()
        guard let tv = scroll.documentView as? NSTextView else { return scroll }
        tv.font = .monospacedSystemFont(ofSize: 12, weight: .regular)
        tv.isRichText = false
        tv.allowsUndo = true
        tv.isAutomaticQuoteSubstitutionEnabled = false
        tv.isAutomaticDashSubstitutionEnabled = false
        tv.isAutomaticTextReplacementEnabled = false
        tv.isAutomaticSpellingCorrectionEnabled = false
        tv.isContinuousSpellCheckingEnabled = false
        tv.isGrammarCheckingEnabled = false
        tv.textContainerInset = NSSize(width: 10, height: 8)
        let style = NSMutableParagraphStyle()
        style.lineHeightMultiple = 1.5
        tv.defaultParagraphStyle = style
        tv.typingAttributes[.paragraphStyle] = style
        tv.delegate = context.coordinator
        tv.string = text
        return scroll
    }

    func updateNSView(_ scroll: NSScrollView, context: Context) {
        guard let tv = scroll.documentView as? NSTextView else { return }
        if tv.string != text {
            tv.string = text
        }
        highlight(errorLine, in: tv)
        if let line = goToLine {
            select(line, in: tv)
            DispatchQueue.main.async { goToLine = nil }
        }
    }

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    private func lineRange(_ line: Int, in tv: NSTextView) -> NSRange {
        let ns = tv.string as NSString
        var start = 0
        for _ in 1..<max(line, 1) {
            let r = ns.lineRange(for: NSRange(location: start, length: 0))
            start = NSMaxRange(r)
            if start >= ns.length { break }
        }
        return ns.lineRange(for: NSRange(location: min(start, ns.length), length: 0))
    }

    private func highlight(_ line: Int?, in tv: NSTextView) {
        guard let lm = tv.layoutManager else { return }
        let all = NSRange(location: 0, length: (tv.string as NSString).length)
        lm.removeTemporaryAttribute(.backgroundColor, forCharacterRange: all)
        guard let line, all.length > 0 else { return }
        lm.addTemporaryAttribute(
            .backgroundColor, value: NSColor(Color.accentColor.opacity(0.18)),
            forCharacterRange: lineRange(line, in: tv))
    }

    private func select(_ line: Int, in tv: NSTextView) {
        let range = lineRange(line, in: tv)
        tv.setSelectedRange(range)
        tv.scrollRangeToVisible(range)
        tv.window?.makeFirstResponder(tv)
    }

    @MainActor
    final class Coordinator: NSObject, NSTextViewDelegate {
        var parent: CodeEditor

        init(_ parent: CodeEditor) {
            self.parent = parent
        }

        func textDidChange(_ notification: Notification) {
            guard let tv = notification.object as? NSTextView else { return }
            parent.text = tv.string
        }
    }
}

import Foundation
import Observation
import OctoRPC

/// The connection form of any kind and provider, built from the provider's
/// descriptor (docs/rpc.md, Providers and connections), like the Qt
/// SchemaSettings: what is derived, required or wrong comes from
/// `provider.resolve`, which runs again after every change; the form knows no
/// kind and no provider.
@MainActor
@Observable
public final class ConnectionForm {
    public enum TestState: Sendable {
        case idle
        case running
        case passed(TestResult)
        case failed(RPCError)
    }

    /// A sign-in waiting for the browser or for a code the service showed.
    public struct SignInFlow: Sendable {
        public var id: String
        public var url: String
        public var modes: [String]
    }

    /// Fields before the first section, then each section with its fields.
    public struct Group: Identifiable, Sendable {
        public var id: String
        public var title: TextRef?
        public var collapsible: Bool
        public var fields: [FormField]
    }

    /// The edited connection, nil for a new one.
    public let connectionId: String?
    public var editing: Bool { connectionId != nil }

    public private(set) var providers: [ProviderDescriptor] = []
    public private(set) var descriptor: ProviderDescriptor?
    public private(set) var loaded = false
    public private(set) var loadError: RPCError?

    public var name = "" {
        didSet {
            if name != oldValue {
                nameTouched = true
                changed()
            }
        }
    }
    @ObservationIgnored private var nameTouched = false
    /// Field id → value as edited: a string, bool, number, or a pin object;
    /// absent for an empty number (the backend's default).
    public private(set) var values: [String: JSONValue] = [:]
    /// Derived fields the user typed a value of their own in; the others send
    /// "" and show the backend's value.
    public private(set) var manual: Set<String> = []
    /// Fields the user changed: their problems show even while empty.
    public private(set) var touched: Set<String> = []
    /// Stored secrets to remove, for fields the kind clears with "".
    public private(set) var clears: Set<String> = []
    /// Secrets taken from files (id → local path), for fields with `fromFile`.
    public private(set) var files: [String: String] = [:]
    public var openSections: Set<String> = []
    /// The secrets stored for the edited connection, and those the keyring lost.
    public private(set) var storedSecrets: [String] = []
    public private(set) var secretsMissing: [String] = []

    // provider.resolve
    public private(set) var resolved: JSONValue = .object([:])
    public private(set) var derivedFields: [String] = []
    public private(set) var fieldErrors: [FieldProblem] = []
    public private(set) var warnings: [ConnectionWarning] = []
    public private(set) var testable = false
    public private(set) var resolving = false
    public private(set) var resolveError: RPCError?
    public var acknowledged = false

    /// The features of the provider's profile; after a test, as checked
    /// against the server.
    public private(set) var features: [Feature] = []
    public private(set) var test: TestState = .idle
    public private(set) var saving = false
    public private(set) var saveError: RPCError?

    // Signing in
    public private(set) var signInId: String?
    public private(set) var signInFlow: SignInFlow?
    public private(set) var signInError: RPCError?
    public private(set) var accountChanged = false

    @ObservationIgnored private let api: Api
    @ObservationIgnored private var resolveSerial = 0
    @ObservationIgnored private var resolveTask: Task<Void, Never>?
    @ObservationIgnored private var signInWait: Task<Void, Never>?
    /// After filling in a saved connection, the next answer of
    /// provider.resolve says which derived fields hold the derived value.
    @ObservationIgnored private var adopting = false
    @ObservationIgnored private var lastFields: [FormField] = []
    @ObservationIgnored private var lastKind = ""
    /// The wait before provider.resolve after a change.
    @ObservationIgnored public var resolveDelay: Duration = .milliseconds(150)

    public init(api: Api, connectionId: String? = nil) {
        self.api = api
        self.connectionId = connectionId
    }

    // MARK: Loading

    public func load() async {
        do {
            providers = try await api.providerList()
            if let id = connectionId {
                let c = try await api.connectionGet(id: id)
                descriptor = providers.first { $0.id == c.provider }
                fill(c)
            } else if let first = providers.first {
                selectProvider(first.id)
            }
            loaded = true
        } catch {
            loadError = rpcError(error)
        }
    }

    public func selectProvider(_ id: String) {
        guard let d = providers.first(where: { $0.id == id }), d.id != descriptor?.id || !loaded else { return }
        descriptor = d
        test = .idle
        resolved = .object([:])
        reset()
        loadProfile()
        scheduleResolve()
    }

    // MARK: Values

    public var fields: [FormField] { descriptor?.form ?? [] }

    public var groups: [Group] {
        var out = [Group(id: "", title: nil, collapsible: false, fields: fields.filter { $0.section == nil })]
        for s in descriptor?.sections ?? [] {
            out.append(
                Group(
                    id: s.id, title: s.title, collapsible: s.collapsed ?? false,
                    fields: fields.filter { $0.section == s.id }))
        }
        return out.filter { !$0.fields.isEmpty }
    }

    /// The settings the draft sends: a derived field the user did not take
    /// over is sent as "".
    public var settings: JSONValue {
        var s = JSONValue.object([:])
        for f in fields where !f.isSecret {
            let v: JSONValue? = f.derived != nil && !manual.contains(f.id) ? .string("") : values[f.id]
            if let v {
                s.set(path: f.id, v)
            }
        }
        return s
    }

    public func value(_ id: String) -> JSONValue? { values[id] }

    public func string(_ id: String) -> String { values[id]?.string ?? "" }

    public func setValue(_ id: String, _ v: JSONValue?) {
        guard values[id] != v else { return }
        if let v, v != .string(""), files[id] != nil {
            files[id] = nil
        }
        values[id] = v
        touched.insert(id)
        changed()
    }

    /// Whether a derived field shows the backend's value.
    public func isDerived(_ f: FormField) -> Bool {
        f.derived != nil && !manual.contains(f.id)
    }

    /// The value a field shows: the backend's while derived, and for a field
    /// the backend fills in (a sign-in's account).
    public func shown(_ f: FormField) -> JSONValue? {
        if isDerived(f) || f.type == .signIn {
            return resolved.value(at: f.id)
        }
        return values[f.id]
    }

    /// The user takes over a derived field, starting from the derived value.
    public func takeOver(_ id: String) {
        values[id] = resolved.value(at: id) ?? .string("")
        manual.insert(id)
        touched.insert(id)
        changed()
    }

    public func setFile(_ id: String, path: String?) {
        files[id] = path
        if path != nil, values[id] != nil {
            values[id] = .string("")
        }
        touched.insert(id)
        changed()
    }

    public func setClear(_ id: String, _ on: Bool) {
        if on {
            clears.insert(id)
        } else {
            clears.remove(id)
        }
        changed()
    }

    public func isStored(_ id: String) -> Bool { storedSecrets.contains(id) }

    /// The problem of a field, once it shows: after the user changed it or
    /// while it holds a value.
    public func problem(_ f: FormField) -> FieldProblem? {
        guard let p = fieldErrors.first(where: { $0.field == f.id }) else { return nil }
        let holds = shown(f).map { $0 != .string("") && $0 != .null } ?? false
        return touched.contains(f.id) || holds || files[f.id] != nil ? p : nil
    }

    /// The problem of the connection's name, once the user typed one.
    public var nameProblem: FieldProblem? {
        nameTouched || !name.isEmpty ? fieldErrors.first { $0.field == Self.nameField } : nil
    }

    /// Problems of no field the form shows.
    public var otherProblems: [FieldProblem] {
        let ids = Set(fields.map(\.id)).union([Self.nameField])
        return fieldErrors.filter { !ids.contains($0.field) }
    }

    static let nameField = "name"

    /// The warnings that must be acknowledged before saving.
    public var ackCodes: [String] { warnings.filter { $0.needsAck == true }.map(\.code) }

    public var canTest: Bool {
        loaded && descriptor != nil && !resolving && testable && !isTesting
    }

    public var canSave: Bool {
        loaded && descriptor != nil && !saving && !resolving && resolveError == nil
            && fieldErrors.isEmpty && (ackCodes.isEmpty || acknowledged)
    }

    public var isTesting: Bool {
        if case .running = test { return true }
        return false
    }

    // MARK: Actions

    public func runTest() async {
        guard let draft = draft() else { return }
        test = .running
        do {
            let r = try await api.connectionTest(id: connectionId, draft: draft)
            test = .passed(r)
            features = r.profile.features
        } catch {
            test = .failed(rpcError(error))
            loadProfile()
        }
    }

    /// Trusts the identity an `untrusted` error of a test offered (its
    /// `params.pin` into the field it names) and tests again.
    public func trust(_ e: RPCError) async {
        guard let field = e.field, let pin = e.params?["pin"] else { return }
        values[field] = pin
        touched.insert(field)
        changed()
        resolveTask?.cancel()
        await resolve(serial: resolveSerial)
        await runTest()
    }

    /// Saves the connection; nil when it was refused (`saveError`).
    public func save() async -> Connection? {
        guard canSave, let draft = draft(withAcknowledged: true) else { return nil }
        saving = true
        saveError = nil
        defer { saving = false }
        do {
            if let id = connectionId {
                return try await api.connectionUpdate(id: id, draft)
            }
            return try await api.connectionCreate(draft)
        } catch {
            saveError = rpcError(error)
            return nil
        }
    }

    // MARK: Signing in

    /// The backend opens the sign-in; `openURL` takes the browser to it, and
    /// the wait ends with the account.
    public func startSignIn(openURL: @escaping @MainActor (URL) -> Void) async {
        await cancelSignIn()
        signInError = nil
        guard let descriptor else { return }
        do {
            let start = try await api.signinStart(
                Draft(name: "", provider: descriptor.id, settings: settings), connectionId: connectionId)
            signInFlow = SignInFlow(id: start.signInId, url: start.url, modes: start.modes ?? ["browser"])
            if let url = URL(string: start.url) {
                openURL(url)
            }
            let id = start.signInId
            signInWait = Task {
                do {
                    let r = try await api.signinWait(signInId: id)
                    finishSignIn(id, r)
                } catch {
                    finishSignIn(id, rpcError(error))
                }
            }
        } catch {
            signInError = rpcError(error)
        }
    }

    /// The code the service showed, or the address the browser could not open.
    public func completeSignIn(code: String) async {
        guard let id = signInFlow?.id else { return }
        do {
            finishSignIn(id, try await api.signinComplete(signInId: id, code: code))
        } catch {
            finishSignIn(id, rpcError(error))
        }
    }

    public func cancelSignIn() async {
        guard let flow = signInFlow else { return }
        signInFlow = nil
        signInWait?.cancel()
        signInWait = nil
        try? await api.signinCancel(signInId: flow.id)
    }

    /// Ends everything still running: a sign-in waiting, a pending resolve.
    public func close() async {
        resolveTask?.cancel()
        await cancelSignIn()
    }

    private func finishSignIn(_ id: String, _ r: SignInResult) {
        guard signInFlow?.id == id else { return }
        signInFlow = nil
        signInId = id
        accountChanged = r.accountChanged ?? false
        changed()
    }

    private func finishSignIn(_ id: String, _ e: RPCError) {
        guard signInFlow?.id == id, !e.isCanceled else { return }
        signInFlow = nil
        signInError = e
    }

    private func forgetSignIn() {
        if let flow = signInFlow {
            signInWait?.cancel()
            Task { [api] in try? await api.signinCancel(signInId: flow.id) }
        }
        signInFlow = nil
        signInId = nil
        signInError = nil
        accountChanged = false
    }

    // MARK: Internals

    func draft(withAcknowledged: Bool = false, placeholderSecrets: Bool = false) -> Draft? {
        guard let descriptor else { return nil }
        var secrets: [String: String] = [:]
        for f in fields where f.isSecret {
            if let v = values[f.id]?.string, !v.isEmpty {
                secrets[f.id] = placeholderSecrets ? "*" : v
            } else if !placeholderSecrets, f.clear != nil, editing, isStored(f.id), clears.contains(f.id),
                files[f.id] == nil
            {
                secrets[f.id] = ""
            }
        }
        let ack = withAcknowledged && acknowledged && !ackCodes.isEmpty ? ackCodes : nil
        return Draft(
            name: name.trimmingCharacters(in: .whitespaces), provider: descriptor.id, settings: settings,
            secrets: secrets.isEmpty ? nil : secrets, files: files.isEmpty ? nil : files,
            signIn: signInId, acknowledged: ack)
    }

    /// Something the test checks changed: the test is old, and so is what it
    /// said about the server.
    private func changed() {
        if case .running = test {
        } else if case .idle = test {
        } else {
            test = .idle
            loadProfile()
        }
        scheduleResolve()
    }

    private func scheduleResolve() {
        resolveSerial += 1
        let serial = resolveSerial
        resolving = true
        resolveTask?.cancel()
        resolveTask = Task {
            try? await Task.sleep(for: resolveDelay)
            guard !Task.isCancelled else { return }
            await resolve(serial: serial)
        }
    }

    private func resolve(serial: Int) async {
        // Secrets only for whether they are there: never their values.
        guard var draft = draft(placeholderSecrets: true) else {
            resolving = false
            return
        }
        draft.name = name
        do {
            let r = try await api.providerResolve(draft, connectionId: connectionId)
            guard serial == resolveSerial else { return }
            resolving = false
            resolveError = nil
            fieldErrors = r.fieldErrors
            testable = r.testable
            let newWarnings = r.warnings ?? []
            if newWarnings.map(\.code) != warnings.map(\.code) {
                acknowledged = false
            }
            warnings = newWarnings
            derivedFields = r.derived ?? []
            adopt(r.settings)
        } catch {
            guard serial == resolveSerial else { return }
            resolving = false
            testable = false
            resolveError = rpcError(error)
        }
    }

    private func adopt(_ settings: JSONValue) {
        resolved = settings
        if adopting {
            for f in fields where f.derived != nil && derivedFields.contains(f.id) {
                manual.remove(f.id)
            }
            adopting = false
        }
        // A value the backend fills in (a normalized path, a default) shows
        // where the user has not typed one.
        for f in fields where !f.isSecret && f.derived == nil && values[f.id] == nil {
            if let v = settings.value(at: f.id), v != .null {
                values[f.id] = v
            }
        }
    }

    private func loadProfile() {
        guard let id = descriptor?.id else { return }
        Task {
            guard let p = try? await api.providerProfile(provider: id), descriptor?.id == id else { return }
            if case .passed = test { return }
            features = p.features
        }
    }

    /// Sets the form up for a newly selected provider: the fields' defaults;
    /// values without a default and open sections stay where a provider of
    /// the same kind has them too (a derived value typed in only between
    /// derived fields).
    private func reset() {
        let sameKind = descriptor?.kind == lastKind
        var next: [String: JSONValue] = [:]
        var nextManual: Set<String> = []
        for f in fields {
            if !f.isSecret, let d = f.default {
                next[f.id] = d
                continue
            }
            guard sameKind, let old = lastFields.first(where: { $0.id == f.id }),
                (old.derived != nil) == (f.derived != nil)
            else { continue }
            if f.derived != nil {
                if manual.contains(f.id) {
                    next[f.id] = values[f.id]
                    nextManual.insert(f.id)
                }
            } else if let v = values[f.id] {
                next[f.id] = v
            }
        }
        values = next
        manual = nextManual
        touched = []
        clears = []
        files = [:]
        forgetSignIn()
        if !sameKind {
            openSections = []
        }
        adopting = false
        lastFields = fields
        lastKind = descriptor?.kind ?? ""
    }

    /// Shows a saved connection. A derived field keeps the saved value until
    /// provider.resolve says it is the derived one; a collapsed section opens
    /// where it holds something.
    private func fill(_ c: ConnectionDetail) {
        name = c.name
        nameTouched = false
        storedSecrets = c.secrets ?? []
        secretsMissing = c.secretsMissing ?? []
        var next: [String: JSONValue] = [:]
        var nextManual: Set<String> = []
        for f in fields where !f.isSecret {
            if let v = c.settings.value(at: f.id) {
                next[f.id] = v
            }
            if f.derived != nil {
                nextManual.insert(f.id)
            }
        }
        values = next
        manual = nextManual
        touched = []
        clears = []
        files = [:]
        forgetSignIn()
        openSections = Set(
            (descriptor?.sections ?? []).filter { s in
                s.collapsed == true && fields.contains { $0.section == s.id && holdsSomething($0, next[$0.id]) }
            }.map(\.id))
        adopting = true
        lastFields = fields
        lastKind = descriptor?.kind ?? ""
        loadProfile()
        scheduleResolve()
    }

    private func holdsSomething(_ f: FormField, _ v: JSONValue?) -> Bool {
        if f.isSecret {
            return isStored(f.id)
        }
        guard let v, v != .null, v != .string("") else { return false }
        if let d = f.default {
            return v != d
        }
        return v != .bool(false)
    }
}

extension JSONValue {
    /// The value at a dotted path (`params.accountId`).
    public func value(at path: String) -> JSONValue? {
        var v: JSONValue? = self
        for key in path.split(separator: ".") {
            v = v?[String(key)]
        }
        return v
    }

    /// Sets the value at a dotted path, making the objects on the way.
    public mutating func set(path: String, _ value: JSONValue) {
        let keys = path.split(separator: ".").map(String.init)
        self = Self.setting(self, keys[...], value)
    }

    private static func setting(_ base: JSONValue, _ keys: ArraySlice<String>, _ value: JSONValue) -> JSONValue {
        guard let key = keys.first else { return value }
        var o: [String: JSONValue] = [:]
        if case .object(let existing) = base {
            o = existing
        }
        o[key] = setting(o[key] ?? .object([:]), keys.dropFirst(), value)
        return .object(o)
    }
}

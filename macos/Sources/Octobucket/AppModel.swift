import Foundation
import Observation
import OctoKit
import OctoRPC

/// What the sidebar selects: a bucket, or a connection addressed by paths.
enum SidebarItem: Hashable {
    case bucket(connectionId: String, name: String)
    case connection(String)

    var location: Location {
        switch self {
        case .bucket(let c, let b): Location(connectionId: c, bucket: b)
        case .connection(let c): Location(connectionId: c, bucket: nil)
        }
    }
}

/// The state of the main window: the backend, what it lists, where the
/// browser is and how it got there.
@MainActor
@Observable
final class AppModel {
    let backend: BackendProcess
    let api: Api
    let connections: Connections
    let browser: ObjectBrowser
    let transfers: Transfers
    let operations: Operations
    let copies: Copies
    let keys: Keys
    let versions: VersionBrowser
    let jobs: Jobs
    /// The client's own application lock (see AppLock).
    let lock: AppLock
    let scans: Scans

    /// Set by the sidebar; going back or forward moves it without navigating.
    var sidebarSelection: SidebarItem? {
        didSet {
            guard !syncingSidebar, let item = sidebarSelection, item.location != root(of: browser.location)
            else { return }
            open(item.location)
        }
    }

    var selection: Set<String> = []
    /// What the browser shows of the bucket.
    var mode = BrowseMode.objects {
        didSet {
            guard mode != oldValue else { return }
            versionSelection = []
            if mode == .objects {
                versions.close()
            } else if let loc = browser.location {
                versions.open(loc, mode: mode == .versions ? .versions : .deleted)
            }
        }
    }
    /// The selection in the versions or deleted table.
    var versionSelection: Set<String> = []
    /// The connection sheet shown.
    var connectionEditor: ConnectionEditor?
    /// A connection the user asked to delete, with what its deletion leaves.
    var pendingDelete: PendingDelete?
    /// An error to show in an alert of its own.
    var alertError: RPCError?
    /// A message to show in an alert: what was skipped, refused, left out.
    var notice: Notice?
    /// The bucket whose settings are shown.
    var bucketSettings: BucketRef?
    /// The folder whose encryption is checked (Check Whole Folder…).
    var encryptionScan: Location?
    /// The sheet of an operation on objects or buckets.
    var operationSheet: OperationSheet?
    /// An upload or a copy waiting for the user to decide about existing files.
    var conflict: ConflictRequest?
    /// Objects cut or copied, to paste into another folder (not the system clipboard).
    var clipboard: ObjectClipboard?
    /// The selection to copy or move to a place the user picks.
    var copyDestination: CopySource?
    /// Objects dragged inside the app: what the dragged token stands for.
    @ObservationIgnored var dragged: (token: String, source: CopySource)?
    var showInspector = true
    var expanded: Set<String> = []
    private(set) var backStack: [Location] = []
    private(set) var forwardStack: [Location] = []

    @ObservationIgnored private var syncingSidebar = false

    init() {
        backend = BackendProcess()
        api = Api(backend: backend)
        connections = Connections(api: api)
        browser = ObjectBrowser(api: api)
        transfers = Transfers(api: api)
        operations = Operations(api: api)
        copies = Copies(api: api)
        keys = Keys(api: api)
        versions = VersionBrowser(api: api)
        jobs = Jobs(api: api)
        lock = LockSupport.makeLock()
        scans = Scans(api: api)
    }

    func start() {
        backend.start()
    }

    /// The backend became ready: everything is loaded again, as it may be a
    /// new process.
    func backendReady() async {
        browser.clearCache()
        await transfers.resync()
        await copies.resync()
        await keys.reload()
        await jobs.reload()
        await scans.resync()
        await connections.reload()
        if browser.location == nil, let last = Self.lastLocation,
            connections.connection(last.connectionId) != nil
        {
            show(last, focus: nil)
        } else if let loc = browser.location {
            if connections.connection(loc.connectionId) == nil {
                browser.close()
                selection = []
                backStack = []
                forwardStack = []
                sidebarSelection = nil
            } else {
                browser.reload()
            }
        }
    }

    // MARK: Navigation

    func open(_ loc: Location, focus: String? = nil) {
        if let current = browser.location, current != loc {
            backStack.append(current)
            forwardStack = []
        }
        show(loc, focus: focus)
    }

    func goBack() {
        guard let loc = backStack.popLast() else { return }
        if let current = browser.location {
            forwardStack.append(current)
        }
        show(loc, focus: nil)
    }

    func goForward() {
        guard let loc = forwardStack.popLast() else { return }
        if let current = browser.location {
            backStack.append(current)
        }
        show(loc, focus: nil)
    }

    func goUp() {
        guard let current = browser.location, let parent = current.parent else { return }
        open(parent, focus: current.prefix)
    }

    var canGoBack: Bool { !backStack.isEmpty }
    var canGoForward: Bool { !forwardStack.isEmpty }
    var canGoUp: Bool { browser.location?.parent != nil }

    /// Opens a row: a folder is entered; objects open nothing yet.
    func activate(_ ids: Set<String>) {
        guard ids.count == 1, let id = ids.first, let row = browser.row(id), row.isFolder,
            let loc = browser.location
        else { return }
        open(loc.child(row.id))
    }

    func refresh() {
        browser.reload()
    }

    private func show(_ loc: Location, focus: String?) {
        selection = []
        versionSelection = []
        if loc.bucket == nil || loc.connectionId != browser.location?.connectionId || loc.bucket != browser.location?.bucket {
            mode = .objects
        }
        browser.open(loc, focus: focus)
        if mode != .objects {
            versions.open(loc, mode: mode == .versions ? .versions : .deleted)
        }
        Self.lastLocation = loc
        syncingSidebar = true
        sidebarSelection =
            loc.bucket.map { .bucket(connectionId: loc.connectionId, name: $0) }
            ?? .connection(loc.connectionId)
        syncingSidebar = false
        if let b = loc.bucket {
            expanded.insert(loc.connectionId)
            Task { await connections.loadBucket(.init(connectionId: loc.connectionId, bucket: b)) }
        }
    }

    /// The place shown last, opened again at the next start.
    private static var lastLocation: Location? {
        get {
            guard let d = UserDefaults.standard.dictionary(forKey: "lastLocation") as? [String: String],
                let c = d["connectionId"]
            else { return nil }
            return Location(connectionId: c, bucket: d["bucket"], prefix: d["prefix"] ?? "")
        }
        set {
            guard let loc = newValue else {
                UserDefaults.standard.removeObject(forKey: "lastLocation")
                return
            }
            var d = ["connectionId": loc.connectionId, "prefix": loc.prefix]
            d["bucket"] = loc.bucket
            UserDefaults.standard.set(d, forKey: "lastLocation")
        }
    }

    private func root(of loc: Location?) -> Location? {
        loc.map { Location(connectionId: $0.connectionId, bucket: $0.bucket) }
    }

    // MARK: Connections

    struct PendingDelete: Identifiable {
        var connection: Connection
        var keyed: KeyedObjects?
        var id: String { connection.id }
    }

    /// A connection was created or changed: everything shown of it is loaded again.
    func connectionSaved(_ c: Connection, edited: Bool) async {
        if edited {
            browser.clearCache()
        }
        await connections.reload()
        if edited, let loc = browser.location, loc.connectionId == c.id {
            browser.reload()
        } else if !edited, browser.location == nil || connections.items.count == 1 {
            expanded.insert(c.id)
        }
    }

    func requestDelete(_ c: Connection) async {
        let keyed = try? await api.connectionKeyedObjects(id: c.id)
        pendingDelete = PendingDelete(connection: c, keyed: keyed)
    }

    func delete(_ c: Connection) async {
        do {
            try await api.connectionDelete(id: c.id)
        } catch {
            alertError = error as? RPCError ?? RPCError(message: "\(error)", kind: RPCError.Kind.internal)
            // An error can still mean it was removed (connectionSecretsLeft):
            // the list of the backend says which.
            await connections.reload()
            if connections.connection(c.id) != nil {
                return
            }
        }
        if browser.location?.connectionId == c.id {
            browser.close()
            selection = []
            sidebarSelection = nil
        }
        if clipboard?.source.location.connectionId == c.id {
            clipboard = nil
        }
        backStack.removeAll { $0.connectionId == c.id }
        forwardStack.removeAll { $0.connectionId == c.id }
        browser.clearCache()
        await connections.reload()
    }

    // MARK: Transfers

    struct Notice: Identifiable {
        let id = UUID()
        var title: String
        var message: String
    }

    /// Existing files held something back: what to ask the user, and what
    /// each answer does.
    struct ConflictRequest: Identifiable {
        let id = UUID()
        var conflicts: [String]
        var truncated: Bool
        var requiresReplace: Bool
        /// What went ahead meanwhile (an upload's other files).
        var queued: Int
        var decide: @MainActor (Api.OnConflict) async -> Void
    }

    /// Why nothing may be written into the place shown, nil when it may.
    var writesRefused: String? {
        guard let loc = browser.location else { return "" }
        if let p = profile, !p.offers("transfers") {
            return BackendTexts.reason(p.feature("transfers")?.reason, p.feature("transfers")?.params) ?? ""
        }
        if let b = loc.bucket,
            let refused = connections.bucketInfo[.init(connectionId: loc.connectionId, bucket: b)]?.value?.writesRefused
        {
            return BackendTexts.detail(refused.reason, refused.params) ?? refused.reason
        }
        return nil
    }

    var canDownload: Bool {
        guard let p = profile else { return browser.location != nil }
        return p.offers("transfers")
    }

    func upload(_ urls: [URL], into loc: Location? = nil, onConflict: Api.OnConflict = .ask) async {
        guard let loc = loc ?? browser.location, !urls.isEmpty else { return }
        await upload(urls.map(\.path), into: loc, onConflict: onConflict)
    }

    func upload(_ paths: [String], into loc: Location, onConflict: Api.OnConflict) async {
        do {
            let out = try await transfers.upload(paths, to: loc, onConflict: onConflict)
            report(out)
            if out.needsDecision {
                let held = out.conflictPaths
                conflict = ConflictRequest(
                    conflicts: out.conflicts, truncated: out.conflictsTruncated, requiresReplace: out.requiresReplace,
                    queued: out.queued
                ) { [weak self] answer in
                    guard !held.isEmpty else { return }
                    await self?.upload(held, into: loc, onConflict: answer)
                }
            }
        } catch {
            alertError = error as? RPCError ?? RPCError(message: "\(error)", kind: RPCError.Kind.internal)
        }
    }

    private func report(_ out: Transfers.UploadOutcome) {
        var lines: [String] = []
        for (code, n) in out.skippedCounts.sorted(by: { $0.key < $1.key }) {
            lines.append(BackendTexts.uploadSkipped(code, n) ?? "\(code): \(n)")
        }
        for e in out.errors {
            lines.append((e.localPath as NSString).lastPathComponent + ": " + BackendTexts.errorText(e.error))
        }
        if !lines.isEmpty {
            notice = Notice(title: String(localized: "Not Everything Was Uploaded"), message: lines.joined(separator: "\n"))
        }
    }

    /// Downloads the selected objects and folders into a folder the user picks.
    func downloadSelection() async {
        guard let loc = browser.location else { return }
        let rows = selection.compactMap { browser.row($0) }
        guard !rows.isEmpty, let folder = Panels.chooseFolder(prompt: String(localized: "Download")) else { return }
        let keys = rows.filter { !$0.isFolder }.map(\.id)
        let prefixes = rows.filter(\.isFolder).map(\.id)
        var errors = await transfers.download(keys: keys, from: loc, to: folder)
        let folders = await transfers.downloadFolders(prefixes, from: loc, to: folder)
        errors += folders.errors
        var lines = folders.skippedCounts.sorted(by: { $0.key < $1.key }).map { code, n in
            BackendTexts.downloadSkipped(code, n) ?? "\(code): \(n)"
        }
        lines += errors.map(BackendTexts.errorText)
        if !lines.isEmpty {
            notice = Notice(title: String(localized: "Not Everything Was Downloaded"), message: lines.joined(separator: "\n"))
        }
    }

    func chooseAndUpload() async {
        let urls = Panels.chooseForUpload()
        await upload(urls)
    }

    // MARK: Copying and moving

    /// A selection to copy or move: the folder it is in and its keys and folders.
    struct CopySource: Identifiable, Hashable {
        var location: Location
        var keys: [String]
        var prefixes: [String]
        var id: String { ([location.connectionId, location.bucket ?? "", location.prefix] + keys + prefixes).joined(separator: "\n") }
        var all: Set<String> { Set(keys + prefixes) }
    }

    struct ObjectClipboard {
        var source: CopySource
        var cut: Bool
    }

    var selectionSource: CopySource? {
        guard let loc = browser.location else { return nil }
        let rows = selection.compactMap { browser.row($0) }
        guard !rows.isEmpty else { return nil }
        return CopySource(
            location: loc, keys: rows.filter { !$0.isFolder }.map(\.id),
            prefixes: rows.filter(\.isFolder).map(\.id))
    }

    /// Copying on the server is offered where the profile has it; a move needs `move` too.
    var canCopy: Bool { profile?.offers("serverCopy") ?? true }
    var canMove: Bool { canCopy && (profile?.offers("move") ?? true) }

    func copySelection(cut: Bool) {
        guard !lock.locked, let src = selectionSource, cut ? canMove : canCopy else { return }
        clipboard = ObjectClipboard(source: src, cut: cut)
    }

    /// A row cut and not pasted yet: shown dimmed.
    func isCut(_ id: String) -> Bool {
        guard let c = clipboard, c.cut, c.source.location.connectionId == browser.location?.connectionId,
            c.source.location.bucket == browser.location?.bucket
        else { return false }
        return c.source.all.contains(id)
    }

    var canPaste: Bool { !lock.locked && clipboard != nil && browser.location != nil && writesRefused == nil }

    func paste() async {
        guard canPaste, let c = clipboard, let dest = browser.location else { return }
        await copy(c.source, to: dest, typed: false, mode: c.cut ? .move : .copy) { [weak self] in
            // Only once the move started: a conflict dialog dismissed keeps the cut.
            guard let self, c.cut, self.clipboard?.cut == true, self.clipboard?.source == c.source else { return }
            self.clipboard = nil
        }
    }

    /// Checks and starts a copy or move; existing keys are asked about. False
    /// when it was refused; `started` runs once it has started, which with a
    /// conflict is after the user's answer, or never.
    @discardableResult
    func copy(
        _ src: CopySource, to dest: Location, typed: Bool, mode: CopyInput.Mode,
        started: (@MainActor () -> Void)? = nil
    ) async -> Bool {
        let input = CopyInput(
            source: src.location, keys: src.keys, prefixes: src.prefixes, dest: dest,
            typed: typed, mode: mode)
        do {
            let check = try await copies.check(input)
            if let reason = check.reason {
                notice = Notice(
                    title: mode == .move ? String(localized: "Cannot Move Here") : String(localized: "Cannot Copy Here"),
                    message: BackendTexts.detail(reason, check.params) ?? reason)
                return false
            }
            return try await start(input, .ask, started: started)
        } catch {
            alertError = error as? RPCError ?? RPCError(message: "\(error)", kind: RPCError.Kind.internal)
            return false
        }
    }

    private func start(
        _ input: CopyInput, _ onConflict: Api.OnConflict,
        started: (@MainActor () -> Void)?
    ) async throws -> Bool {
        let r = try await copies.start(input, onConflict: onConflict)
        if r.copy != nil {
            started?()
            return true
        }
        conflict = ConflictRequest(
            conflicts: r.conflicts ?? [], truncated: r.conflictsTruncated ?? false,
            requiresReplace: r.requiresReplace ?? false, queued: 0
        ) { [weak self] answer in
            guard let self else { return }
            do {
                _ = try await self.start(input, answer, started: started)
            } catch {
                self.alertError = error as? RPCError
            }
        }
        return true
    }

    /// Objects dropped on a folder or a bucket: a move within the connection
    /// where it can be, else (or with Option held) a copy.
    func drop(_ token: String, on dest: Location, copyOnly: Bool) async -> Bool {
        guard let d = dragged, d.token == token, d.source.location != dest else { return false }
        let sameConnection = d.source.location.connectionId == dest.connectionId
        let mode: CopyInput.Mode = !copyOnly && sameConnection && canMove ? .move : .copy
        return await copy(d.source, to: dest, typed: false, mode: mode)
    }

    func dragToken(for ids: [String]) -> String? {
        guard let loc = browser.location else { return nil }
        let rows = ids.compactMap { browser.row($0) }
        guard !rows.isEmpty else { return nil }
        let src = CopySource(
            location: loc, keys: rows.filter { !$0.isFolder }.map(\.id),
            prefixes: rows.filter(\.isFolder).map(\.id))
        let token = "octobucket-objects:" + UUID().uuidString
        dragged = (token, src)
        return token
    }

    // MARK: Bucket settings

    struct BucketRef: Identifiable, Hashable {
        var connectionId: String
        var bucket: String
        var id: String { connectionId + "/" + bucket }
    }

    /// Turns versioning on or suspends it (where the profile allows suspending).
    func setVersioning(_ ref: BucketRef, enabled: Bool) async {
        do {
            try await api.bucketSetVersioning(
                connectionId: ref.connectionId, bucket: ref.bucket,
                status: enabled ? "Enabled" : "Suspended")
        } catch {
            alertError = error as? RPCError
        }
        await connections.reloadBucket(.init(connectionId: ref.connectionId, bucket: ref.bucket))
    }

    // MARK: Versions

    var bucketInfo: BucketInfo? {
        guard let loc = browser.location, let b = loc.bucket else { return nil }
        return connections.bucketInfo[.init(connectionId: loc.connectionId, bucket: b)]?.value
    }

    /// Versions are offered where the bucket has or had versioning.
    var offersVersions: Bool {
        guard let info = bucketInfo, !info.versioning.isEmpty else { return false }
        return profile?.offers("versioning") ?? true
    }

    /// The version selected in the versions table.
    var selectedVersion: ObjectVersion? {
        guard versionSelection.count == 1, let id = versionSelection.first, id.hasPrefix("v:") else { return nil }
        return versions.version(String(id.dropFirst(2)))
    }

    func restore(_ keys: [String]) async {
        guard let loc = browser.location, let b = loc.bucket, !keys.isEmpty else { return }
        let id = operations.start()
        defer { operations.end(id) }
        do {
            let r = try await api.objectRestore(connectionId: loc.connectionId, bucket: b, keys: keys, opId: id)
            var lines: [String] = []
            for (reason, items) in Dictionary(grouping: r.skipped ?? [], by: \.reason) {
                lines.append(BackendTexts.restoreSkipped(reason, items.count) ?? reason)
            }
            for e in r.errors ?? [] {
                lines.append(e.key + ": " + e.message)
            }
            if !lines.isEmpty {
                notice = Notice(
                    title: String(AttributedString(localized: "^[\(r.restored) object](inflect: true) restored").characters),
                    message: lines.joined(separator: "\n"))
            }
        } catch {
            alertError = error as? RPCError
        }
        versionSelection = []
        versions.reload()
        browser.reload()
    }

    func downloadVersion(_ v: ObjectVersion, in loc: Location, keyId: String?) async {
        guard let folder = Panels.chooseFolder(prompt: String(localized: "Download")) else { return }
        let errors = await transfers.download(keys: [v.key], from: loc, to: folder, versionId: v.versionId, keyId: keyId)
        if let e = errors.first {
            alertError = e
        }
    }

    // MARK: Folders, buckets, deletion

    /// Asks for a key list to show (the one on show, to edit it again).
    func findByList() {
        guard let loc = browser.location else { return }
        operationSheet = .findByList(loc, initial: browser.keyList)
    }

    func newFolder() {
        guard let loc = browser.location, writesRefused == nil else { return }
        operationSheet = .newFolder(loc)
    }

    /// Asks where to save the list of the objects of a folder (recursively);
    /// the suggested name is the bucket (the connection, without buckets) and
    /// the folder.
    func exportList(_ loc: Location?) {
        guard let loc else { return }
        var parts = [loc.bucket ?? connections.connection(loc.connectionId)?.name ?? "files"]
        if let folder = loc.prefix.split(separator: "/").last {
            parts.append(String(folder))
        }
        let name = parts.joined(separator: "-").replacingOccurrences(of: ":", with: "_") + ".csv"
        guard let file = Panels.chooseSaveFile(suggestedName: name) else { return }
        operationSheet = .exportList(loc, file)
    }

    func deleteSelection() {
        guard let loc = browser.location else { return }
        let rows = selection.compactMap { browser.row($0) }
        guard !rows.isEmpty else { return }
        operationSheet = .deleteObjects(loc, rows)
    }

    /// Whether the connection lists buckets one can make and delete.
    func hasBuckets(_ connectionId: String) -> Bool {
        connections.profiles[connectionId]?.value?.addressing == .buckets
    }

    func bucketsChanged(_ connectionId: String) async {
        await connections.loadBuckets(connectionId)
        expanded.insert(connectionId)
    }

    func deleted(_ r: DeleteResult, in loc: Location) {
        selection = []
        if browser.location == loc {
            browser.reload()
        }
        guard r.failed > 0 else { return }
        var lines = [
            String(
                AttributedString(
                    localized:
                        "^[\(r.deleted) object](inflect: true) deleted, \(r.failed) not."
                ).characters)
        ]
        for e in r.errors ?? [] {
            lines.append(e.key + ": " + (e.detail.flatMap { BackendTexts.detail($0) } ?? e.message))
        }
        if r.errorsTruncated == true {
            lines.append("…")
        }
        notice = Notice(title: String(localized: "Not Everything Was Deleted"), message: lines.joined(separator: "\n"))
    }

    /// A deletion stopped by an error or by the user: what it did stays done.
    func deleteStopped(_ e: RPCError, in loc: Location) {
        if browser.location == loc {
            browser.reload()
        }
        var message = e.isCanceled ? String(localized: "The deletion was stopped.") : BackendTexts.errorText(e)
        if let n = e.partial?["deleted"]?.int, n > 0 {
            message += "\n" + String(AttributedString(localized: "^[\(n) object](inflect: true) had been deleted.").characters)
        }
        notice = Notice(title: String(localized: "Deletion Stopped"), message: message)
    }

    func bucketDeleted(connectionId: String, name: String) async {
        let gone = { (l: Location) in l.connectionId == connectionId && l.bucket == name }
        if let loc = browser.location, gone(loc) {
            browser.close()
            selection = []
            sidebarSelection = nil
        }
        backStack.removeAll(where: gone)
        forwardStack.removeAll(where: gone)
        await connections.loadBuckets(connectionId)
    }

    /// Emptying by rules was scheduled or stopped: the bucket takes writes or not.
    func emptyingChanged(connectionId: String, bucket: String) async {
        await connections.reloadBucket(.init(connectionId: connectionId, bucket: bucket))
    }

    // MARK: Display

    var connection: Connection? {
        browser.location.flatMap { connections.connection($0.connectionId) }
    }

    var profile: Profile? {
        browser.location.flatMap { connections.profile(for: $0) }
    }

    /// The parts of the path from the connection to the folder shown, each
    /// with the place it opens.
    var breadcrumbs: [(name: String, location: Location)] {
        guard let loc = browser.location else { return [] }
        var crumbs: [(String, Location)] = []
        let top = Location(connectionId: loc.connectionId, bucket: loc.bucket)
        crumbs.append((connection?.name ?? loc.connectionId, Location(connectionId: loc.connectionId, bucket: nil)))
        if let b = loc.bucket {
            crumbs.append((b, top))
        }
        var prefix = ""
        for part in loc.prefix.split(separator: "/", omittingEmptySubsequences: false).dropLast() {
            prefix += part + "/"
            crumbs.append((part.isEmpty ? "/" : String(part), top.child(prefix)))
        }
        return crumbs
    }
}

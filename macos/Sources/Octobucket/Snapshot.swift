import AppKit
import OctoKit
import SwiftUI

/// Development aid, like `./dev.sh shot` of the Qt client: with
/// `OCTOBUCKET_SNAPSHOT=<file.png>` the app draws its window into that file a
/// few seconds after start (`OCTOBUCKET_SNAPSHOT_DELAY`, seconds) and quits.
///
/// - `OCTOBUCKET_SNAPSHOT_OPEN=<connection name or id>/<bucket>/<prefix>`
///   opens a place first; `OCTOBUCKET_SNAPSHOT_SELECT` then selects rows: a
///   number (the first n) or names separated by `|`.
/// - `OCTOBUCKET_SNAPSHOT_SHEET` is the scene: `new` (or a connection name or
///   id) the connection sheet, `folder`, `bucket`, `deleteBucket`, `deleteObjects`,
///   `copyTo`, `scan`, `versions`, `deleted`, `bucketSettings`
///   (`OCTOBUCKET_SNAPSHOT_TAB`: the tab's number), `lifecycleRule`, `retention`,
///   `keys`, `keyImport`, `keyDefault`, `keyDelete`, `keyRename`, `general`,
///   `jobs`, `jobEditor`, `locked`, `lockedSheet`; `inspectorPane` and
///   `sidebarPane` draw those panes in a window of their own (in the main
///   window they come out empty).
/// - `OCTOBUCKET_SNAPSHOT_CLICK=<title>` presses the first button of that
///   title in the window drawn (a dialog opened from a sheet).
/// - `OCTOBUCKET_SNAPSHOT_THEME=light|dark`, `OCTOBUCKET_SNAPSHOT_SIZE=WxH`.
///
/// The window draws itself, so no screen recording permission is needed.
@MainActor
enum Snapshot {
    private static var extraWindow: NSWindow?

    static func scheduleIfAsked(_ model: AppModel) {
        let env = ProcessInfo.processInfo.environment
        guard let path = env["OCTOBUCKET_SNAPSHOT"], !path.isEmpty else { return }
        let delay = Double(env["OCTOBUCKET_SNAPSHOT_DELAY"] ?? "") ?? 4
        switch env["OCTOBUCKET_SNAPSHOT_THEME"] {
        case "dark": NSApp.appearance = NSAppearance(named: .darkAqua)
        case "light": NSApp.appearance = NSAppearance(named: .aqua)
        default: break
        }
        Task {
            if let spec = env["OCTOBUCKET_SNAPSHOT_OPEN"], !spec.isEmpty {
                await place(spec, select: env["OCTOBUCKET_SNAPSHOT_SELECT"], model)
            }
            if let sheet = env["OCTOBUCKET_SNAPSHOT_SHEET"], !sheet.isEmpty {
                if env["OCTOBUCKET_SNAPSHOT_OPEN"] == nil {
                    try? await Task.sleep(for: .seconds(2))
                }
                open(sheet, tab: Int(env["OCTOBUCKET_SNAPSHOT_TAB"] ?? "") ?? 0, model)
            }
            try? await Task.sleep(for: .seconds(delay))
            if let size = env["OCTOBUCKET_SNAPSHOT_SIZE"] {
                resize(size)
                try? await Task.sleep(for: .seconds(1))
            }
            if let title = env["OCTOBUCKET_SNAPSHOT_CLICK"], !title.isEmpty {
                press(title)
                try? await Task.sleep(for: .seconds(2))
            }
            write(to: URL(fileURLWithPath: path))
            // Not from inside this task: terminate waits for the quit check,
            // a task of the main actor too, which cannot run while this one does.
            NSApp.perform(#selector(NSApplication.terminate(_:)), with: nil, afterDelay: 0)
        }
    }

    private static func waitFor(_ what: () -> Bool) async {
        for _ in 0..<60 {
            if what() { return }
            try? await Task.sleep(for: .milliseconds(250))
        }
    }

    private static func place(_ spec: String, select: String?, _ model: AppModel) async {
        await waitFor { model.connections.loaded && model.backend.state == .ready }
        let parts = spec.split(separator: "/", maxSplits: 2, omittingEmptySubsequences: false).map(String.init)
        guard let c = model.connections.items.first(where: { $0.name == parts[0] || $0.id == parts[0] }) else {
            return
        }
        let loc = Location(
            connectionId: c.id, bucket: parts.count > 1 && !parts[1].isEmpty ? parts[1] : nil,
            prefix: parts.count > 2 ? parts[2] : "")
        model.open(loc)
        await waitFor { model.browser.location == loc && !model.browser.loading }
        try? await Task.sleep(for: .seconds(1))
        guard let select, !select.isEmpty else { return }
        let rows = model.browser.rows
        if let n = Int(select) {
            model.selection = Set(rows.prefix(n).map(\.id))
        } else {
            let names = Set(select.split(separator: "|").map(String.init))
            model.selection = Set(rows.filter { names.contains($0.name) || names.contains($0.name + "/") }.map(\.id))
        }
    }

    private static func open(_ sheet: String, tab: Int, _ model: AppModel) {
        let loc = model.browser.location
        switch sheet {
        case "new": model.connectionEditor = .new
        case "folder": model.newFolder()
        case "bucket": loc.map { model.operationSheet = .newBucket(connectionId: $0.connectionId) }
        case "deleteBucket":
            if let loc, let b = loc.bucket {
                model.operationSheet = .deleteBucket(connectionId: loc.connectionId, name: b)
            }
        case "deleteObjects":
            if let loc {
                if model.selection.isEmpty {
                    model.selection = Set(model.browser.rows.prefix(2).map(\.id))
                }
                model.operationSheet = .deleteObjects(loc, model.browser.rows.filter { model.selection.contains($0.id) })
            }
        case "versions", "deleted":
            model.mode = sheet == "versions" ? .versions : .deleted
            Task {
                try? await Task.sleep(for: .seconds(1.5))
                if sheet == "versions", model.versionSelection.isEmpty,
                    let g = model.versions.groups.first(where: { $0.versions.count > 1 }),
                    let v = g.versions.dropFirst().first
                {
                    model.versionSelection = ["v:" + v.id]
                }
            }
        case "keys", "keyImport", "keyDefault", "keyDelete", "keyRename":
            // The Settings scene opens only from its menu item: its content
            // is drawn in a window of its own.
            let start: KeysSettings.Start =
                switch sheet {
                case "keyImport": .importKey
                case "keyDefault": .makeDefault
                case "keyDelete": .deleteKey
                case "keyRename": .renameKey
                default: .none
                }
            window(KeysSettings(start: start).environment(model), "SSE-C Keys", NSSize(width: 520, height: 420))
        case "general":
            window(GeneralSettings().environment(model), "General", NSSize(width: 520, height: 420))
        case "jobs":
            window(JobsWindow().environment(model), "Jobs", NSSize(width: 1180, height: 760))
        case "jobEditor":
            presentSheet(JobEditorSheet(target: .new, saved: { _ in }).environment(model), NSSize(width: 900, height: 860))
        case "lifecycleRule":
            if let loc, let b = loc.bucket {
                window(
                    BucketSettingsSheet(connectionId: loc.connectionId, bucket: b, opensNewRule: true)
                        .environment(model), "Bucket Settings", NSSize(width: 860, height: 640))
            }
        case "retention":
            if let loc {
                model.mode = .versions
                Task {
                    await waitFor { !model.versions.groups.isEmpty }
                    guard let v = model.versions.groups.first?.versions.first else { return }
                    presentSheet(
                        RetentionSheet(location: loc, version: v, changed: {}).environment(model),
                        NSSize(width: 700, height: 600))
                }
            }
        case "inspectorPane":
            window(InspectorView().environment(model), "Inspector", NSSize(width: 300, height: 640))
        case "sidebarPane":
            window(SidebarView().environment(model), "Sidebar", NSSize(width: 260, height: 640))
        case "bucketSettings":
            if let loc, let b = loc.bucket {
                model.bucketSettings = .init(connectionId: loc.connectionId, bucket: b)
                Task {
                    try? await Task.sleep(for: .seconds(1))
                    chooseSegment(tab)
                }
            }
        case "locked", "lockedSheet":
            // As if locked, for a picture of the covers (no check of the user);
            // lockedSheet locks over an open sheet.
            if sheet == "lockedSheet" {
                model.connectionEditor = .new
            }
            Task {
                try? await Task.sleep(for: .seconds(1))
                model.lock.debugLock()
            }
        case "scan":
            model.encryptionScan = loc
        case "copyTo":
            if model.selection.isEmpty {
                model.selection = Set(model.browser.rows.prefix(2).map(\.id))
            }
            model.copyDestination = model.selectionSource
        default:
            if let c = model.connections.items.first(where: { $0.name == sheet }) {
                model.connectionEditor = .edit(c.id)
            } else {
                model.connectionEditor = .edit(sheet)
            }
        }
    }

    private static func window<V: View>(_ view: V, _ title: String, _ size: NSSize) {
        let w = NSWindow(contentViewController: NSHostingController(rootView: view))
        w.title = title
        w.setContentSize(size)
        w.makeKeyAndOrderFront(nil)
        extraWindow = w
    }

    /// A sheet sizes itself, unlike the content of a window: it is drawn on a
    /// window of its own, as presented.
    private static func presentSheet<V: View>(_ view: V, _ size: NSSize) {
        window(Color.clear.sheet(isPresented: .constant(true)) { view }, "", size)
    }

    private static func buttons(in view: NSView) -> [NSView] {
        view.subviews.flatMap { [$0] + buttons(in: $0) }
    }

    private static func target() -> NSWindow? {
        if var w = extraWindow {
            while let sheet = w.attachedSheet {
                w = sheet
            }
            return w
        }
        let visible = NSApp.windows.filter { $0.isVisible && $0.contentView != nil }
        return visible.last(where: { $0.sheetParent != nil && $0.attachedSheet == nil })
            ?? NSApp.keyWindow ?? visible.first
    }

    private static func chooseSegment(_ index: Int) {
        guard let root = target()?.contentView,
            let seg = buttons(in: root).compactMap({ $0 as? NSSegmentedControl }).first,
            index < seg.segmentCount
        else { return }
        seg.selectedSegment = index
        if let action = seg.action { seg.sendAction(action, to: seg.target) }
    }

    private static func press(_ title: String) {
        guard let root = target()?.contentView,
            let b = buttons(in: root).compactMap({ $0 as? NSButton }).first(where: { $0.title == title })
        else { return }
        b.performClick(nil)
    }

    private static func resize(_ size: String) {
        let p = size.split(separator: "x").compactMap { Double($0) }
        guard p.count == 2, let w = target() else { return }
        w.setContentSize(NSSize(width: p[0], height: p[1]))
    }

    private static func write(to url: URL) {
        guard let window = target() else { return }
        NSApp.activate(ignoringOtherApps: true)
        window.makeKeyAndOrderFront(nil)
        guard let frameView = window.contentView?.superview,
            let rep = frameView.bitmapImageRepForCachingDisplay(in: frameView.bounds)
        else { return }
        frameView.cacheDisplay(in: frameView.bounds, to: rep)
        try? rep.representation(using: .png, properties: [:])?.write(to: url)
        // What the picture misses (cacheDisplay leaves out the sidebar and the
        // inspector, which are drawn in glass panes): the tables and their rows.
        var lines: [String] = []
        tables(in: frameView, into: &lines)
        try? lines.joined(separator: "\n").write(
            to: url.deletingPathExtension().appendingPathExtension("txt"), atomically: true, encoding: .utf8)
    }

    private static func tables(in view: NSView, into lines: inout [String]) {
        if let t = view as? NSTableView {
            let kind = t is NSOutlineView ? "outline" : "table"
            lines.append(
                "\(kind) at x=\(Int(t.convert(t.bounds, to: nil).minX)): \(t.numberOfRows) rows, "
                    + "selected \(t.selectedRowIndexes.map { $0 })")
        }
        for v in view.subviews {
            tables(in: v, into: &lines)
        }
    }
}

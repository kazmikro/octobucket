import AppKit
import OctoKit
import UserNotifications
import OctoRPC
import SwiftUI

@main
struct OctobucketApp: App {
    @NSApplicationDelegateAdaptor private var delegate: AppDelegate

    var body: some Scene {
        Window("Octobucket", id: "main") {
            RootView()
                .environment(delegate.model)
                .frame(minWidth: 760, minHeight: 420)
        }
        .defaultSize(width: 1280, height: 800)
        .commands {
            AppCommands(model: delegate.model)
        }
        Window("Jobs", id: "jobs") {
            JobsWindow()
                .environment(delegate.model)
        }
        .defaultSize(width: 1180, height: 760)
        .keyboardShortcut("s", modifiers: [.command, .shift])
        Settings {
            TabView {
                GeneralSettings()
                    .tabItem { Label("General", systemImage: "gearshape") }
                KeysSettings()
                    .tabItem { Label("SSE-C Keys", systemImage: "key") }
            }
            .environment(delegate.model)
        }
    }
}

struct AppCommands: Commands {
    let model: AppModel

    var body: some Commands {
        // The lock only covers the windows: the menu would act behind it.
        let locked = model.lock.locked
        CommandGroup(replacing: .newItem) {
            Group {
                Button("New Connection…") { model.connectionEditor = .new }
                    .keyboardShortcut("n")
                    .disabled(model.backend.state != .ready)
                Button("New Folder…") { model.newFolder() }
                    .keyboardShortcut("n", modifiers: [.command, .shift])
                    .disabled(model.writesRefused != nil)
                Divider()
                Button("Upload…") { Task { await model.chooseAndUpload() } }
                    .keyboardShortcut("u")
                    .disabled(model.writesRefused != nil)
                Button("Download…") { Task { await model.downloadSelection() } }
                    .keyboardShortcut("d", modifiers: [.command, .shift])
                    .disabled(model.selection.isEmpty || !model.canDownload)
            }
            .disabled(locked)
        }
        CommandGroup(after: .pasteboard) {
            Group {
                Divider()
                Button("Copy To…") { model.copyDestination = model.selectionSource }
                    .disabled(model.selectionSource == nil)
                Button("Paste Objects") { Task { await model.paste() } }
                    .keyboardShortcut("v", modifiers: [.command, .option])
                    .disabled(!model.canPaste)
                Button("Delete…") { model.deleteSelection() }
                    .keyboardShortcut(.delete)
                    .disabled(model.selection.isEmpty)
            }
            .disabled(locked)
        }
        CommandGroup(after: .toolbar) {
            Group {
                Button("Check Whole Folder…") { model.encryptionScan = model.browser.location }
                    .disabled(model.browser.location?.bucket == nil)
                Button("Export File List…") { model.exportList(model.browser.location) }
                    .keyboardShortcut("e", modifiers: [.command, .shift])
                    .disabled(model.browser.location == nil)
                Button("Find by List…") { model.findByList() }
                    .disabled(model.browser.location == nil || model.mode != .objects)
                Button("Refresh") { model.refresh() }
                    .keyboardShortcut("r")
                    .disabled(model.browser.location == nil)
                Button(model.showInspector ? "Hide Inspector" : "Show Inspector") { model.showInspector.toggle() }
                    .keyboardShortcut("i", modifiers: [.command, .option])
            }
            .disabled(locked)
        }
        CommandMenu("Go") {
            Group {
                Button("Back") { model.goBack() }
                    .keyboardShortcut("[")
                    .disabled(!model.canGoBack)
                Button("Forward") { model.goForward() }
                    .keyboardShortcut("]")
                    .disabled(!model.canGoForward)
                Button("Enclosing Folder") { model.goUp() }
                    .keyboardShortcut(.upArrow)
                    .disabled(!model.canGoUp)
            }
            .disabled(locked)
        }
        CommandGroup(after: .appSettings) {
            Button("Lock Octobucket") { model.lock.lock() }
                .keyboardShortcut("l")
                .disabled(!model.lock.settings.enabled || model.lock.locked)
            Button("Restart Backend") { Task { await model.backend.restart() } }
                .disabled(model.backend.state == .stopping || model.lock.locked)
        }
    }
}

/// Starts the backend and asks before quitting while something is running
/// that quitting would cancel (`app.activity`, like the Qt QuitGuard).
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    let model = AppModel()
    private var quitting = false

    func applicationDidFinishLaunching(_ notification: Notification) {
        model.jobs.onRunFinished = { [model] job in JobNotifications.finished(job, locked: model.lock.locked) }
        JobNotifications.prepare()
        LockSupport.start(model)
        model.start()
        Snapshot.scheduleIfAsked(model)
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if quitting {
            return .terminateNow
        }
        Task {
            let backend = model.backend
            var timeout = BackendProcess.quickShutdown
            if backend.state == .ready, let activity = try? await model.api.appActivity(), activity.active {
                guard confirmQuit(activity) else {
                    sender.reply(toApplicationShouldTerminate: false)
                    return
                }
                timeout = BackendProcess.cleanupShutdown
            }
            quitting = true
            await backend.shutdown(timeout: timeout)
            sender.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }

    private func confirmQuit(_ a: Activity) -> Bool {
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = String(localized: "Quit Octobucket?")
        var lines: [String] = []
        func add(_ n: Int, _ text: String.LocalizationValue) {
            if n > 0 { lines.append(String(AttributedString(localized: text).characters)) }
        }
        add(a.uploads, "^[\(a.uploads) upload](inflect: true)")
        add(a.downloads, "^[\(a.downloads) download](inflect: true)")
        add(a.copies, "^[\(a.copies) copy](inflect: true)")
        add(a.moves, "^[\(a.moves) move](inflect: true)")
        add(a.deletions, "^[\(a.deletions) deletion](inflect: true)")
        add(a.restores, "^[\(a.restores) restore](inflect: true)")
        add(a.scans, "^[\(a.scans) encryption check](inflect: true)")
        for job in a.jobs ?? [] {
            lines.append(
                job.name.isEmpty || model.lock.locked
                    ? String(localized: "A sync job") : String(localized: "Sync job “\(job.name)”"))
        }
        alert.informativeText =
            String(localized: "Quitting cancels what is running:")
            + "\n" + lines.map { "• " + $0 }.joined(separator: "\n")
            + "\n" + String(localized: "What was done stays done; unfinished uploads are cleaned up.")
        alert.addButton(withTitle: String(localized: "Keep Running"))
        alert.addButton(withTitle: String(localized: "Quit Anyway")).hasDestructiveAction = true
        return alert.runModal() == .alertSecondButtonReturn
    }
}

/// The system notification when a run of a job ends (like the Qt JobModel).
/// Only from the app bundle: without one the notification center throws.
@MainActor
enum JobNotifications {
    private static var available: Bool { Bundle.main.bundleIdentifier != nil }

    static func prepare() {
        guard available else { return }
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { _, _ in }
    }

    static func finished(_ job: Job, locked: Bool) {
        guard available else { return }
        let c = UNMutableNotificationContent()
        let failed = job.run?.state == "failed"
        // Locked: nothing of the job's name, places or files (like the Qt lockedNotificationText).
        if locked {
            c.title = failed ? String(localized: "A sync job failed") : String(localized: "A sync job is done")
            c.body = String(localized: "The app is locked: no names or places")
            UNUserNotificationCenter.current().add(
                UNNotificationRequest(
                    identifier: "job-\(Date().timeIntervalSince1970)", content: c, trigger: nil))
            return
        }
        c.title = failed ? String(localized: "Job “\(job.name)” failed") : String(localized: "Job “\(job.name)” is done")
        if failed {
            c.body = job.run?.detail.flatMap { BackendTexts.detail($0) } ?? job.run?.message ?? ""
        } else {
            c.body = JobTexts.stats(job.run?.stats)
        }
        let request = UNNotificationRequest(identifier: "job-\(job.id)-\(Date().timeIntervalSince1970)", content: c, trigger: nil)
        UNUserNotificationCenter.current().add(request)
    }
}

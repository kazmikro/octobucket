import AppKit
import LocalAuthentication
import OctoKit
import SwiftUI

/// The client side of the application lock on macOS: the user's check
/// (LocalAuthentication: Touch ID or the login password), what locks it
/// (idle input in the app, a minimized window, the screen locking) and the
/// cover of every window while it is locked.
@MainActor
enum LockSupport {
    static func makeLock() -> AppLock {
        AppLock(
            available: {
                LAContext().canEvaluatePolicy(.deviceOwnerAuthentication, error: nil)
            },
            authenticate: { reason in
                await withCheckedContinuation { c in
                    LAContext().evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason) { ok, _ in
                        c.resume(returning: ok)
                    }
                }
            })
    }

    private static var lastInput = Date()
    // periphery:ignore - the monitor and the timer live as long as these hold them
    private static var monitor: Any?
    private static var observers: [NSObjectProtocol] = []
    // periphery:ignore
    private static var idleTimer: Timer?
    private static weak var model: AppModel?

    /// Watches what locks the app, and covers windows that open while locked.
    static func start(_ model: AppModel) {
        self.model = model
        monitor = NSEvent.addLocalMonitorForEvents(
            matching: [.keyDown, .leftMouseDown, .rightMouseDown, .otherMouseDown, .mouseMoved, .scrollWheel]
        ) { event in
            lastInput = Date()
            return event
        }
        idleTimer = Timer.scheduledTimer(withTimeInterval: 20, repeats: true) { _ in
            Task { @MainActor in
                guard let lock = LockSupport.model?.lock, lock.settings.idleMinutes > 0 else { return }
                if Date().timeIntervalSince(lastInput) >= Double(lock.settings.idleMinutes * 60) {
                    lock.fire(.idle)
                }
            }
        }
        let center = NotificationCenter.default
        observers.append(
            center.addObserver(forName: NSWindow.didMiniaturizeNotification, object: nil, queue: .main) { _ in
                Task { @MainActor in LockSupport.model?.lock.fire(.minimized) }
            })
        observers.append(
            center.addObserver(forName: NSWindow.didBecomeKeyNotification, object: nil, queue: .main) { _ in
                Task { @MainActor in LockSupport.apply() }
            })
        observers.append(
            DistributedNotificationCenter.default().addObserver(
                forName: Notification.Name("com.apple.screenIsLocked"), object: nil, queue: .main
            ) { _ in
                Task { @MainActor in LockSupport.model?.lock.fire(.screenLock) }
            })
    }

    private static let coverID = NSUserInterfaceItemIdentifier("octobucket.lockCover")

    /// Covers every window of the app while locked (sheets, the Jobs window,
    /// Settings and popovers are windows of their own); uncovers them after.
    static func apply() {
        guard let model else { return }
        for window in NSApp.windows {
            guard let frame = window.contentView?.superview else { continue }
            let cover = frame.subviews.first { $0.identifier == coverID }
            if model.lock.locked, cover == nil {
                let host = NSHostingView(rootView: LockScreenView().environment(model))
                host.identifier = coverID
                host.frame = frame.bounds
                host.autoresizingMask = [.width, .height]
                frame.addSubview(host, positioned: .above, relativeTo: nil)
                // The cover does not take the keyboard: what had the focus
                // under it would still get Edit's copy, cut and paste.
                window.makeFirstResponder(nil)
            } else if !model.lock.locked, let cover {
                cover.removeFromSuperview()
            }
        }
    }
}

struct LockScreenView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        let lock = model.lock
        ZStack {
            Rectangle().fill(.background)
            VStack(spacing: 14) {
                Image(systemName: "lock")
                    .font(.system(size: 48, weight: .light))
                    .foregroundStyle(.secondary)
                    .accessibilityHidden(true)
                Text("Octobucket Is Locked").font(.lockTitle)
                if lock.canCheck {
                    Button("Unlock…") {
                        Task { await lock.unlock(reason: String(localized: "unlock Octobucket")) }
                    }
                    .keyboardShortcut(.defaultAction)
                    .controlSize(.large)
                    .disabled(lock.checking)
                    Text("Transfers and jobs go on while it is locked.")
                        .foregroundStyle(.secondary)
                } else {
                    Text("This Mac cannot check who you are (no password or Touch ID available), so the lock cannot be opened.")
                        .multilineTextAlignment(.center)
                        .foregroundStyle(.secondary)
                        .frame(maxWidth: 360)
                    Button("Turn Off the Lock") { lock.disableUnchecked() }
                        .controlSize(.large)
                }
            }
            .padding(24)
        }
    }
}

/// Settings › General: the application lock.
struct GeneralSettings: View {
    @Environment(AppModel.self) private var model
    @State private var idle = 15

    var body: some View {
        let lock = model.lock
        Form {
            Section {
                Toggle(
                    "Lock Octobucket",
                    isOn: Binding {
                        lock.settings.enabled
                    } set: { on in
                        Task {
                            await lock.setEnabled(
                                on,
                                reason: on
                                    ? String(localized: "turn on the lock of Octobucket")
                                    : String(localized: "turn off the lock of Octobucket"))
                        }
                    }
                )
                .disabled(!lock.canCheck && !lock.settings.enabled)
                Toggle(
                    "When the screen locks",
                    isOn: Binding {
                        lock.settings.onScreenLock
                    } set: {
                        lock.update(onScreenLock: $0)
                    }
                )
                .disabled(!lock.settings.enabled)
                LabeledContent("After") {
                    HStack(spacing: 8) {
                        TextField("", value: $idle, format: .number)
                            .labelsHidden()
                            .multilineTextAlignment(.trailing)
                            .frame(width: 60)
                            .onSubmit { lock.update(idleMinutes: idle) }
                        Text("minutes without input (0: never)")
                    }
                }
                .disabled(!lock.settings.enabled)
                Toggle(
                    "When a window is minimized",
                    isOn: Binding {
                        lock.settings.onMinimize
                    } set: {
                        lock.update(onMinimize: $0)
                    }
                )
                .disabled(!lock.settings.enabled)
            } header: {
                Text("Application Lock")
            } footer: {
                Text(
                    lock.canCheck
                        ? "Locked, Octobucket hides its windows until you unlock it with Touch ID or your password. Turning the lock on or off asks for them too."
                        : "This Mac cannot check who you are (no password or Touch ID available): the lock cannot be turned on."
                )
                .noteText()
            }
        }
        .formStyle(.grouped)
        .frame(minWidth: 600, minHeight: 300)
        .onAppear { idle = lock.settings.idleMinutes }
        .onChange(of: idle) { lock.update(idleMinutes: idle) }
    }
}

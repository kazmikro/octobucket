import Foundation
import Testing
@testable import OctoKit

@MainActor
private final class FakeUser {
    var available = true
    var answers: [Bool] = []
    var asked = 0

    func lock(_ store: UserDefaults) -> AppLock {
        AppLock(
            store: store, available: { [unowned self] in available },
            authenticate: { [unowned self] _ in
                asked += 1
                return answers.isEmpty ? false : answers.removeFirst()
            })
    }
}

private func store() -> UserDefaults {
    let name = "octo-lock-\(UUID().uuidString)"
    return UserDefaults(suiteName: name)!
}

@MainActor
@Suite struct AppLockTests {
    @Test func defaultsAndEnablingNeedsTheUser() async {
        let u = FakeUser()
        let s = store()
        let l = u.lock(s)
        #expect(l.settings == AppLock.Settings())
        #expect(!l.locked)
        #expect(l.settings.idleMinutes == 15 && l.settings.onScreenLock && !l.settings.onMinimize)

        u.answers = [false]
        #expect(await !l.setEnabled(true, reason: "r"))
        #expect(!l.settings.enabled)
        u.answers = [true]
        #expect(await l.setEnabled(true, reason: "r"))
        #expect(l.settings.enabled)
        #expect(!l.locked)

        // A new app with the lock on starts locked.
        #expect(u.lock(s).locked)
    }

    @Test func triggersFollowTheSettings() async {
        let u = FakeUser()
        let l = u.lock(store())
        l.fire(.manual)
        #expect(!l.locked)
        u.answers = [true]
        await l.setEnabled(true, reason: "r")
        l.fire(.minimized)
        #expect(!l.locked)
        l.update(idleMinutes: 9999, onMinimize: true)
        #expect(l.settings.idleMinutes == AppLock.maxIdleMinutes)
        l.fire(.minimized)
        #expect(l.locked)
        #expect(l.trigger == .minimized)
        // Locked: settings stay as they are.
        l.update(onScreenLock: false)
        #expect(l.settings.onScreenLock)

        u.answers = [false, true]
        #expect(await !l.unlock(reason: "r"))
        #expect(l.locked)
        #expect(await l.unlock(reason: "r"))
        #expect(!l.locked)
    }

    @Test func aLockThatCannotCheckTheUser() async {
        let u = FakeUser()
        let l = u.lock(store())
        u.available = false
        #expect(await !l.setEnabled(true, reason: "r"))
        u.available = true
        u.answers = [true]
        await l.setEnabled(true, reason: "r")
        l.lock()
        u.available = false
        #expect(await !l.unlock(reason: "r"))
        #expect(l.disableUnchecked())
        #expect(!l.locked)
        #expect(!l.settings.enabled)
        // With a check possible, there is no way around it.
        u.available = true
        u.answers = [true]
        await l.setEnabled(true, reason: "r")
        l.lock()
        #expect(!l.disableUnchecked())
        #expect(l.locked)
    }
}

// SPDX-License-Identifier: Apache-2.0
// The application lock as the backend keeps it (lock.state, lock.profile):
// whether it is on, its triggers, and whether it can be used here. Locked
// or not is Backend.locked.
pragma Singleton
import QtQuick
import org.octobucket.app

QtObject {
    id: appLock

    // applock.Settings of the backend; null until loaded.
    property var settings: null
    readonly property bool enabled: settings !== null && settings.enabled
    readonly property int idleMinutes: settings !== null ? settings.idleMinutes : 0
    // {unlock, screenLock}: each {status, reason}; null until loaded.
    property var profile: null
    property string error: ""

    function refresh() {
        Api.lockState({}, (r, err) => {
            if (err) {
                appLock.error = err.message
                return
            }
            appLock.error = ""
            appLock.settings = r.settings
        })
    }

    function refreshProfile(done) {
        Api.lockProfile({}, (r, err) => {
            if (!err)
                appLock.profile = r
            if (done)
                done(r, err)
        })
    }

    // Takes the answer of lock.setSettings and the like.
    function apply(state) {
        if (state && state.settings)
            settings = state.settings
    }

    readonly property Connections backend: Connections {
        target: Backend
        function onStateChanged() {
            if (Backend.ready)
                appLock.refresh()
        }
        function onLockedChanged() {
            if (Backend.ready)
                appLock.refresh()
        }
    }

    Component.onCompleted: if (Backend.ready) refresh()
}

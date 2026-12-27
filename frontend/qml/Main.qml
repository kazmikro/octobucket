// SPDX-License-Identifier: Apache-2.0
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

Kirigami.ApplicationWindow {
    id: root

    title: i18nc("@title:window", "Octobucket")
    width: Kirigami.Units.gridUnit * 72
    height: Kirigami.Units.gridUnit * 44
    minimumWidth: Kirigami.Units.gridUnit * 36
    minimumHeight: Kirigami.Units.gridUnit * 24

    // Set once the application may exit: closing the window asks quitGuard
    // first.
    property bool quitAllowed: false

    onClosing: close => {
        if (quitAllowed)
            return
        close.accepted = false
        quitGuard.request()
    }

    function quitNow() {
        quitAllowed = true
        Qt.quit()
    }

    // Opens the connection editor; connectionId "" creates a new connection.
    function editConnection(connectionId) {
        const editor = pageStack.layers.push(Qt.resolvedUrl("ConnectionPage.qml"), { connectionId: connectionId || "" })
        // The open view may show the old storage under the same id.
        editor.edited.connect(id => browser.closeConnection(id))
    }

    // Sync jobs; preset {source?, dest?} opens a prefilled "New Job" dialog.
    function showSync(preset) {
        pageStack.layers.push(Qt.resolvedUrl("SyncPage.qml"), { preset: preset || null })
    }

    // tab: one of BucketSettingsPage's tab ids, or none for the first tab.
    function showBucketSettings(connectionId, bucket, tab) {
        const props = { connectionId: connectionId, bucket: bucket }
        if (tab)
            props.currentTab = tab
        pageStack.layers.push(Qt.resolvedUrl("BucketSettingsPage.qml"), props)
    }

    function showBucketEncryption(connectionId, bucket) {
        pageStack.layers.push(Qt.resolvedUrl("BucketSettingsPage.qml"),
                              { connectionId: connectionId, bucket: bucket, currentTab: "sseC" })
    }

    function showTransfers() {
        pageStack.layers.push(Qt.resolvedUrl("TransfersPage.qml"))
    }

    function showKeys() {
        pageStack.layers.push(Qt.resolvedUrl("KeysPage.qml"))
    }

    function showSettings() {
        pageStack.layers.push(Qt.resolvedUrl("SettingsPage.qml"))
    }

    // The backend decides whether the trigger locks (lock.trigger).
    function lockTrigger(trigger) {
        if (Backend.ready && !Backend.locked && AppLock.enabled)
            Api.lockTrigger({ trigger: trigger }, () => {})
    }

    onVisibilityChanged: visibility => {
        if (visibility === Window.Minimized)
            lockTrigger("minimized")
    }

    // The main menu, dropped from the button that opens it (the header's).
    function showAppMenu(button) {
        appMenu.popup(button, 0, button.height)
        appMenu.x = button.width - appMenu.width
    }

    // Children of the window rather than of the menu: their shortcuts work
    // while the menu is closed.
    readonly property list<QtObject> appActions: [
        Kirigami.Action {
            id: addConnectionAction
            enabled: !Backend.locked
            text: i18nc("@action:inmenu", "Add Connection…")
            icon.name: "list-add"
            onTriggered: root.editConnection("")
        },
        Kirigami.Action {
            id: syncAction
            enabled: !Backend.locked
            text: i18nc("@action:inmenu", "Synchronization")
            icon.name: "folder-sync"
            shortcut: "Ctrl+Shift+S"
            onTriggered: root.showSync(null)
        },
        Kirigami.Action {
            id: transfersAction
            enabled: !Backend.locked
            text: i18nc("@action:inmenu", "Transfers")
            icon.name: "folder-download"
            onTriggered: root.showTransfers()
        },
        Kirigami.Action {
            id: keysAction
            enabled: !Backend.locked
            text: i18nc("@action:inmenu", "Encryption Keys")
            icon.name: "dialog-password"
            onTriggered: root.showKeys()
        },
        Kirigami.Action {
            id: settingsAction
            objectName: "settingsAction"
            text: i18nc("@action:inmenu", "Settings…")
            icon.name: "configure"
            shortcut: StandardKey.Preferences
            enabled: !Backend.locked
            onTriggered: root.showSettings()
        },
        Kirigami.Action {
            id: lockAction
            objectName: "lockAction"
            text: i18nc("@action:inmenu", "Lock")
            icon.name: "object-locked"
            shortcut: "Ctrl+L"
            visible: AppLock.enabled
            enabled: AppLock.enabled && Backend.ready && !Backend.locked
            onTriggered: Api.lockLock({}, () => {})
        },
        Kirigami.Action {
            id: restartAction
            text: i18nc("@action:inmenu", "Restart Backend")
            icon.name: "view-refresh"
            onTriggered: Backend.restart()
        },
        Kirigami.Action {
            id: aboutAction
            objectName: "aboutAction"
            text: i18nc("@action:inmenu", "About Octobucket")
            icon.name: "help-about"
            onTriggered: root.pageStack.layers.push(Qt.resolvedUrl("AboutPage.qml"))
        },
        Kirigami.Action {
            id: quitAction
            text: i18nc("@action:inmenu", "Quit")
            icon.name: "application-exit"
            shortcut: StandardKey.Quit
            onTriggered: quitGuard.request()
        }
    ]

    QQC2.Menu {
        id: appMenu
        objectName: "appMenu"
        // Breeze leaves no room for the shortcuts in a menu as wide as its longest text.
        width: Math.max(implicitWidth, Kirigami.Units.gridUnit * 16)

        QQC2.MenuItem { action: addConnectionAction }
        QQC2.MenuItem { action: syncAction }
        QQC2.MenuItem { action: transfersAction }
        QQC2.MenuItem { action: keysAction }
        QQC2.MenuItem { action: settingsAction }
        QQC2.MenuSeparator {}
        QQC2.MenuItem { action: lockAction; visible: lockAction.visible; height: visible ? implicitHeight : 0 }
        QQC2.MenuItem { action: restartAction }
        QQC2.MenuItem { action: aboutAction }
        QQC2.MenuItem { action: quitAction }
    }

    pageStack.initialPage: BrowserPage { id: browser; objectName: "browserPage" }
    pageStack.columnView.columnResizeMode: Kirigami.ColumnView.SingleColumn
    // Nothing of the pages is drawn (or read out) under the lock screen.
    pageStack.visible: !Backend.locked

    LockScreen {
        id: lockScreen
        onQuitRequested: quitGuard.request()
    }

    IdleWatcher {
        minutes: AppLock.enabled && !Backend.locked ? AppLock.idleMinutes : 0
        onIdle: root.lockTrigger("idle")
    }

    QuitGuard {
        id: quitGuard
        onQuitReady: root.quitNow()
    }

    // Without a backend there is nothing to work with: the only way out is to quit.
    AppDialog {
        id: startupFailureDialog
        objectName: "startupFailureDialog"
        readonly property string code: Backend.startupFailure

        onCodeChanged: if (code !== "") open()
        Component.onCompleted: if (code !== "") open()

        title: i18nc("@title:dialog", "Octobucket Cannot Start")
        preferredWidth: Kirigami.Units.gridUnit * 26
        closePolicy: QQC2.Popup.NoAutoClose
        showCloseButton: false
        showCancel: false
        primaryAction: Kirigami.Action {
            text: i18nc("@action:button", "Quit")
            icon.name: "application-exit"
            onTriggered: root.quitNow()
        }

        ColumnLayout {
            QQC2.Label {
                objectName: "startupFailureText"
                text: BackendTexts.startupFailure(startupFailureDialog.code) || Backend.lastError
                wrapMode: Text.Wrap
                lineHeight: 1.15
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
        }
    }
}

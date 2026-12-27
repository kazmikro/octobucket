// SPDX-License-Identifier: Apache-2.0
// Covers the whole window while Backend.locked: above every other popup, so a
// dialog left open shows nothing either. Unlocking is the system's dialog
// (lock.unlock); when the system cannot ask, the lock can be turned off.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

QQC2.Popup {
    id: lockScreen
    objectName: "lockScreen"

    signal quitRequested()

    property int unlockCall: 0
    readonly property bool unlocking: unlockCall !== 0
    property string error: ""
    // The way to unlock is gone (lock.profile), or the last try found no
    // dialog: lock.disable is allowed then.
    property bool cannotUnlock: false
    property string cannotUnlockText: ""

    parent: QQC2.Overlay.overlay
    x: 0
    y: 0
    width: parent ? parent.width : 0
    height: parent ? parent.height : 0
    z: 1000
    modal: true
    focus: true
    closePolicy: QQC2.Popup.NoAutoClose
    padding: 0
    visible: Backend.locked

    onOpened: {
        error = ""
        cannotUnlock = false
        AppLock.refreshProfile((p, err) => {
            if (err || !p || p.unlock.status === "available")
                return
            lockScreen.cannotUnlock = true
            lockScreen.cannotUnlockText = BackendTexts.lockReason(p.unlock.reason)
        })
        unlockButton.forceActiveFocus()
    }
    onClosed: {
        if (unlocking)
            Backend.cancel(unlockCall)
        unlockCall = 0
    }

    function unlock() {
        if (unlocking)
            return
        error = ""
        unlockCall = Api.lockUnlock({}, (r, err) => {
            unlockCall = 0
            if (!err)
                return
            if (err.kind === "canceled")
                return
            error = BackendTexts.errorText(err)
            if (err.detail === "lockUnavailable") {
                cannotUnlock = true
                cannotUnlockText = error
            }
        })
    }

    function turnOff() {
        Api.lockDisable({}, (r, err) => {
            if (err)
                cannotUnlockText = BackendTexts.errorText(err)
            else
                AppLock.apply(r)
        })
    }

    QQC2.Overlay.modal: Rectangle {
        color: Kirigami.Theme.backgroundColor
    }

    background: Rectangle {
        Kirigami.Theme.colorSet: Kirigami.Theme.Window
        Kirigami.Theme.inherit: false
        color: Kirigami.Theme.backgroundColor
    }

    contentItem: Item {
        Keys.onReturnPressed: lockScreen.unlock()
        Keys.onEnterPressed: lockScreen.unlock()

        ColumnLayout {
            anchors.centerIn: parent
            width: Math.min(parent.width - 2 * Tokens.spacingHuge, Tokens.px(420))
            spacing: Tokens.spacingLarge

            Kirigami.Icon {
                source: "object-locked"
                implicitWidth: Tokens.px(64)
                implicitHeight: Tokens.px(64)
                Layout.alignment: Qt.AlignHCenter
            }
            QQC2.Label {
                text: i18nc("@title", "Octobucket Is Locked")
                font: Tokens.headingLargeFont
                horizontalAlignment: Text.AlignHCenter
                wrapMode: Text.Wrap
                Layout.fillWidth: true
                Accessible.role: Accessible.Heading
            }
            QQC2.Label {
                text: i18n("Your connections and files are hidden. Unlock with the password of your user account.")
                color: Tokens.secondaryText(Kirigami.Theme)
                horizontalAlignment: Text.AlignHCenter
                wrapMode: Text.Wrap
                Layout.fillWidth: true
            }
            AccentButton {
                id: unlockButton
                objectName: "unlockButton"
                text: lockScreen.unlocking ? i18nc("@action:button", "Waiting for the System…")
                                           : i18nc("@action:button", "Unlock…")
                icon.name: "object-unlocked"
                enabled: !lockScreen.unlocking
                Layout.alignment: Qt.AlignHCenter
                onClicked: lockScreen.unlock()
            }
            MessageBanner {
                objectName: "lockError"
                visible: lockScreen.error !== "" && !lockScreen.cannotUnlock
                tone: "negative"
                text: lockScreen.error
                Layout.fillWidth: true
            }
            MessageBanner {
                objectName: "lockUnavailable"
                visible: lockScreen.cannotUnlock
                tone: "warning"
                title: i18n("The system cannot check your password")
                text: lockScreen.cannotUnlockText
                Layout.fillWidth: true

                QQC2.Button {
                    objectName: "turnLockOff"
                    text: i18nc("@action:button", "Turn the Lock Off")
                    icon.name: "object-unlocked"
                    onClicked: lockScreen.turnOff()
                }
            }
            QQC2.Button {
                text: i18nc("@action:button", "Quit")
                icon.name: "application-exit"
                flat: true
                Layout.alignment: Qt.AlignHCenter
                onClicked: lockScreen.quitRequested()
            }
        }
    }
}

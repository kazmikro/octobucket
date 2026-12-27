// SPDX-License-Identifier: Apache-2.0
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

AppDialog {
    id: dialog

    property string connectionId
    signal created(string name)
    signal listStale()

    // No bucket yet: the provider's matrix.
    readonly property var profile: Profiles.get(connectionId, "")
    readonly property bool lockAvailable: Profiles.available(profile, "objectLock")

    // The problem bucket.checkName found with the name ("" = none or not checked yet).
    property string nameError: ""
    property var nameErrorParams: ({})
    property string serverError: ""
    property bool busy: false

    title: i18nc("@title:dialog", "New Bucket")
    preferredWidth: Kirigami.Units.gridUnit * 26
    primaryAction: Kirigami.Action {
        text: i18nc("@action:button", "Create")
        enabled: nameField.text !== "" && dialog.nameError === "" && !dialog.busy
        onTriggered: dialog.submit()
    }

    onOpened: {
        nameField.text = ""
        nameError = ""
        lockBox.checked = false
        serverError = ""
        busy = false
        nameField.forceActiveFocus()
    }

    function checkName() {
        const name = nameField.text
        if (name === "") {
            nameError = ""
            return
        }
        Api.bucketCheckName({ connectionId: connectionId, name: name }, (r, err) => {
            if (name !== nameField.text)
                return
            nameError = err ? "" : (r.reason || "")
            nameErrorParams = err ? ({}) : (r.params || ({}))
        })
    }

    Timer {
        id: checkTimer
        interval: 250
        onTriggered: dialog.checkName()
    }

    function submit() {
        if (nameField.text === "" || nameError !== "" || busy)
            return
        busy = true
        serverError = ""
        Api.bucketCreate({ connectionId: connectionId, name: nameField.text, objectLock: lockAvailable && lockBox.checked }, (result, error) => {
            busy = false
            if (error) {
                const known = BackendTexts.detail(error.detail, error.params)
                serverError = known !== "" ? known
                            : error.kind === "conflict" ? i18n("A bucket with this name already exists (bucket names are global on most providers).")
                            : error.message
                if (error.kind === "conflict")
                    dialog.listStale() // the bucket of that name may be one the list does not show yet
                return
            }
            dialog.created(nameField.text)
            dialog.close()
        })
    }

    ColumnLayout {
        spacing: Tokens.px(14)

        ColumnLayout {
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true

            QQC2.Label {
                text: i18nc("@label:textbox", "Name")
                font.weight: Font.Medium
            }
            QQC2.TextField {
                id: nameField
                objectName: "bucketNameField"
                placeholderText: "my-bucket"
                font: Tokens.monoFont
                implicitHeight: Tokens.controlHeightLarge
                Layout.fillWidth: true
                onAccepted: dialog.submit()
                onTextChanged: {
                    dialog.nameError = ""
                    checkTimer.restart()
                }
            }
            HintLabel {
                objectName: "bucketNameError"
                visible: dialog.nameError !== ""
                color: Tokens.toneText(Kirigami.Theme, "negative")
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                text: BackendTexts.detail(dialog.nameError, dialog.nameErrorParams)
            }
        }

        OptionCard {
            id: lockBox
            objectName: "objectLockBox"
            visible: dialog.lockAvailable
            checkable: true
            indicatorKind: "check"
            title: i18nc("@option:check", "Enable Object Lock")
            description: i18n("Lets you forbid deleting objects for a set period. It can only be chosen now, when the bucket is created.")
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
        MessageBanner {
            visible: lockBox.visible && lockBox.checked
            tone: "warning"
            text: i18n("Object Lock also enables versioning permanently. It cannot be turned off later.")
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }

        // In the body, not the footer: there it shared a row with the buttons and
        // wrapped a word per line.
        MessageBanner {
            objectName: "bucketCreateError"
            Layout.fillWidth: true
            // tiny preferred width: the message wraps instead of widening the dialog
            Layout.preferredWidth: 1
            visible: dialog.serverError !== ""
            tone: "negative"
            text: dialog.serverError
        }
    }
}

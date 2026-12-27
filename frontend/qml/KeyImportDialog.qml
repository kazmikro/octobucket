// SPDX-License-Identifier: Apache-2.0
// Imports an SSE-C key the user already has. This is the only place key
// material is typed; afterwards the key is known by its name. The backend
// judges the name and the key as the user types (key.check: encoding, bits,
// fingerprint, problems); this dialog only shows its answer.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Dialogs
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

AppDialog {
    id: dialog

    signal imported(var key)

    // Set by openFor: offers to make the new key a default of this bucket.
    property string assignConnectionId: ""
    property string assignBucket: ""
    property string assignLabel: ""

    property string serverError: ""
    property bool busy: false

    // The answer of key.check for the texts as they are now (null while
    // the check is pending), and which fields the user has touched: a
    // problem shows under its field once it holds a value or was changed.
    property var inspection: null
    property bool nameTouched: false
    property bool keyTouched: false
    readonly property bool checked: inspection !== null
    readonly property var nameProblem: problemOf("name")
    readonly property var keyProblem: problemOf("key")
    readonly property bool valid: checked && inspection.problems.length === 0 && haveCopy.checked

    function problemOf(field) {
        return checked ? (inspection.problems.find(p => p.field === field) || null) : null
    }

    title: i18nc("@title:dialog", "Import Encryption Key")
    preferredWidth: Kirigami.Units.gridUnit * 30
    primaryAction: Kirigami.Action {
        text: i18nc("@action:button", "Import")
        enabled: dialog.valid && !dialog.busy
        onTriggered: dialog.submit()
    }

    // Opened from the settings of a bucket.
    function openFor(connectionId, bucket, label) {
        assignConnectionId = connectionId
        assignBucket = bucket
        assignLabel = label
        open()
    }

    onOpened: {
        nameField.text = ""
        keyField.text = ""
        haveCopy.checked = false
        assignKey.checked = false
        serverError = ""
        busy = false
        nameTouched = false
        keyTouched = false
        check()
        nameField.forceActiveFocus()
    }
    onClosed: {
        keyField.text = ""
        assignConnectionId = ""
        assignBucket = ""
    }

    function check() {
        const name = nameField.text
        const key = keyField.text
        Api.keyCheck({ name: name, key: key }, (r, err) => {
            if (name !== nameField.text || key !== keyField.text)
                return
            inspection = err ? null : r
        })
    }

    Timer {
        id: checkTimer
        interval: 250
        onTriggered: dialog.check()
    }

    function changed() {
        inspection = null
        serverError = ""
        checkTimer.restart()
    }

    function submit() {
        if (!valid || busy)
            return
        busy = true
        Api.keyImport({ name: nameField.text.trim(), key: keyField.text }, (key, error) => {
            if (error) {
                busy = false
                serverError = BackendTexts.errorText(error)
                return
            }
            if (assignConnectionId === "" || !assignKey.checked) {
                finish(key)
                return
            }
            assign(key)
        })
    }

    function assign(key) {
        Api.keySetDefault({ connectionId: assignConnectionId, bucket: assignBucket, keyId: key.id }, (r, err) => {
            if (err)
                serverError = BackendTexts.errorText(err)
            finish(key)
        })
    }

    function finish(key) {
        busy = false
        dialog.imported(key)
        if (serverError === "")
            dialog.close()
    }

    ColumnLayout {
        spacing: Tokens.spacingXLarge

        ColumnLayout {
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true
            QQC2.Label { text: i18nc("@label:textbox", "Name"); font.weight: Font.Medium }
            QQC2.TextField {
                id: nameField
                objectName: "keyNameField"
                Layout.fillWidth: true
                implicitHeight: Tokens.controlHeightLarge
                placeholderText: i18nc("@info:placeholder", "For example, Backups 2026")
                onTextChanged: {
                    dialog.nameTouched = true
                    dialog.changed()
                }
            }
            HintLabel {
                objectName: "keyNameProblem"
                visible: dialog.nameProblem !== null && (dialog.nameTouched || nameField.text !== "")
                text: dialog.nameProblem ? BackendTexts.detail(dialog.nameProblem.reason, dialog.nameProblem.params) : ""
                color: Tokens.toneText(Kirigami.Theme, "negative")
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
        }

        ColumnLayout {
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true
            QQC2.Label { text: i18nc("@label:textbox", "Key"); font.weight: Font.Medium }
            RowLayout {
                spacing: Tokens.spacing
                Kirigami.PasswordField {
                    id: keyField
                    objectName: "keyMaterialField"
                    Layout.fillWidth: true
                    implicitHeight: Tokens.controlHeightLarge
                    font: Tokens.monoFont
                    onAccepted: dialog.submit()
                    onTextChanged: {
                        dialog.keyTouched = true
                        dialog.changed()
                    }
                }
                QQC2.Button {
                    objectName: "keyFromFile"
                    text: i18nc("@action:button", "From File…")
                    icon.name: "document-open"
                    implicitHeight: Tokens.controlHeightLarge
                    onClicked: keyFileDialog.open()
                }
            }
            HintLabel {
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                text: i18n("256 bits as base64 (44 characters) or hex (64 characters). Spaces and line breaks are ignored.")
            }

            MessageBanner {
                objectName: "keyRecognized"
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                visible: dialog.checked && dialog.inspection.fingerprint !== undefined && dialog.keyProblem === null
                tone: "positive"
                textFormat: Text.PlainText
                text: visible ? i18nc("%1 encoding, %2 bits, %3 fingerprint",
                                      "Recognized: %1 · %2 bits. Fingerprint %3 — compare it with the note in your password manager.",
                                      dialog.inspection.format, dialog.inspection.bits,
                                      Format.fingerprint(dialog.inspection.fingerprint))
                              : ""
            }
            MessageBanner {
                objectName: "keyProblem"
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                visible: dialog.keyProblem !== null && (dialog.keyTouched || keyField.text !== "")
                tone: "negative"
                textFormat: Text.PlainText
                text: dialog.keyProblem ? BackendTexts.detail(dialog.keyProblem.reason, dialog.keyProblem.params) : ""
            }
        }

        OptionCard {
            id: assignKey
            objectName: "assignKey"
            visible: dialog.assignConnectionId !== ""
            checkable: true
            indicatorKind: "check"
            compact: true
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            title: i18nc("@option:check %1 connection › bucket", "Use at once as the key of %1: new uploads are encrypted with it",
                         dialog.assignLabel)
        }

        OptionCard {
            id: haveCopy
            objectName: "keyHaveCopy"
            checkable: true
            indicatorKind: "check"
            compact: true
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            title: i18nc("@option:check", "I have a copy of this key outside this computer. The key is saved in the system keyring; the provider keeps no copy, and without the key the objects encrypted with it cannot be read.")
        }

        MessageBanner {
            objectName: "keyImportError"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.serverError !== ""
            tone: "negative"
            text: dialog.serverError
        }
    }

    FileDialog {
        id: keyFileDialog
        title: i18nc("@title:window", "Key File")
        onAccepted: {
            const text = KeyInspector.readKeyFile(selectedFile)
            if (text === "")
                dialog.serverError = i18n("This file does not hold a key: it is too large or cannot be read.")
            else
                keyField.text = text
        }
    }
}

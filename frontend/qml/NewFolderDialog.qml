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
    property string bucket
    property string parentPrefix
    signal created(string key)

    property string serverError: ""
    // What object.checkFolderName found for the name as it is now.
    property string problemCode: ""
    property bool checked: false
    readonly property bool valid: nameField.text !== "" && checked && problemCode === ""

    title: i18nc("@title:dialog", "New Folder")
    preferredWidth: Kirigami.Units.gridUnit * 26
    primaryAction: Kirigami.Action {
        objectName: "createFolder"
        text: i18nc("@action:button", "Create")
        enabled: dialog.valid
        onTriggered: dialog.submit()
    }

    onOpened: {
        nameField.text = ""
        serverError = ""
        nameField.forceActiveFocus()
    }

    function params() {
        return { connectionId: connectionId, bucket: bucket, prefix: parentPrefix, name: nameField.text }
    }

    // The backend judges the name as it would on creating the folder.
    function check() {
        const name = nameField.text
        if (name === "") {
            problemCode = ""
            checked = false
            return
        }
        Api.objectCheckFolderName(params(), (r, err) => {
            if (name !== nameField.text)
                return
            problemCode = err ? "" : (r.reason || "")
            checked = !err
        })
    }

    Timer {
        id: checkTimer
        interval: 250
        onTriggered: dialog.check()
    }

    function submit() {
        if (!valid)
            return
        Api.objectCreateFolder(params(), (result, error) => {
            if (error) {
                serverError = BackendTexts.errorText(error)
                return
            }
            dialog.created(result.key)
            dialog.close()
        })
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        ColumnLayout {
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true

            QQC2.Label {
                text: i18n("Create a folder in “%1”:", dialog.parentPrefix || dialog.bucket)
                font.weight: Font.Medium
                wrapMode: Text.Wrap
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
            QQC2.TextField {
                id: nameField
                objectName: "folderNameField"
                Layout.fillWidth: true
                implicitHeight: Tokens.controlHeightLarge
                font: Tokens.monoFont
                placeholderText: i18nc("@info:placeholder", "Folder name")
                onAccepted: dialog.submit()
                onTextChanged: {
                    dialog.checked = false
                    dialog.serverError = ""
                    checkTimer.restart()
                }
            }
            HintLabel {
                objectName: "folderNameProblem"
                visible: dialog.problemCode !== "" && nameField.text !== ""
                text: BackendTexts.detail(dialog.problemCode)
                color: Tokens.toneText(Kirigami.Theme, "negative")
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
            HintLabel {
                visible: dialog.serverError !== ""
                text: dialog.serverError
                color: Tokens.toneText(Kirigami.Theme, "negative")
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
        }
        HintLabel {
            text: i18n("S3 has no real folders: this creates an empty “folder/” marker object.")
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
    }
}

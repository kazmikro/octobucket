// SPDX-License-Identifier: Apache-2.0
// A list of keys to show together (object.list list): the backend reads the
// lines and judges them, the dialog only shows its verdict.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

AppDialog {
    id: dialog

    // The list on show when the dialog opens (to edit it again).
    property string initialText: ""
    signal listChosen(string list)

    // What object.checkList found for the text as it is now.
    property string problemCode: ""
    property var problemParams: ({})
    property bool checked: false
    readonly property bool valid: checked && problemCode === ""

    title: i18nc("@title:dialog", "Find by List")
    preferredWidth: Kirigami.Units.gridUnit * 30
    primaryAction: Kirigami.Action {
        objectName: "findByListShow"
        text: i18nc("@action:button", "Show")
        enabled: dialog.valid
        onTriggered: dialog.submit()
    }

    onOpened: {
        listField.text = initialText
        check()
        listField.forceActiveFocus()
    }

    function check() {
        const text = listField.text
        Api.objectCheckList({ list: text }, (r, err) => {
            if (text !== listField.text)
                return
            problemCode = err ? "" : (r.reason || "")
            problemParams = err ? {} : (r.params || {})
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
        dialog.listChosen(listField.text)
        dialog.close()
    }

    ColumnLayout {
        spacing: Tokens.spacingMedium

        QQC2.Label {
            text: i18n("Keys from the top of the bucket, one per line:")
            font.weight: Font.Medium
            wrapMode: Text.Wrap
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
        QQC2.ScrollView {
            Layout.fillWidth: true
            Layout.preferredHeight: Tokens.px(200)
            QQC2.TextArea {
                id: listField
                objectName: "keyListField"
                font: Tokens.monoFont
                wrapMode: TextEdit.NoWrap
                placeholderText: "reports/2026/q1.pdf\nphotos/2024/\ninvoice-2026-*"
                onTextChanged: {
                    dialog.checked = false
                    checkTimer.restart()
                }
            }
        }
        HintLabel {
            objectName: "keyListProblem"
            visible: dialog.problemCode !== "" && listField.text.trim() !== ""
            text: BackendTexts.detail(dialog.problemCode, dialog.problemParams)
            color: Tokens.toneText(Kirigami.Theme, "negative")
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
        HintLabel {
            text: i18n("A line ending in * finds every key that begins so, a line ending in / everything in that folder. Select the objects found to download them.")
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
    }
}

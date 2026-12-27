// SPDX-License-Identifier: Apache-2.0
// Confirmation of a destructive action inside a panel (bordered banner) with
// the interface of DangerConfirm. With confirmText set, the action is only
// enabled once the user types it exactly (case-sensitive).
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts

MessageBanner {
    id: confirm

    property string message
    property string confirmText: ""
    property string actionText: i18nc("@action:button", "Delete")
    property bool opened: false
    readonly property bool canConfirm: confirmText === "" || typed.text === confirmText

    signal aboutToShow()
    signal confirmed()

    function open() {
        aboutToShow()
        typed.text = ""
        opened = true
        if (confirmText !== "")
            typed.forceActiveFocus()
    }
    function close() {
        opened = false
    }

    visible: opened
    tone: "negative"
    bordered: true
    text: message
    iconName: "dialog-warning"
    topPadding: Tokens.optionPaddingH
    bottomPadding: Tokens.optionPaddingH
    Keys.onEscapePressed: close()

    function accept() {
        if (!canConfirm)
            return
        close()
        confirmed()
    }

    ColumnLayout {
        visible: confirm.confirmText !== ""
        spacing: Tokens.spacingSmall
        Layout.fillWidth: true
        HintLabel {
            text: i18n("Type <b>%1</b> to confirm:", confirm.confirmText)
            textFormat: Text.StyledText
            Layout.fillWidth: true
        }
        QQC2.TextField {
            id: typed
            objectName: "confirmField"
            Layout.fillWidth: true
            implicitHeight: Tokens.controlHeight
            font: Tokens.monoFont
            onAccepted: confirm.accept()
        }
    }
    GridLayout {
        id: buttons
        readonly property bool stacked: width < cancelButton.implicitWidth + actionButton.implicitWidth + columnSpacing
        columns: stacked ? 1 : 3
        columnSpacing: Tokens.spacing
        rowSpacing: Tokens.spacingSmall
        Layout.fillWidth: true
        // Without it the buttons' fixed widths become the banner's minimum
        // width and, in a narrow panel, push the whole banner content past its
        // border; with it the row gets the available width and stacks instead.
        Layout.minimumWidth: 0
        Item {
            visible: !buttons.stacked
            Layout.fillWidth: true
        }
        QQC2.Button {
            id: cancelButton
            text: i18nc("@action:button", "Cancel")
            implicitHeight: Tokens.controlHeight
            Layout.fillWidth: buttons.stacked
            onClicked: confirm.close()
        }
        AccentButton {
            id: actionButton
            kind: "destructive"
            text: confirm.actionText
            enabled: confirm.canConfirm
            Layout.fillWidth: buttons.stacked
            onClicked: confirm.accept()
        }
    }
}

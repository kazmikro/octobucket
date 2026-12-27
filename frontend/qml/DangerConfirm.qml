// SPDX-License-Identifier: Apache-2.0
// Confirmation for destructive actions. With confirmText set, the action is
// only enabled once the user types it exactly (case-sensitive).
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

AppDialog {
    id: dialog

    property string message
    property string confirmText: ""
    property string actionText: i18nc("@action:button", "Delete")
    property string progressText: ""
    // Leave the dialog open after confirmed() (the handler closes it when done).
    property bool keepOpenOnConfirm: false
    property bool busy: false
    readonly property bool canConfirm: !busy && (confirmText === "" || typed.text === confirmText)

    signal confirmed()

    preferredWidth: Kirigami.Units.gridUnit * 26
    closePolicy: busy ? QQC2.Popup.NoAutoClose : QQC2.Popup.CloseOnEscape | QQC2.Popup.CloseOnPressOutside
    destructive: true
    cancelEnabled: !busy
    primaryAction: Kirigami.Action {
        id: confirmButton
        text: dialog.actionText
        enabled: dialog.canConfirm
        onTriggered: {
            dialog.confirmed()
            if (!dialog.keepOpenOnConfirm)
                dialog.close()
        }
    }

    onOpened: {
        typed.text = ""
        busy = false
        if (confirmText !== "")
            typed.forceActiveFocus()
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        QQC2.Label {
            text: dialog.message
            wrapMode: Text.Wrap
            lineHeight: 1.15
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }

        ColumnLayout {
            visible: dialog.confirmText !== ""
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true

            QQC2.Label {
                text: i18n("Type <b>%1</b> to confirm:", dialog.confirmText)
                textFormat: Text.StyledText
                font.weight: Font.Medium
                wrapMode: Text.Wrap
                Layout.fillWidth: true
            }
            QQC2.TextField {
                id: typed
                objectName: "confirmField"
                enabled: !dialog.busy
                Layout.fillWidth: true
                implicitHeight: Tokens.controlHeightLarge
                font: Tokens.monoFont
                onAccepted: if (dialog.canConfirm) confirmButton.trigger()
            }
        }

        RowLayout {
            visible: dialog.busy
            QQC2.BusyIndicator { running: dialog.busy; implicitHeight: Kirigami.Units.gridUnit * 1.5 }
            QQC2.Label { text: dialog.progressText }
        }
    }
}

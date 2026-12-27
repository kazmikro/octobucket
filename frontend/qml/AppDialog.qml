// SPDX-License-Identifier: Apache-2.0
// Dialog frame of the mockup: title over a separator, padded body, grey
// footer with [leading actions] [note] … [Cancel] [secondary] [primary].
// standardButtons and customFooterActions of Kirigami.Dialog are not shown:
// use the action properties below.
pragma ComponentBehavior: Bound
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

Kirigami.Dialog {
    id: dialog

    // The filled main button (rightmost).
    property Kirigami.Action primaryAction: null
    // Draws the main button red: deletes, overwrites, stops.
    property bool destructive: false
    // Plain buttons between Cancel and the main button.
    property list<Kirigami.Action> secondaryActions
    // Plain buttons at the left edge of the footer.
    property list<Kirigami.Action> leadingActions
    property string footerNote: ""
    property bool showCancel: true
    property bool cancelEnabled: true
    property string cancelText: i18nc("@action:button", "Cancel")
    property int buttonHeight: Tokens.controlHeightLarge

    topPadding: Tokens.dialogPaddingV
    bottomPadding: Tokens.dialogPaddingV
    leftPadding: Tokens.dialogPaddingH + __borderWidth
    rightPadding: Tokens.dialogPaddingH + __borderWidth

    header: QQC2.Control {
        leftPadding: Tokens.dialogPaddingH
        rightPadding: dialog.showCloseButton ? Tokens.spacing : Tokens.dialogPaddingH
        topPadding: dialog.showCloseButton ? Tokens.spacingSmall : Tokens.px(14)
        bottomPadding: topPadding + 1

        background: Item {
            Kirigami.Separator {
                anchors.left: parent.left
                anchors.right: parent.right
                anchors.bottom: parent.bottom
            }
        }

        contentItem: RowLayout {
            spacing: Tokens.spacing
            QQC2.Label {
                text: dialog.title
                font: Tokens.pageTitleFont
                elide: Text.ElideRight
                Layout.fillWidth: true
                Accessible.role: Accessible.Heading
            }
            QQC2.ToolButton {
                visible: dialog.showCloseButton
                enabled: dialog.cancelEnabled
                icon.name: "window-close-symbolic"
                display: QQC2.AbstractButton.IconOnly
                text: i18nc("@action:button", "Close")
                implicitWidth: Tokens.controlHeightLarge
                implicitHeight: Tokens.controlHeightLarge
                onClicked: dialog.reject()
            }
        }
    }

    footer: FooterBar {
        radius: Math.max(0, Kirigami.Units.cornerRadius - 1)
        leftInset: dialog.__borderWidth
        rightInset: dialog.__borderWidth
        bottomInset: dialog.__borderWidth
        note: dialog.footerNote
        enabled: dialog.opened

        leading: Repeater {
            model: dialog.leadingActions
            delegate: QQC2.Button {
                required property Kirigami.Action modelData
                action: modelData
                visible: modelData.visible !== false
                implicitHeight: dialog.buttonHeight
            }
        }

        QQC2.Button {
            objectName: "dialogCancel"
            visible: dialog.showCancel
            enabled: dialog.cancelEnabled
            text: dialog.cancelText
            implicitHeight: dialog.buttonHeight
            onClicked: dialog.reject()
        }
        Repeater {
            model: dialog.secondaryActions
            delegate: QQC2.Button {
                required property Kirigami.Action modelData
                action: modelData
                visible: modelData.visible !== false
                implicitHeight: dialog.buttonHeight
            }
        }
        AccentButton {
            objectName: "dialogPrimary"
            visible: dialog.primaryAction !== null && dialog.primaryAction.visible !== false
            action: dialog.primaryAction
            kind: dialog.destructive ? "destructive" : "primary"
            implicitHeight: dialog.buttonHeight
        }
    }
}

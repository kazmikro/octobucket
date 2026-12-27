// SPDX-License-Identifier: Apache-2.0
// Grey header of a sub-page: back button, title, "connection › bucket" line
// and actions on the right. Use as the page's header with
// globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

QQC2.Control {
    id: header

    property string title: ""
    // Path segments shown as "a › b"; detail is appended after " · ".
    property var path: []
    property string detail: ""
    readonly property string subtitle: {
        const p = Tokens.path(path)
        return p !== "" && detail !== "" ? p + " · " + detail : p + detail
    }
    property bool backVisible: true
    // Pops the layer the page was pushed on; set false to handle backRequested alone.
    property bool popLayerOnBack: true
    // Items on the right (a SegmentedControl, buttons).
    default property alias actions: trailing.data
    // Items before the back button (the main menu button).
    property alias leading: leadingRow.data

    signal backRequested()

    Kirigami.Theme.colorSet: Kirigami.Theme.Header
    Kirigami.Theme.inherit: false

    leftPadding: Tokens.pageMargin
    rightPadding: Tokens.pageMargin
    topPadding: Tokens.bannerPaddingV
    bottomPadding: Tokens.bannerPaddingV + 1

    background: Rectangle {
        color: header.Kirigami.Theme.backgroundColor
        Kirigami.Separator {
            anchors.left: parent.left
            anchors.right: parent.right
            anchors.bottom: parent.bottom
        }
    }

    contentItem: RowLayout {
        spacing: Tokens.spacingLarge

        RowLayout {
            id: leadingRow
            visible: children.length > 0
            spacing: Tokens.spacingSmall
        }
        QQC2.ToolButton {
            objectName: "pageBack"
            visible: header.backVisible
            icon.name: "go-previous"
            display: QQC2.AbstractButton.IconOnly
            text: i18nc("@action:button", "Back")
            implicitWidth: Tokens.controlHeightLarge
            implicitHeight: Tokens.controlHeightLarge
            QQC2.ToolTip.text: text
            QQC2.ToolTip.visible: hovered
            QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
            onClicked: {
                header.backRequested()
                if (header.popLayerOnBack && typeof applicationWindow === "function") {
                    const layers = applicationWindow().pageStack.layers
                    if (layers.depth > 1)
                        layers.pop()
                }
            }
        }
        ColumnLayout {
            Layout.fillWidth: true
            spacing: 0
            QQC2.Label {
                text: header.title
                font: Tokens.pageTitleFont
                elide: Text.ElideRight
                Layout.fillWidth: true
                Accessible.role: Accessible.Heading
            }
            HintLabel {
                visible: text !== ""
                text: header.subtitle
                wrapMode: Text.NoWrap
                elide: Text.ElideMiddle
                Layout.fillWidth: true
            }
        }
        RowLayout {
            id: trailing
            spacing: Tokens.spacing
        }
    }
}

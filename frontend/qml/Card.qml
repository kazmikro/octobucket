// SPDX-License-Identifier: Apache-2.0
// White bordered section of a page: optional title row with buttons on the
// right, the content, and an optional FooterBar strip at the bottom.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

QQC2.Control {
    id: card

    property string title: ""
    property string subtitle: ""
    // Items after the title (a Badge, a button): placed at the right.
    property alias headerItems: headerTrailing.data
    // A FooterBar (or anything) below the content, edge to edge.
    property Item footer: null
    property int contentSpacing: Tokens.cardSpacing
    default property alias content: body.data

    Kirigami.Theme.colorSet: Kirigami.Theme.View
    Kirigami.Theme.inherit: false

    leftPadding: 1
    rightPadding: 1
    topPadding: 1
    bottomPadding: 1

    background: Rectangle {
        radius: Tokens.radius
        color: card.Kirigami.Theme.backgroundColor
        border.width: 1
        border.color: Tokens.frameColor(card.Kirigami.Theme)
    }

    contentItem: ColumnLayout {
        spacing: 0

        ColumnLayout {
            Layout.fillWidth: true
            Layout.margins: Tokens.cardPadding - 1
            spacing: card.contentSpacing

            RowLayout {
                visible: card.title !== "" || headerTrailing.children.length > 0
                Layout.fillWidth: true
                spacing: Tokens.spacing

                ColumnLayout {
                    Layout.fillWidth: true
                    spacing: Tokens.spacingTiny
                    QQC2.Label {
                        visible: card.title !== ""
                        text: card.title
                        font: Tokens.cardTitleFont
                        wrapMode: Text.Wrap
                        Layout.fillWidth: true
                        Accessible.role: Accessible.Heading
                    }
                    HintLabel {
                        visible: card.subtitle !== ""
                        text: card.subtitle
                        Layout.fillWidth: true
                    }
                }
                RowLayout {
                    id: headerTrailing
                    spacing: Tokens.spacing
                    Layout.alignment: Qt.AlignTop
                }
            }

            ColumnLayout {
                id: body
                Layout.fillWidth: true
                spacing: card.contentSpacing
                visible: children.length > 0
            }
        }

        Item {
            id: footerSlot
            visible: card.footer !== null
            Layout.fillWidth: true
            implicitHeight: card.footer ? card.footer.implicitHeight : 0
            children: card.footer ? [card.footer] : []
            Binding {
                when: card.footer !== null
                target: card.footer
                property: "width"
                value: footerSlot.width
            }
        }
    }
}

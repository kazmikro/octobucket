// SPDX-License-Identifier: Apache-2.0
// Underlined tabs on a white strip, under a PageHeader (bucket settings) or a
// dialog title (job editor steps, with a summary line under each title).
// Controlled: set currentValue and change it in onActivated.
// Built on the templates, not TabBar/TabButton: the desktop style (QStyle)
// would draw its own tab frames, insets and labels under ours.
pragma ComponentBehavior: Bound
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Templates as T
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

T.Control {
    id: nav

    // [{value, text, subtitle?, enabled?, visible?, objectName?}]
    property var model: []
    property var currentValue
    // Tabs share the width equally (steps of a dialog) instead of hugging their text.
    property bool fillWidth: false
    property int sideMargin: Tokens.pageMargin

    signal activated(var value)

    readonly property var shown: model.filter(m => m && m.visible !== false)
    readonly property int currentIndex: shown.findIndex(m => m.value === currentValue)

    Kirigami.Theme.colorSet: Kirigami.Theme.View
    Kirigami.Theme.inherit: false
    Accessible.role: Accessible.PageTabList

    implicitWidth: implicitContentWidth + leftPadding + rightPadding
    implicitHeight: implicitContentHeight + topPadding + bottomPadding
    padding: 0
    leftPadding: sideMargin
    rightPadding: sideMargin
    spacing: fillWidth ? 0 : Tokens.spacingSmall

    background: Rectangle {
        color: nav.Kirigami.Theme.backgroundColor
        Rectangle {
            anchors.left: parent.left
            anchors.right: parent.right
            anchors.bottom: parent.bottom
            height: 1
            color: Tokens.separatorColor(nav.Kirigami.Theme)
        }
    }

    contentItem: RowLayout {
        spacing: nav.spacing

        Repeater {
            // A count, not the array: a tab keeps its identity while its subtitle changes.
            model: nav.model.length

            delegate: T.AbstractButton {
                id: tab

                required property int index
                readonly property var modelData: nav.model[index] || ({})
                readonly property bool current: modelData.value === nav.currentValue
                readonly property bool hasSubtitle: (modelData.subtitle || "") !== ""

                objectName: modelData.objectName || ""
                text: modelData.text || ""
                visible: modelData.visible !== false
                enabled: modelData.enabled !== false
                focusPolicy: Qt.StrongFocus
                hoverEnabled: true
                Layout.fillWidth: nav.fillWidth
                Layout.preferredWidth: nav.fillWidth ? 1 : implicitWidth
                Layout.fillHeight: true
                implicitWidth: implicitContentWidth + leftPadding + rightPadding
                implicitHeight: implicitContentHeight + topPadding + bottomPadding
                leftPadding: Tokens.spacingLarge
                rightPadding: Tokens.spacingLarge
                topPadding: hasSubtitle ? Tokens.spacing : Tokens.bannerPaddingV
                bottomPadding: topPadding + (hasSubtitle ? 3 : 2)

                Accessible.role: Accessible.PageTab
                Accessible.name: text
                Accessible.checkable: true
                Accessible.checked: current

                onClicked: if (!current) nav.activated(modelData.value)

                background: Item {
                    Rectangle {
                        anchors.fill: parent
                        visible: tab.hovered && !tab.current
                        color: Kirigami.ColorUtils.tintWithAlpha(tab.Kirigami.Theme.backgroundColor, tab.Kirigami.Theme.highlightColor, 0.06)
                    }
                    // On the strip's bottom line, covering it.
                    Rectangle {
                        visible: tab.current || tab.visualFocus
                        anchors.left: parent.left
                        anchors.right: parent.right
                        anchors.bottom: parent.bottom
                        height: tab.hasSubtitle ? 3 : 2
                        color: tab.current ? tab.Kirigami.Theme.highlightColor : tab.Kirigami.Theme.focusColor
                        opacity: tab.current ? 1 : 0.5
                    }
                }

                contentItem: ColumnLayout {
                    spacing: Tokens.spacingTiny
                    QQC2.Label {
                        text: tab.text
                        elide: Text.ElideRight
                        Layout.fillWidth: true
                        horizontalAlignment: tab.hasSubtitle ? Text.AlignLeft : Text.AlignHCenter
                        font.weight: tab.current || tab.hasSubtitle ? Font.DemiBold : Font.Normal
                        color: !tab.enabled ? tab.Kirigami.Theme.disabledTextColor
                             : tab.current && !tab.hasSubtitle ? Tokens.toneText(tab.Kirigami.Theme, "accent")
                             : tab.Kirigami.Theme.textColor
                    }
                    HintLabel {
                        visible: tab.hasSubtitle
                        text: tab.modelData.subtitle || ""
                        wrapMode: Text.NoWrap
                        elide: Text.ElideRight
                        Layout.fillWidth: true
                    }
                }
            }
        }
        Item {
            visible: !nav.fillWidth
            Layout.fillWidth: true
        }
    }
}

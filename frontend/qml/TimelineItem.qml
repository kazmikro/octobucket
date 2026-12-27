// SPDX-License-Identifier: Apache-2.0
// One entry of a vertical timeline: a dot (or a step number) joined to the
// next entry by a line, with the content on the right. Version history,
// "which key is used" chain.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

RowLayout {
    id: item

    property string tone: "neutral"
    property bool hollow: false
    // A number instead of the dot ("1", "2", …); "" = dot.
    property string step: ""
    // Highlights the step circle (the rule that applies).
    property bool active: false
    property bool last: false
    default property alias content: body.data

    spacing: Tokens.spacingLarge
    // The connecting line fills the entry's height; without this the fill
    // would propagate and stretch the entry in its parent layout.
    Layout.fillHeight: false

    ColumnLayout {
        Layout.fillHeight: true
        Layout.preferredWidth: item.step !== "" ? Tokens.px(22) : Tokens.px(16)
        spacing: 0

        StatusDot {
            visible: item.step === ""
            Layout.alignment: Qt.AlignHCenter | Qt.AlignTop
            Layout.topMargin: Tokens.spacingSmall
            size: Tokens.px(12)
            tone: item.tone
            hollow: item.hollow
        }
        Rectangle {
            visible: item.step !== ""
            Layout.alignment: Qt.AlignHCenter | Qt.AlignTop
            implicitWidth: Tokens.px(22)
            implicitHeight: implicitWidth
            radius: width / 2
            color: item.active ? Kirigami.Theme.highlightColor : Kirigami.Theme.backgroundColor
            border.width: item.active ? 0 : 1
            border.color: Tokens.frameColor(Kirigami.Theme)
            QQC2.Label {
                anchors.centerIn: parent
                text: item.step
                font: Tokens.captionFont
                color: item.active ? Kirigami.Theme.highlightedTextColor : Tokens.secondaryText(Kirigami.Theme)
            }
        }
        Rectangle {
            visible: !item.last
            Layout.alignment: Qt.AlignHCenter
            Layout.fillHeight: true
            Layout.minimumHeight: Tokens.spacingSmall
            implicitWidth: 2
            color: Tokens.frameColor(Kirigami.Theme)
        }
        // Keeps the dot at the top when there is no line below it.
        Item {
            visible: item.last
            Layout.fillHeight: true
        }
    }

    ColumnLayout {
        id: body
        Layout.fillWidth: true
        Layout.alignment: Qt.AlignTop
        Layout.bottomMargin: item.last ? 0 : Tokens.px(14)
        spacing: Tokens.spacingSmall
    }
}

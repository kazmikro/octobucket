// SPDX-License-Identifier: Apache-2.0
// Small tinted pill: state ("Current", "Delete marker"), version tags, plan counters.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

Rectangle {
    id: badge

    property alias text: label.text
    // "neutral" | "info" | "accent" | "positive" | "warning" | "negative"
    property string tone: "neutral"
    property string iconName: ""
    // Only a border, no fill: for "not known yet" states.
    property bool outlined: false
    // 11 px semibold tag; false gives the 12 px medium chip of the mockup.
    property bool small: true
    readonly property color toneColor: Tokens.toneColor(Kirigami.Theme, tone)
    readonly property color foreground: outlined ? Tokens.secondaryText(Kirigami.Theme) : Tokens.toneText(Kirigami.Theme, tone)

    property int horizontalPadding: Tokens.spacing

    implicitWidth: content.implicitWidth + horizontalPadding * 2
    implicitHeight: content.implicitHeight + Tokens.spacingTiny * 2
    radius: height / 2
    color: outlined ? "transparent" : Tokens.toneBackground(Kirigami.Theme, tone)
    border.width: outlined ? 1 : 0
    border.color: Tokens.toneBorder(Kirigami.Theme, tone)

    Accessible.role: Accessible.StaticText
    Accessible.name: label.text

    RowLayout {
        id: content
        anchors.centerIn: parent
        width: Math.min(implicitWidth, badge.width - badge.horizontalPadding * 2)
        spacing: Tokens.spacingSmall

        Kirigami.Icon {
            visible: badge.iconName !== ""
            source: badge.iconName
            color: badge.foreground
            isMask: true
            implicitWidth: Math.round(Kirigami.Units.iconSizes.small * 0.75)
            implicitHeight: implicitWidth
        }
        QQC2.Label {
            id: label
            Layout.fillWidth: true
            color: badge.foreground
            elide: Text.ElideRight
            font: badge.small ? Tokens.captionFont
                              : Qt.font({ family: Tokens.smallFont.family, pointSize: Tokens.smallFont.pointSize, weight: Font.Medium })
        }
    }
}

// SPDX-License-Identifier: Apache-2.0
// The filled main button of a screen or dialog ("Create Bucket", "Run Sync"),
// its destructive variant, and the red-outlined "Delete" of toolbars.
// Ordinary buttons stay plain QQC2.Button: the platform style already is the
// mockup's secondary button.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

QQC2.Button {
    id: button

    // "primary" | "destructive" | "destructiveOutline"
    property string kind: "primary"
    readonly property bool filled: kind !== "destructiveOutline"
    readonly property color baseColor: kind === "primary" ? Kirigami.Theme.highlightColor : Kirigami.Theme.negativeTextColor

    implicitHeight: Tokens.controlHeight
    implicitWidth: Math.max(implicitHeight, implicitContentWidth + leftPadding + rightPadding)
    leftPadding: filled ? Tokens.spacingXLarge : Tokens.spacingLarge
    rightPadding: leftPadding
    topPadding: 0
    bottomPadding: 0
    font.weight: filled ? Font.DemiBold : Font.Normal

    Kirigami.Theme.colorSet: Kirigami.Theme.Button
    Kirigami.Theme.inherit: false

    background: Rectangle {
        radius: Tokens.radiusSmall
        color: {
            const t = button.Kirigami.Theme
            if (!button.filled)
                return button.down ? Tokens.toneBackground(t, "negative")
                     : button.hovered ? Kirigami.ColorUtils.tintWithAlpha(t.backgroundColor, button.baseColor, 0.06)
                     : t.backgroundColor
            // Disabled colours of the theme are greyed out, so a disabled
            // destructive button is grey like a disabled primary one.
            if (!button.enabled)
                return Tokens.mix(t.backgroundColor, t.textColor, 0.15)
            if (button.down)
                return Tokens.mix(button.baseColor, t.textColor, 0.2)
            if (button.hovered)
                return Qt.lighter(button.baseColor, 1.08)
            return button.baseColor
        }
        border.width: !button.filled || button.visualFocus ? 1 : 0
        border.color: button.visualFocus ? button.Kirigami.Theme.focusColor
                    : button.enabled ? Tokens.toneBorder(button.Kirigami.Theme, "negative")
                    : Tokens.frameColor(button.Kirigami.Theme)

        // Focus ring outside the fill, so it shows on the accent colour too.
        Rectangle {
            visible: button.visualFocus && button.filled
            anchors.fill: parent
            anchors.margins: -2
            radius: parent.radius + 2
            color: "transparent"
            border.width: 1
            border.color: button.Kirigami.Theme.focusColor
        }
    }

    contentItem: RowLayout {
        spacing: 0

        readonly property color foreground: {
            const t = button.Kirigami.Theme
            if (!button.filled)
                return button.enabled ? t.negativeTextColor : t.disabledTextColor
            if (!button.enabled)
                return Tokens.secondaryText(t)
            return t.highlightedTextColor
        }

        Item { Layout.fillWidth: true }
        Kirigami.Icon {
            visible: button.icon.name !== "" || button.icon.source.toString() !== ""
            source: button.icon.name !== "" ? button.icon.name : button.icon.source
            color: parent.foreground
            isMask: true
            Layout.rightMargin: button.display !== QQC2.AbstractButton.IconOnly && button.text !== "" ? Tokens.spacingMedium : 0
            implicitWidth: Tokens.iconSize
            implicitHeight: implicitWidth
        }
        QQC2.Label {
            visible: button.display !== QQC2.AbstractButton.IconOnly
            text: button.text
            font: button.font
            color: parent.foreground
            elide: Text.ElideRight
            Layout.fillWidth: true
            // A stretched layout floors the width (86 for 86.98) and the text
            // would elide in a button wider than its text.
            Layout.maximumWidth: Math.ceil(implicitWidth)
        }
        Item { Layout.fillWidth: true }
    }
}

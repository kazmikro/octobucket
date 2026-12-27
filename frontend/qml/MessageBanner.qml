// SPDX-License-Identifier: Apache-2.0
// Tinted inline message with an icon: warnings, hints, check results and
// inline confirmations (put fields and buttons inside as children).
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

QQC2.Control {
    id: banner

    // "info" | "warning" | "positive" | "negative" | "neutral"
    property string tone: "info"
    property string title: ""
    property string text: ""
    property int textFormat: Text.AutoText
    property string iconName: tone === "warning" ? "dialog-warning"
                            : tone === "negative" ? "dialog-error"
                            : tone === "positive" ? "dialog-ok"
                            : "dialog-information"
    property bool showIcon: true
    // 12 px text (the mockup's default); false for a banner that is the main content.
    property bool compact: true
    property bool bordered: false
    property bool showCloseButton: false
    // Buttons, fields: laid out under the text.
    default property alias content: extra.data
    readonly property color foreground: Tokens.toneText(Kirigami.Theme, tone)

    signal linkActivated(string link)
    signal closeRequested()

    leftPadding: Tokens.bannerPaddingH
    rightPadding: Tokens.bannerPaddingH
    topPadding: Tokens.bannerPaddingV
    bottomPadding: Tokens.bannerPaddingV

    Accessible.role: Accessible.AlertMessage
    Accessible.name: title !== "" ? title : text
    Accessible.description: title !== "" ? text : ""

    background: Rectangle {
        radius: banner.bordered ? Tokens.radius : Tokens.radiusSmall
        color: Tokens.toneBackground(banner.Kirigami.Theme, banner.tone)
        border.width: banner.bordered ? 1 : 0
        border.color: Tokens.toneBorder(banner.Kirigami.Theme, banner.tone)
    }

    contentItem: RowLayout {
        spacing: Tokens.bannerPaddingV

        Kirigami.Icon {
            visible: banner.showIcon
            source: banner.iconName
            color: Tokens.toneColor(banner.Kirigami.Theme, banner.tone)
            Layout.alignment: Qt.AlignTop
            Layout.topMargin: 1
            implicitWidth: Tokens.iconSize
            implicitHeight: implicitWidth
        }
        ColumnLayout {
            Layout.fillWidth: true
            spacing: Tokens.spacingSmall

            QQC2.Label {
                visible: banner.title !== ""
                text: banner.title
                color: banner.foreground
                font.weight: Font.DemiBold
                wrapMode: Text.Wrap
                Layout.fillWidth: true
            }
            QQC2.Label {
                visible: banner.text !== ""
                text: banner.text
                textFormat: banner.textFormat
                color: banner.title !== "" ? Tokens.secondaryText(banner.Kirigami.Theme) : banner.foreground
                font: banner.compact ? Tokens.smallFont : Tokens.defaultFont
                lineHeight: 1.15
                wrapMode: Text.Wrap
                Layout.fillWidth: true
                onLinkActivated: link => banner.linkActivated(link)
            }
            ColumnLayout {
                id: extra
                visible: children.length > 0
                spacing: Tokens.spacing
                Layout.fillWidth: true
                Layout.topMargin: Tokens.spacingSmall
            }
        }
        QQC2.ToolButton {
            visible: banner.showCloseButton
            icon.name: "window-close-symbolic"
            display: QQC2.AbstractButton.IconOnly
            text: i18nc("@action:button", "Close")
            implicitWidth: Tokens.px(24)
            implicitHeight: Tokens.px(24)
            Layout.alignment: Qt.AlignTop
            Layout.topMargin: -Tokens.spacingSmall
            Layout.rightMargin: -Tokens.spacingMedium
            onClicked: banner.closeRequested()
        }
    }
}

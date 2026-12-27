// SPDX-License-Identifier: Apache-2.0
// One-of-several switch: "Objects | All Versions | Deleted · 7" (joined) or
// "Local folder | Storage" (trough). Controlled: set currentValue from the
// page and change it in onActivated.
pragma ComponentBehavior: Bound
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

QQC2.Control {
    id: control

    // [{value, text, iconName?, enabled?, visible?, toolTip?, objectName?}]
    property var model: []
    property var currentValue
    // "joined": bordered buttons with a tinted current one; "trough": grey track with a raised current one.
    property string variant: "joined"
    property int segmentHeight: variant === "trough" ? Tokens.controlHeightSmall : Tokens.controlHeight
    // Segments share the width equally (forms); otherwise each is as wide as its text.
    property bool fillWidth: variant === "trough"

    signal activated(var value)

    readonly property var shown: model.filter(m => m && m.visible !== false)
    readonly property int firstShown: model.findIndex(m => m && m.visible !== false)

    function step(delta) {
        const values = shown.filter(m => m.enabled !== false).map(m => m.value)
        if (values.length === 0)
            return
        const i = values.indexOf(currentValue)
        const next = values[Math.max(0, Math.min(values.length - 1, (i < 0 ? 0 : i) + delta))]
        if (next !== currentValue)
            activated(next)
    }

    leftPadding: variant === "trough" ? Tokens.spacingTiny : 1
    rightPadding: variant === "trough" ? Tokens.spacingTiny : 1
    topPadding: variant === "trough" ? Tokens.spacingTiny : 1
    bottomPadding: variant === "trough" ? Tokens.spacingTiny : 1
    Kirigami.Theme.colorSet: variant === "trough" ? Kirigami.Theme.View : Kirigami.Theme.Button
    Kirigami.Theme.inherit: false
    Accessible.role: Accessible.PageTabList

    background: Rectangle {
        radius: control.variant === "trough" ? Tokens.radiusSmall + 1 : Tokens.radiusSmall
        color: control.variant === "trough"
               ? Tokens.mix(control.Kirigami.Theme.backgroundColor, control.Kirigami.Theme.textColor, 0.07)
               : control.Kirigami.Theme.backgroundColor
        border.width: control.variant === "trough" ? 0 : 1
        border.color: Tokens.frameColor(control.Kirigami.Theme)
    }

    contentItem: RowLayout {
        spacing: control.variant === "trough" ? 0 : 1

        Repeater {
            // A count, not the array: a segment keeps its identity while its text
            // changes ("Deleted · 7"), and hidden segments still exist.
            model: control.model.length

            delegate: QQC2.AbstractButton {
                id: segment

                required property int index
                readonly property var modelData: control.model[index] || ({})
                readonly property bool current: modelData.value === control.currentValue

                objectName: modelData.objectName || ""
                text: modelData.text
                icon.name: modelData.iconName || ""
                enabled: modelData.enabled !== false
                visible: modelData.visible !== false
                checkable: false
                checked: current
                implicitHeight: control.segmentHeight - control.topPadding - control.bottomPadding
                implicitWidth: contentItem.implicitWidth + leftPadding + rightPadding
                leftPadding: Tokens.spacingLarge
                rightPadding: Tokens.spacingLarge
                topPadding: 0
                bottomPadding: 0
                Layout.fillWidth: control.fillWidth
                Layout.preferredWidth: control.fillWidth ? 1 : -1
                Layout.fillHeight: true

                Accessible.role: Accessible.PageTab
                Accessible.checkable: true
                Accessible.checked: current
                Keys.onLeftPressed: control.step(-1)
                Keys.onRightPressed: control.step(1)

                QQC2.ToolTip.text: modelData.toolTip || ""
                QQC2.ToolTip.visible: hovered && (modelData.toolTip || "") !== ""
                QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay

                onClicked: if (!current) control.activated(modelData.value)

                background: Item {
                    Rectangle {
                        anchors.fill: parent
                        radius: control.variant === "trough" ? Tokens.radiusSmall : 0
                        visible: control.variant === "trough" ? segment.current : true
                        color: {
                            const t = control.Kirigami.Theme
                            if (control.variant === "trough")
                                return t.backgroundColor
                            if (segment.current)
                                return Tokens.toneBackground(t, "accent")
                            if (segment.down)
                                return Kirigami.ColorUtils.tintWithAlpha(t.backgroundColor, t.highlightColor, 0.3)
                            if (segment.hovered)
                                return Kirigami.ColorUtils.tintWithAlpha(t.backgroundColor, t.highlightColor, 0.08)
                            return t.backgroundColor
                        }
                        border.width: segment.visualFocus ? 1 : 0
                        border.color: segment.Kirigami.Theme.focusColor
                    }
                    Rectangle {
                        visible: control.variant === "trough" && segment.current
                        anchors.fill: parent
                        anchors.topMargin: 1
                        anchors.bottomMargin: -1
                        z: -1
                        radius: Tokens.radiusSmall
                        color: Tokens.frameColor(segment.Kirigami.Theme)
                    }
                    Rectangle {
                        visible: control.variant !== "trough" && segment.index > control.firstShown
                        width: 1
                        height: parent.height
                        x: -1
                        color: Tokens.frameColor(segment.Kirigami.Theme)
                    }
                }

                contentItem: RowLayout {
                    spacing: Tokens.spacingMedium
                    Item { Layout.fillWidth: control.fillWidth }
                    Kirigami.Icon {
                        visible: segment.icon.name !== ""
                        source: segment.icon.name
                        implicitWidth: Tokens.iconSize
                        implicitHeight: implicitWidth
                    }
                    QQC2.Label {
                        text: segment.text
                        elide: Text.ElideRight
                        Layout.fillWidth: control.fillWidth
                        horizontalAlignment: Text.AlignHCenter
                        font.weight: segment.current ? Font.DemiBold : Font.Normal
                        color: {
                            const t = segment.Kirigami.Theme
                            if (!segment.enabled)
                                return t.disabledTextColor
                            if (segment.current && control.variant !== "trough")
                                return Tokens.toneText(t, "accent")
                            return segment.current ? t.textColor : Tokens.secondaryText(t)
                        }
                    }
                    Item { Layout.fillWidth: control.fillWidth }
                }
            }
        }
    }
}

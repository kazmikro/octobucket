// SPDX-License-Identifier: Apache-2.0
// A choice drawn as a bordered box with a title and a description, tinted
// when checked ("Delete everything now", sync mode, key source). Controlled:
// bind checked and set the state in onClicked; set checkable: true for a
// self-toggling checkbox instead.
pragma ComponentBehavior: Bound
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

QQC2.AbstractButton {
    id: option

    property string title: ""
    property string description: ""
    // "radio" | "check" | "none"
    property string indicatorKind: "radio"
    // Smaller radius and padding, normal-weight title (lists of options inside a card).
    property bool compact: false
    // Items under the description (a Badge, a hint).
    default property alias extra: extraColumn.data
    // Items before the title instead of an indicator (a provider monogram).
    property alias leading: leadingSlot.data

    checkable: false
    hoverEnabled: true
    padding: compact ? Tokens.spacing : Tokens.optionPaddingV
    leftPadding: compact ? Tokens.bannerPaddingV : Tokens.optionPaddingH
    rightPadding: leftPadding

    Accessible.role: indicatorKind === "check" ? Accessible.CheckBox : Accessible.RadioButton
    Accessible.name: title
    Accessible.description: description
    Accessible.checkable: true
    Accessible.checked: checked

    background: Rectangle {
        readonly property var theme: option.Kirigami.Theme
        radius: option.compact ? Tokens.radiusSmall : Tokens.radius
        color: option.checked ? Kirigami.ColorUtils.tintWithAlpha(theme.backgroundColor, theme.highlightColor, option.compact ? 0.06 : 0.13)
             : option.hovered && option.enabled ? Kirigami.ColorUtils.tintWithAlpha(theme.backgroundColor, theme.highlightColor, 0.04)
             : theme.backgroundColor
        border.width: option.visualFocus ? 2 : 1
        border.color: option.visualFocus ? theme.focusColor
                    : option.checked ? theme.highlightColor
                    : Tokens.frameColor(theme)
    }

    contentItem: RowLayout {
        spacing: Tokens.spacing
        opacity: option.enabled ? 1 : 0.6

        RowLayout {
            id: leadingSlot
            visible: children.length > 0
            Layout.alignment: Qt.AlignTop
        }
        Loader {
            active: option.indicatorKind !== "none" && leadingSlot.children.length === 0
            visible: active
            Layout.alignment: Qt.AlignTop
            sourceComponent: option.indicatorKind === "check" ? checkIndicator : radioIndicator
        }
        ColumnLayout {
            Layout.fillWidth: true
            spacing: Tokens.spacingTiny

            QQC2.Label {
                text: option.title
                visible: text !== ""
                font.weight: option.compact ? Font.Normal : Font.DemiBold
                wrapMode: Text.Wrap
                Layout.fillWidth: true
            }
            HintLabel {
                text: option.description
                visible: text !== ""
                Layout.fillWidth: true
            }
            ColumnLayout {
                id: extraColumn
                visible: children.length > 0
                spacing: Tokens.spacingSmall
                Layout.fillWidth: true
                Layout.topMargin: Tokens.spacingSmall
            }
        }
    }

    // The indicators only mirror the state: the whole box takes focus, and a
    // click on the indicator is passed on as a click on the box. They stay
    // checkable (Breeze draws no box for a non-checkable CheckBox), so their
    // own toggle is undone by re-binding checked.
    function indicatorClicked(indicatorItem) {
        indicatorItem.checked = Qt.binding(() => option.checked)
        if (option.checkable) {
            option.toggle()
            option.toggled()
        }
        option.clicked()
    }

    Component {
        id: radioIndicator
        QQC2.RadioButton {
            id: radio
            checked: option.checked
            focusPolicy: Qt.NoFocus
            padding: 0
            spacing: 0
            Accessible.ignored: true
            onClicked: option.indicatorClicked(radio)
        }
    }
    Component {
        id: checkIndicator
        QQC2.CheckBox {
            id: check
            checked: option.checked
            focusPolicy: Qt.NoFocus
            padding: 0
            spacing: 0
            Accessible.ignored: true
            onClicked: option.indicatorClicked(check)
        }
    }
}

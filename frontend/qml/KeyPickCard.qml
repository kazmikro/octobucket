// SPDX-License-Identifier: Apache-2.0
// An object or version that needs an SSE-C key the application did not
// find: the user picks one of the saved keys. Nothing is tried unasked.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import "Format.js" as Format

MessageBanner {
    id: card

    // Saved keys: [{id, name, fingerprint}].
    property var keys: []
    // Name of the key that was tried and did not fit ("" = none was tried).
    property string triedKeyName: ""
    // What the key is for: "version" | "object".
    property string subject: "version"
    property bool busy: false
    property string error: ""

    signal verify(string keyId, bool remember)

    tone: "warning"
    bordered: true
    iconName: "dialog-password"
    title: triedKeyName !== "" ? i18n("Another SSE-C key is needed") : i18n("An SSE-C key is needed")
    text: (triedKeyName !== ""
           ? (subject === "version" ? i18n("The key “%1” did not fit this version.", triedKeyName)
                                    : i18n("The key “%1” did not fit this object.", triedKeyName))
           : i18n("This bucket has no key to try."))
          + " " + i18n("Pick the key: the application does not try all keys on its own.")
    topPadding: Tokens.optionPaddingH
    bottomPadding: Tokens.optionPaddingH

    HintLabel {
        visible: card.keys.length === 0
        text: i18n("No keys are saved yet. Import the key in “Encryption Keys”.")
        Layout.fillWidth: true
    }
    ColumnLayout {
        visible: card.keys.length > 0
        spacing: Tokens.spacingSmall
        Layout.fillWidth: true
        HintLabel { text: i18nc("@label:listbox", "Read with key") }
        RowLayout {
            spacing: Tokens.spacing
            QQC2.ComboBox {
                id: keyPick
                objectName: "keyPick"
                Layout.fillWidth: true
                implicitHeight: Tokens.controlHeightMedium
                model: card.keys
                textRole: "name"
                valueRole: "id"
                displayText: currentIndex >= 0
                             ? currentText + " · " + Format.fingerprint(card.keys[currentIndex].fingerprint) : ""
            }
            AccentButton {
                objectName: "keyVerify"
                text: i18nc("@action:button", "Check")
                implicitHeight: Tokens.controlHeightMedium
                enabled: keyPick.currentIndex >= 0 && !card.busy
                onClicked: card.verify(keyPick.currentValue, rememberKey.checked)
            }
        }
    }
    QQC2.CheckBox {
        id: rememberKey
        visible: card.keys.length > 0
        checked: true
        font: Tokens.smallFont
        text: card.subject === "version" ? i18nc("@option:check", "Remember the key for this version")
                                         : i18nc("@option:check", "Remember the key for this object")
    }
    QQC2.Label {
        objectName: "keyPickError"
        visible: card.error !== ""
        text: card.error
        color: Kirigami.Theme.negativeTextColor
        font: Tokens.smallFont
        wrapMode: Text.Wrap
        Layout.fillWidth: true
    }
}

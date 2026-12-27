// SPDX-License-Identifier: Apache-2.0
// Which SSE-C key a bucket uses: its own, or the one of its connection —
// and, on the right, the order in which a key is chosen.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format

QQC2.ScrollView {
    id: tab

    property string connectionId
    property string bucket
    // partialNote: why SSE-C is only partly available or, with sseCBlocked,
    // why the bucket's own settings turn it off.
    property string partialNote: ""
    property bool sseCBlocked: false
    property string blockedReason: ""

    property var keys: []
    property var defaults: []
    property string connectionName: ""
    property bool loading: false
    property string error: ""

    readonly property var bucketDefault: defaults.find(d => (d.bucket || "") === bucket) || null
    readonly property var connectionDefault: defaults.find(d => !d.bucket) || null
    readonly property bool inherits: bucketDefault === null
    readonly property var effective: bucketDefault || connectionDefault || ({})
    readonly property bool keyed: !!effective.keyId

    contentWidth: availableWidth
    Component.onCompleted: load()

    function load() {
        loading = true
        Api.keyList({}, (r, err) => {
            if (err) {
                loading = false
                error = err.message
                return
            }
            keys = r.items
            Api.keyDefaults({ connectionId: connectionId }, (d, derr) => {
                loading = false
                error = derr ? derr.message : ""
                defaults = derr ? [] : d.items
            })
        })
        Api.connectionGet({ id: connectionId }, (c, err) => {
            if (!err)
                connectionName = c.name
        })
    }

    function done(r, err) {
        if (err)
            error = err.message
        load()
    }

    // forBucket "" sets the key of the connection.
    function setKey(forBucket, keyId) {
        Api.keySetDefault({ connectionId: connectionId, bucket: forBucket, keyId: keyId || "" }, done)
    }

    function followConnection() {
        Api.keyClearDefault({ connectionId: connectionId, bucket: bucket }, done)
    }

    function keyName(id) {
        const k = keys.find(k => k.id === id)
        return k ? k.name : i18nc("@item no encryption key", "no key")
    }

    function fingerprintOf(id) {
        const k = keys.find(k => k.id === id)
        return k ? Format.fingerprint(k.fingerprint) : ""
    }

    component KeyCombo: ColumnLayout {
        id: combo
        property string keyId: ""
        property alias comboName: box.objectName
        property alias currentIndex: box.currentIndex
        property alias currentText: box.currentText
        signal picked(string id)

        spacing: Tokens.spacingSmall
        QQC2.ComboBox {
            id: box
            Layout.fillWidth: true
            implicitHeight: Tokens.controlHeightMedium
            model: [{ id: "", name: i18nc("@item:inlistbox no encryption key", "No key") }].concat(tab.keys)
            textRole: "name"
            valueRole: "id"
            currentIndex: Math.max(0, model.findIndex(k => k.id === combo.keyId))
            onActivated: combo.picked(currentValue)
        }
        HintLabel {
            visible: text !== ""
            mono: true
            font: Tokens.monoSmallFont
            text: tab.fingerprintOf(combo.keyId)
        }
    }

    ColumnLayout {
        width: tab.availableWidth
        spacing: 0

        GridLayout {
            Layout.fillWidth: true
            Layout.maximumWidth: Tokens.px(1200)
            Layout.alignment: Qt.AlignHCenter
            Layout.margins: Tokens.pageMargin
            columns: width > Tokens.px(900) ? 2 : 1
            columnSpacing: Tokens.pageMargin
            rowSpacing: Tokens.pageMargin

            // --- the keys ----------------------------------------------------------
            ColumnLayout {
                Layout.fillWidth: true
                Layout.preferredWidth: Tokens.px(560)
                Layout.alignment: Qt.AlignTop
                spacing: Tokens.pageMargin

                MessageBanner {
                    Layout.fillWidth: true
                    visible: tab.partialNote !== "" && !tab.sseCBlocked
                    tone: "info"
                    text: tab.partialNote
                }
                MessageBanner {
                    objectName: "sseCBlocked"
                    Layout.fillWidth: true
                    visible: tab.sseCBlocked
                    tone: "warning"
                    text: tab.blockedReason ? i18n("Uploads with a key will fail in this bucket: %1.", tab.blockedReason)
                                            : i18n("Uploads with a key will fail in this bucket.")
                }
                MessageBanner {
                    objectName: "encryptionError"
                    Layout.fillWidth: true
                    visible: tab.error !== ""
                    tone: "negative"
                    text: tab.error
                }

                Card {
                    Layout.fillWidth: true
                    title: i18nc("@title:group", "Default key")
                    subtitle: i18n("New uploads are encrypted with the key. It is tried only for objects that cannot be read without a key.")
                    enabled: !tab.loading

                    ColumnLayout {
                        Layout.fillWidth: true
                        spacing: Tokens.spacingMedium
                        QQC2.Label {
                            text: i18nc("@title:group", "Where the key comes from")
                            font.weight: Font.Medium
                        }
                        OptionCard {
                            objectName: "followConnection"
                            Layout.fillWidth: true
                            compact: true
                            checked: tab.inherits
                            title: i18nc("@option:radio %1 connection name", "As the connection “%1”", tab.connectionName)
                            description: i18nc("%1 key name", "Now: %1",
                                               tab.keyName(tab.connectionDefault ? tab.connectionDefault.keyId : ""))
                            onClicked: if (!tab.inherits) tab.followConnection()
                        }
                        OptionCard {
                            objectName: "ownKey"
                            Layout.fillWidth: true
                            compact: true
                            checked: !tab.inherits
                            title: i18nc("@option:radio", "Key of this bucket")
                            description: i18nc("@info", "Replaces the key of the connection for this bucket.")
                            onClicked: if (tab.inherits) tab.setKey(tab.bucket, tab.effective.keyId)
                        }
                    }

                    ColumnLayout {
                        Layout.fillWidth: true
                        spacing: Tokens.spacingSmall
                        enabled: !tab.inherits
                        QQC2.Label {
                            text: i18nc("@label:listbox", "Key")
                            font.weight: Font.Medium
                        }
                        KeyCombo {
                            comboName: "bucketKey"
                            Layout.fillWidth: true
                            keyId: tab.effective.keyId || ""
                            onPicked: id => tab.setKey(tab.bucket, id)
                        }
                    }

                    RowLayout {
                        spacing: Tokens.spacingLarge
                        Kirigami.LinkButton {
                            objectName: "importKeyHere"
                            text: i18nc("@action:button", "Import Key…")
                            onClicked: importDialog.openFor(tab.connectionId, tab.bucket, tab.connectionName + " › " + tab.bucket)
                        }
                        Kirigami.LinkButton {
                            objectName: "manageKeys"
                            text: i18nc("@action:button", "All Keys")
                            onClicked: applicationWindow().showKeys()
                        }
                    }

                    MessageBanner {
                        objectName: "encryptionWarning"
                        Layout.fillWidth: true
                        visible: tab.keyed
                        tone: "warning"
                        text: i18n("Objects written with a key can only be read with that key. To change the key of a bucket, set the new key as the default of another bucket of the same connection and copy the objects there in the file browser. Sync jobs do not work with customer keys.")
                    }
                }

                Card {
                    Layout.fillWidth: true
                    title: i18nc("@title:group %1 connection name", "Key of the connection “%1”", tab.connectionName)
                    subtitle: i18n("Used by every bucket of the connection that has no key of its own.")
                    enabled: !tab.loading

                    ColumnLayout {
                        Layout.fillWidth: true
                        spacing: Tokens.spacingSmall
                        QQC2.Label {
                            text: i18nc("@label:listbox", "Key")
                            font.weight: Font.Medium
                        }
                        KeyCombo {
                            comboName: "connectionKey"
                            Layout.fillWidth: true
                            keyId: tab.connectionDefault ? tab.connectionDefault.keyId || "" : ""
                            onPicked: id => tab.setKey("", id)
                        }
                    }
                }
            }

            // --- which key is used -------------------------------------------------
            Card {
                objectName: "keyChain"
                Layout.fillWidth: true
                Layout.preferredWidth: Tokens.px(360)
                Layout.alignment: Qt.AlignTop
                title: i18nc("@title:group", "Which key is used")
                subtitle: i18n("Checked from top to bottom; the first one found wins.")
                contentSpacing: Tokens.spacingLarge

                ColumnLayout {
                    Layout.fillWidth: true
                    spacing: 0

                    Repeater {
                        model: [
                            { title: i18n("The key picked for a version"), tag: i18nc("@info chain step", "by hand"), active: false,
                              detail: i18n("When you read a version with another key, in the panel “Versions and keys”.") },
                            { title: i18n("The key remembered for the object"), tag: i18nc("@info chain step", "remembered"), active: false,
                              detail: i18n("Kept when “Remember the key for this version” is ticked.") },
                            { title: i18nc("%1 bucket name", "Bucket “%1”", tab.bucket),
                              tag: tab.inherits ? i18nc("@info chain step", "not set") : i18nc("@info chain step", "used"),
                              active: !tab.inherits,
                              detail: tab.inherits ? i18n("The bucket has no key of its own.")
                                                   : tab.keyName(tab.bucketDefault.keyId) },
                            { title: i18nc("%1 connection name", "Connection “%1”", tab.connectionName),
                              tag: !tab.inherits ? i18nc("@info chain step", "overridden")
                                   : tab.connectionDefault ? i18nc("@info chain step", "used") : i18nc("@info chain step", "not set"),
                              active: tab.inherits && tab.connectionDefault !== null,
                              detail: !tab.inherits ? i18n("The bucket has its own key, so the key of the connection does not apply here.")
                                      : tab.connectionDefault ? tab.keyName(tab.connectionDefault.keyId)
                                      : i18n("The connection has no key: objects are read and written without one.") }
                        ]
                        delegate: TimelineItem {
                            id: step
                            required property var modelData
                            required property int index
                            Layout.fillWidth: true
                            step: (index + 1).toString()
                            active: modelData.active
                            last: index === 3

                            Rectangle {
                                Layout.fillWidth: true
                                implicitHeight: stepBody.implicitHeight + Tokens.spacing * 2
                                radius: Tokens.radiusSmall
                                color: step.active ? Tokens.toneBackground(Kirigami.Theme, "accent") : "transparent"
                                border.width: 1
                                border.color: step.active ? Tokens.toneBorder(Kirigami.Theme, "accent") : "transparent"

                                ColumnLayout {
                                    id: stepBody
                                    anchors.fill: parent
                                    anchors.margins: Tokens.spacing
                                    anchors.topMargin: Tokens.spacing
                                    spacing: Tokens.spacingTiny
                                    RowLayout {
                                        Layout.fillWidth: true
                                        spacing: Tokens.spacingMedium
                                        QQC2.Label {
                                            text: step.modelData.title
                                            font.weight: Font.DemiBold
                                            elide: Text.ElideRight
                                            Layout.fillWidth: true
                                        }
                                        Badge { text: step.modelData.tag; tone: step.active ? "accent" : "neutral" }
                                    }
                                    HintLabel {
                                        Layout.fillWidth: true
                                        text: step.modelData.detail
                                    }
                                }
                            }
                        }
                    }
                }

                MessageBanner {
                    Layout.fillWidth: true
                    tone: "info"
                    text: i18n("If the key that was found does not fit, there is a clear error. Other keys are not tried, and the encryption never changes silently.")
                }
            }
        }
    }

    KeyImportDialog {
        id: importDialog
        objectName: "keyImportHereDialog"
        onImported: tab.load()
    }
}

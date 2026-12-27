// SPDX-License-Identifier: Apache-2.0
// Gives an access key of the provider access to the bucket: the fields that
// name a key and the levels come from the profile (keyGrants params), the
// check and the statement from the backend (bucket.checkKeyGrant,
// bucket.addKeyGrant). The policy changes in the editor only.
pragma ComponentBehavior: Bound
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

AppDialog {
    id: dialog

    property string connectionId
    property string bucket
    // keyGrants params of the bucket's profile: {fields: [Field], levels: [string]}.
    property var params: ({})
    readonly property var fields: params.fields || []
    readonly property var levels: params.levels || []

    // Field id → value as typed.
    property var values: ({})
    property string level: ""
    // What bucket.checkKeyGrant found for the values as they are now.
    property string problemField: ""
    property string problemCode: ""
    property bool checked: false
    property string checkError: ""
    property int checkSeq: 0
    property bool busy: false
    readonly property bool valid: checked && problemCode === "" && checkError === ""

    // The policy text with the grant, for the editor.
    signal grantAdded(string policy)
    // The text of the editor the grant is added to.
    property string policy: ""

    title: i18nc("@title:dialog", "Give a Key Access")
    preferredWidth: Tokens.px(520)
    footerNote: i18nc("@info", "The access starts once the policy is saved.")
    primaryAction: Kirigami.Action {
        text: i18nc("@action:button", "Add to Policy")
        enabled: dialog.valid && !dialog.busy
        onTriggered: dialog.add()
    }

    function start(policyText) {
        policy = policyText
        values = ({})
        level = levels.length > 0 ? levels[0] : ""
        touched = ({})
        open()
        scheduleCheck()
    }

    // Fields the user changed: their problems show even empty.
    property var touched: ({})

    function setValue(id, v) {
        const next = Object.assign({}, values)
        next[id] = v
        values = next
        const t = Object.assign({}, touched)
        t[id] = true
        touched = t
        scheduleCheck()
    }

    function scheduleCheck() {
        ++checkSeq
        checked = false
        checkTimer.restart()
    }

    Timer {
        id: checkTimer
        interval: 250
        onTriggered: dialog.check()
    }

    function check() {
        const seq = ++checkSeq
        Api.bucketCheckKeyGrant({ connectionId: connectionId, bucket: bucket, values: values, level: level }, (r, err) => {
            if (seq !== dialog.checkSeq)
                return
            checkError = err ? BackendTexts.errorText(err) : ""
            problemField = err ? "" : (r.field || "")
            problemCode = err ? "" : (r.reason || "")
            checked = !err
        })
    }

    function add() {
        busy = true
        const params = { connectionId: connectionId, bucket: bucket, policy: policy, values: values, level: level }
        Api.bucketAddKeyGrant(params, (r, err) => {
            busy = false
            if (err) {
                checkError = BackendTexts.errorText(err)
                return
            }
            dialog.grantAdded(r.policy)
            dialog.close()
        })
    }

    ColumnLayout {
        spacing: Tokens.px(18)

        HintLabel {
            Layout.fillWidth: true
            text: i18nc("@info", "The policy will let this key read the bucket, or read and change it. Name a key of another project: a key reaches every bucket of its own project anyway.")
        }

        Repeater {
            model: dialog.fields
            delegate: ColumnLayout {
                id: fieldRow
                required property var modelData
                Layout.fillWidth: true
                spacing: Tokens.spacingMedium
                readonly property bool showProblem: dialog.problemField === modelData.id
                                                    && !!dialog.touched[modelData.id]
                QQC2.Label {
                    text: BackendTexts.providerText(fieldRow.modelData.label)
                    font.weight: Font.Medium
                }
                QQC2.TextField {
                    objectName: "keyGrantField-" + fieldRow.modelData.id
                    Layout.fillWidth: true
                    implicitHeight: Tokens.controlHeightLarge
                    font: fieldRow.modelData.monospace ? Tokens.monoFont : Kirigami.Theme.defaultFont
                    placeholderText: fieldRow.modelData.placeholderText
                                     ? BackendTexts.providerText(fieldRow.modelData.placeholderText)
                                     : (fieldRow.modelData.placeholder || "")
                    text: dialog.values[fieldRow.modelData.id] || ""
                    onTextEdited: dialog.setValue(fieldRow.modelData.id, text)
                }
                QQC2.Label {
                    Layout.fillWidth: true
                    visible: fieldRow.showProblem
                    wrapMode: Text.Wrap
                    color: Kirigami.Theme.negativeTextColor
                    text: BackendTexts.detail(dialog.problemCode, {})
                }
            }
        }

        ColumnLayout {
            Layout.fillWidth: true
            spacing: Tokens.spacingMedium
            QQC2.Label {
                text: i18nc("@label", "Access")
                font.weight: Font.Medium
            }
            SegmentedControl {
                objectName: "keyGrantLevel"
                Layout.fillWidth: true
                fillWidth: true
                model: dialog.levels.map(l => ({ value: l, text: BackendTexts.keyGrantLevelName(l) || l, objectName: "keyGrantLevel-" + l }))
                currentValue: dialog.level
                onActivated: value => {
                    dialog.level = value
                    dialog.scheduleCheck()
                }
            }
        }

        MessageBanner {
            Layout.fillWidth: true
            visible: dialog.checkError !== ""
            tone: "negative"
            text: dialog.checkError
        }
    }
}

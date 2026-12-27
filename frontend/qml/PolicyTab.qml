// SPDX-License-Identifier: Apache-2.0
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

RowLayout {
    id: tab

    property string connectionId
    property string bucket
    property string partialNote

    // From the bucket's profile (policies params): how long a change takes to
    // apply (0: at once).
    property int delaySeconds: 0

    // Access for keys (profile keyGrants): whether the provider names keys
    // in policies, its params ({fields, levels}) and the note of a partial
    // status.
    property bool keyGrantsOffered: false
    property var keyGrantParams: ({})
    property string keyGrantsNote: ""
    // bucket.keyGrants of the text in the editor: [{principal, values, level}].
    property var grants: []
    property int grantsSeq: 0

    // bucket.policyTemplates: [{id, policy}] offered for this bucket.
    property var templates: []
    property string saved: ""
    property string error: ""
    // Set after a change while it may not apply everywhere yet.
    property bool changePending: false
    property bool busy: false
    // The stored policy was read: only then is there something to edit, and
    // revision names what bucket.putPolicy and bucket.deletePolicy replace.
    property bool loaded: false
    property string revision: ""
    // The backend refused a change of a policy that changed since: reload first.
    property bool stale: false
    // What bucket.checkPolicy found for the text as it is now.
    property string problemCode: ""
    property var problemParams: null
    property bool checked: false
    readonly property bool valid: checked && problemCode === ""
    // What saving the checked text does that needs confirming
    // (bucket.checkPolicy risks), the confirmation bucket.putPolicy carries,
    // and whether the bucket name is typed for it (a lockout).
    property var risks: []
    property string confirmation: ""
    property bool confirmByName: false

    spacing: Tokens.pageMargin
    Component.onCompleted: {
        load()
        loadTemplates()
    }

    function loadTemplates() {
        Api.bucketPolicyTemplates({ connectionId: connectionId, bucket: bucket }, (r, err) => {
            templates = err ? [] : r.items
        })
    }

    // The grants follow the text, saved or not.
    function loadGrants() {
        const seq = ++grantsSeq
        if (!keyGrantsOffered || editor.text.trim() === "") {
            grants = []
            return
        }
        Api.bucketKeyGrants({ connectionId: connectionId, bucket: bucket, policy: editor.text }, (r, err) => {
            if (seq === tab.grantsSeq)
                grants = err ? [] : r.items
        })
    }

    function removeGrant(principal) {
        Api.bucketRemoveKeyGrant({ connectionId: connectionId, bucket: bucket, policy: editor.text, principal: principal }, (r, err) => {
            if (err) {
                error = BackendTexts.errorText(err)
                return
            }
            editor.setText(r.policy)
        })
    }

    // How a grant names its key: the values of the fields, in their order.
    function grantKeyText(g) {
        const fields = keyGrantParams.fields || []
        return fields.map(f => BackendTexts.providerText(f.label) + ": " + (g.values[f.id] || "")).join("\n")
    }

    // The backend checks the policy as it would on saving.
    function check() {
        loadGrants()
        const text = editor.text
        if (text.trim() === "") {
            problemCode = ""
            problemParams = null
            risks = []
            confirmation = ""
            confirmByName = false
            checked = false
            return
        }
        Api.bucketCheckPolicy({ connectionId: connectionId, bucket: bucket, policy: text }, (r, err) => {
            if (text !== editor.text)
                return
            problemCode = err ? "" : (r.reason || "")
            problemParams = err ? null : (r.params || null)
            risks = err ? [] : (r.risks || [])
            confirmation = err ? "" : (r.confirmation || "")
            confirmByName = !err && !!r.confirmByName
            checked = !err
        })
    }

    function scheduleCheck() {
        checked = false
        checkTimer.restart()
    }

    Timer {
        id: checkTimer
        interval: 250
        onTriggered: tab.check()
    }

    function load() {
        Api.bucketGetPolicy({ connectionId: connectionId, bucket: bucket }, (r, err) => {
            error = err ? BackendTexts.errorText(err) : ""
            loaded = !err
            stale = false
            revision = err ? "" : r.revision
            saved = err ? "" : pretty(r.policy)
            editor.setText(saved)
        })
    }

    function pretty(s) {
        try { return s ? JSON.stringify(JSON.parse(s), null, 2) : "" } catch (e) { return s }
    }

    // A policy with risks is saved only after the user confirmed them.
    function requestSave() {
        if (risks.length > 0)
            riskConfirm.open()
        else
            save("")
    }

    function riskTexts() {
        return risks.map(r => "• " + BackendTexts.detail(r.code, r)).join("\n")
    }

    function save(confirmRisks) {
        busy = true
        const submitted = editor.text
        const params = { connectionId: connectionId, bucket: bucket, revision: revision, policy: submitted }
        if (confirmRisks)
            params.confirmRisks = confirmRisks
        Api.bucketPutPolicy(params, (r, err) => {
            busy = false
            if (err) {
                error = BackendTexts.errorText(err)
                stale = err.detail === "policyChanged"
                return
            }
            error = ""
            saved = submitted
            revision = r.revision || ""
            if (revision === "")
                load()
            changePending = delaySeconds > 0
            applicationWindow().showPassiveNotification(i18n("Bucket policy saved"))
        })
    }

    function removePolicy() {
        Api.bucketDeletePolicy({ connectionId: connectionId, bucket: bucket, revision: revision }, (r, err) => {
            error = err ? BackendTexts.errorText(err) : ""
            stale = !!err && err.detail === "policyChanged"
            if (!err) {
                changePending = delaySeconds > 0
                load()
            }
        })
    }

    function template(id) {
        const found = templates.find(t => t.id === id)
        if (found)
            editor.setText(found.policy)
    }

    ColumnLayout {
        Layout.preferredWidth: Tokens.px(280)
        Layout.maximumWidth: Tokens.px(280)
        Layout.alignment: Qt.AlignTop
        Layout.leftMargin: Tokens.pageMargin
        Layout.topMargin: Tokens.px(20)
        spacing: Tokens.spacingLarge

        Card {
            Layout.fillWidth: true
            visible: tab.loaded
            RowLayout {
                Layout.fillWidth: true
                spacing: Tokens.px(10)
                StatusDot {
                    tone: tab.saved === "" ? "neutral" : "warning"
                    size: Tokens.px(10)
                    Layout.alignment: Qt.AlignTop
                    Layout.topMargin: Tokens.spacingSmall
                }
                QQC2.Label {
                    Layout.fillWidth: true
                    wrapMode: Text.Wrap
                    text: tab.saved === "" ? i18n("This bucket has no policy: access is controlled by user permissions only.")
                                           : i18n("A policy grants or denies access to the bucket for anyone, including anonymous users.")
                }
            }
        }

        Card {
            objectName: "policyTemplates"
            Layout.fillWidth: true
            visible: tab.templates.length > 0
            enabled: tab.loaded
            title: i18nc("@title:group", "Templates")
            subtitle: i18nc("@info", "A template replaces the text in the editor. Nothing goes to the server until you save.")
            contentSpacing: Tokens.spacing

            Repeater {
                model: tab.templates
                delegate: FrameButton {
                    id: templateButton
                    required property var modelData
                    objectName: "template-" + modelData.id
                    Layout.fillWidth: true
                    implicitHeight: Math.max(Tokens.controlHeightMedium, implicitContentHeight + topPadding + bottomPadding)
                    text: BackendTexts.policyTemplateName(modelData.id) || modelData.id
                    contentItem: QQC2.Label {
                        text: templateButton.text
                        wrapMode: Text.Wrap
                        font.weight: Font.DemiBold
                        verticalAlignment: Text.AlignVCenter
                    }
                    onClicked: tab.template(modelData.id)
                }
            }
        }

        Card {
            objectName: "keyGrants"
            Layout.fillWidth: true
            visible: tab.keyGrantsOffered
            enabled: tab.loaded && !tab.stale
            title: i18nc("@title:group", "Access for Keys")
            subtitle: tab.keyGrantsNote !== "" ? tab.keyGrantsNote
                : i18nc("@info", "Keys of other projects this policy lets in. Changes reach the server when you save.")
            contentSpacing: Tokens.spacing

            HintLabel {
                Layout.fillWidth: true
                visible: tab.grants.length === 0
                text: i18nc("@info", "No key is given access by this policy.")
            }
            Repeater {
                model: tab.grants
                delegate: RowLayout {
                    id: grantRow
                    required property var modelData
                    required property int index
                    objectName: "keyGrant-" + index
                    Layout.fillWidth: true
                    spacing: Tokens.spacing
                    ColumnLayout {
                        Layout.fillWidth: true
                        spacing: 0
                        QQC2.Label {
                            Layout.fillWidth: true
                            text: tab.grantKeyText(grantRow.modelData)
                            font: Tokens.monoFont
                            elide: Text.ElideMiddle
                        }
                        HintLabel {
                            Layout.fillWidth: true
                            text: BackendTexts.keyGrantLevelName(grantRow.modelData.level) || grantRow.modelData.level
                        }
                    }
                    QQC2.ToolButton {
                        objectName: "revokeKeyGrant-" + grantRow.index
                        icon.name: "edit-delete-remove"
                        text: i18nc("@action:button", "Revoke")
                        display: QQC2.AbstractButton.IconOnly
                        QQC2.ToolTip.text: i18nc("@info:tooltip", "Take this key's access out of the policy")
                        QQC2.ToolTip.visible: hovered
                        onClicked: tab.removeGrant(grantRow.modelData.principal)
                    }
                }
            }
            QQC2.Button {
                objectName: "addKeyGrant"
                Layout.fillWidth: true
                implicitHeight: Tokens.controlHeightMedium
                icon.name: "list-add"
                text: i18nc("@action:button", "Give a Key Access…")
                enabled: tab.problemCode === "" || editor.text.trim() === ""
                onClicked: keyGrantDialog.start(editor.text)
            }
        }

        AccentButton {
            kind: "destructiveOutline"
            implicitHeight: Tokens.controlHeightMedium
            text: i18nc("@action:button", "Remove Policy…")
            icon.name: "edit-delete"
            enabled: tab.loaded && !tab.stale && tab.saved !== "" && !tab.busy
            onClicked: removeConfirm.open()
        }
        HintLabel {
            Layout.fillWidth: true
            text: i18nc("@info", "Removing asks for confirmation: access granted by the policy (for example public reads) stops at once.")
        }
    }

    ColumnLayout {
        Layout.fillWidth: true
        Layout.fillHeight: true
        Layout.rightMargin: Tokens.pageMargin
        Layout.topMargin: Tokens.px(20)
        Layout.bottomMargin: Tokens.pageMargin
        spacing: Tokens.spacingLarge

        MessageBanner {
            Layout.fillWidth: true
            visible: tab.partialNote !== ""
            tone: "info"
            text: tab.partialNote
        }
        MessageBanner {
            objectName: "policyChangePending"
            Layout.fillWidth: true
            visible: tab.changePending
            tone: "info"
            text: i18np("This provider applies policy changes within about %1 second: until then some requests may still follow the old policy.",
                        "This provider applies policy changes within about %1 seconds: until then some requests may still follow the old policy.",
                        tab.delaySeconds)
            onVisibleChanged: if (!visible) tab.changePending = false
            showCloseButton: true
            onCloseRequested: tab.changePending = false
        }
        MessageBanner {
            objectName: "policyError"
            Layout.fillWidth: true
            visible: tab.error !== ""
            tone: "negative"
            text: tab.error
            QQC2.Button {
                objectName: "reloadPolicy"
                text: i18nc("@action:button", "Reload Policy")
                icon.name: "view-refresh"
                implicitHeight: Tokens.controlHeightMedium
                visible: !tab.loaded || tab.stale
                enabled: !tab.busy
                onClicked: tab.load()
            }
        }

        RowLayout {
            Layout.fillWidth: true
            spacing: Tokens.spacing
            QQC2.Label {
                text: i18nc("@label", "Policy (JSON)")
                font.weight: Font.DemiBold
                Layout.fillWidth: true
            }
            QQC2.ToolButton {
                objectName: "policyFind"
                icon.name: "edit-find"
                text: i18nc("@action:button", "Find…")
                visible: !editor.searching
                QQC2.ToolTip.text: i18nc("@info:tooltip", "Find in the policy (Ctrl+F)")
                QQC2.ToolTip.visible: hovered
                onClicked: editor.openSearch()
            }
        }
        CodeEditor {
            id: editor
            objectName: "policyEditor"
            Layout.fillWidth: true
            Layout.fillHeight: true
            Layout.minimumHeight: Tokens.px(160)
            syntax: "JSON"
            readOnly: !tab.loaded
            invalid: problem.visible
            errorLine: problem.visible && tab.problemParams && tab.problemParams.line ? tab.problemParams.line : 0
            placeholderText: "{ \"Version\": \"2012-10-17\", \"Statement\": [ … ] }"
            onTextChanged: tab.scheduleCheck()
        }

        MessageBanner {
            id: problem
            objectName: "policyProblem"
            Layout.fillWidth: true
            visible: tab.problemCode !== "" && editor.text.trim() !== ""
            tone: "negative"
            text: BackendTexts.detail(tab.problemCode, tab.problemParams)
        }

        MessageBanner {
            objectName: "policyRisks"
            Layout.fillWidth: true
            visible: tab.checked && tab.risks.length > 0 && editor.text !== tab.saved
            tone: "warning"
            title: i18nc("@title", "Saving asks for confirmation")
            text: tab.riskTexts()
        }

        Card {
            Layout.fillWidth: true
            contentSpacing: 0
            RowLayout {
                Layout.fillWidth: true
                spacing: Tokens.px(10)
                HintLabel {
                    Layout.fillWidth: true
                    text: editor.text === tab.saved ? i18nc("@info", "The text matches the saved policy.")
                        : tab.problemCode !== "" && editor.text.trim() !== "" ? i18nc("@info", "The text differs from the saved one. You can save after fixing the error.")
                        : i18nc("@info", "The text differs from the saved one.")
                }
                QQC2.Button {
                    text: i18nc("@action:button", "Revert")
                    implicitHeight: Tokens.controlHeightLarge
                    enabled: editor.text !== tab.saved
                    onClicked: editor.setText(tab.saved)
                }
                AccentButton {
                    objectName: "savePolicy"
                    text: i18nc("@action:button", "Save Policy")
                    implicitHeight: Tokens.controlHeightLarge
                    enabled: tab.loaded && !tab.stale && !tab.busy && tab.valid && editor.text !== tab.saved
                    onClicked: tab.requestSave()
                }
            }
        }
    }

    DangerConfirm {
        id: riskConfirm
        objectName: "policyRiskConfirm"
        // The confirmation of the text checked when the dialog opened.
        property string pending: ""
        title: i18nc("@title:dialog", "Save Bucket Policy")
        message: i18n("Saving this policy of “%1” takes effect at once:", tab.bucket) + "\n\n" + tab.riskTexts()
        confirmText: tab.confirmByName ? tab.bucket : ""
        actionText: i18nc("@action:button", "Save Policy")
        onAboutToShow: pending = tab.confirmation
        onConfirmed: tab.save(pending)
    }

    KeyGrantDialog {
        id: keyGrantDialog
        objectName: "keyGrantDialog"
        connectionId: tab.connectionId
        bucket: tab.bucket
        params: tab.keyGrantParams
        onGrantAdded: policy => editor.setText(policy)
    }

    DangerConfirm {
        id: removeConfirm
        title: i18nc("@title:dialog", "Remove Bucket Policy")
        message: i18n("Remove the policy of “%1”? Access granted by it (for example public reads) stops immediately.", tab.bucket)
        actionText: i18nc("@action:button", "Remove Policy")
        onConfirmed: tab.removePolicy()
    }
}

// SPDX-License-Identifier: Apache-2.0
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

AppDialog {
    id: dialog

    property int index: -1
    // Settings of the stored rule this editor does not show (kept by the backend
    // under the same rule ID, so the ID is read-only for such rules).
    property var extra: []
    readonly property bool hasExtra: extra.length > 0
    signal ruleAccepted(int index, var rule)

    property string connectionId
    property string bucket
    // lifecycle params of the bucket's profile: {maxDays, maxNewerVersions, abortIncomplete,
    // tagFilters, noncurrent, …}. Fields the provider lacks are hidden unless the rule has a value.
    property var limits: ({})

    // What bucket.checkLifecycleRule found with the rule as it is now.
    property string problemCode: ""
    property var problemParams: ({})
    property bool checked: false
    property var validatedRule: null
    property var originalTags: ({})
    property string originalTagsText: ""
    property string checkError: ""
    property int checkSeq: 0
    readonly property bool valid: !!validatedRule
    readonly property bool showNoncurrent: limits.noncurrent !== false || noncurrent.value > 0
    // A stored value stays visible, so that it can be removed.
    readonly property bool showAbort: limits.abortIncomplete !== false || abort.value > 0

    title: index < 0 ? i18nc("@title:dialog", "New Lifecycle Rule") : i18nc("@title:dialog", "Edit Lifecycle Rule")
    preferredWidth: Tokens.px(640)
    footerNote: i18nc("@info", "The rule reaches the server after “Save Rules”.")
    primaryAction: Kirigami.Action {
        text: i18nc("@action:button", "OK")
        enabled: dialog.valid
        onTriggered: { dialog.ruleAccepted(dialog.index, dialog.validatedRule); dialog.close() }
    }

    function edit(i, rule) {
        index = i
        const r = rule || { id: "", enabled: true, prefix: "", tags: {} }
        extra = r.extra || []
        idField.text = r.id
        enabledBox.checked = r.enabled
        prefixField.text = r.prefix || ""
        originalTags = r.tags || {}
        originalTagsText = Object.keys(originalTags).map(k => k + "=" + originalTags[k]).join("\n")
        tagsField.text = originalTagsText
        expiration.value = r.expirationDays || 0
        markers.checked = !!r.expiredDeleteMarker
        noncurrent.value = r.noncurrentDays || 0
        keepNewer.value = r.noncurrentNewerVersions || 0
        abort.value = r.abortIncompleteDays || 0
        open()
        check()
    }

    onConnectionIdChanged: scheduleCheck()
    onBucketChanged: scheduleCheck()

    function scheduleCheck() {
        ++checkSeq
        validatedRule = null
        checked = false
        checkTimer.restart()
    }

    function check() {
        checkTimer.stop()
        const seq = ++checkSeq
        validatedRule = null
        checkError = ""
        const rule = buildRule()
        const params = { connectionId: connectionId, bucket: bucket, rule: rule }
        const changedTags = tagsField.text !== originalTagsText
        if (changedTags)
            params.tagsText = tagsField.text
        else if (Object.keys(originalTags).length > 0)
            rule.tags = originalTags
        Api.bucketCheckLifecycleRule(params, (r, err) => {
            if (seq !== dialog.checkSeq)
                return
            checkError = err ? BackendTexts.errorText(err) : ""
            problemCode = err ? "" : (r.reason || "")
            problemParams = err ? ({}) : (r.params || ({}))
            checked = !err
            if (!err && !r.reason) {
                if (changedTags && r.tags && Object.keys(r.tags).length > 0)
                    rule.tags = r.tags
                validatedRule = rule
            }
        })
    }

    Timer {
        id: checkTimer
        interval: 250
        onTriggered: dialog.check()
    }

    function buildRule() {
        const r = { id: idField.text.trim(), enabled: enabledBox.checked, prefix: prefixField.text }
        if (expiration.value > 0) r.expirationDays = expiration.value
        if (markers.checked) r.expiredDeleteMarker = true
        if (noncurrent.value > 0) r.noncurrentDays = noncurrent.value
        if (noncurrent.value > 0 && keepNewer.value > 0) r.noncurrentNewerVersions = keepNewer.value
        if (abort.value > 0) r.abortIncompleteDays = abort.value
        if (hasExtra) r.extra = extra
        return r
    }

    component FieldLabel: QQC2.Label {
        font.weight: Font.Medium
    }

    // A labelled row of the actions card: the label on the left, the control on the right.
    component ActionRow: RowLayout {
        property alias label: rowLabel.text
        property bool indented: false
        default property alias control: controlSlot.data
        Layout.fillWidth: true
        Layout.leftMargin: indented ? Tokens.spacingHuge : 0
        spacing: Tokens.spacingLarge
        QQC2.Label {
            id: rowLabel
            Layout.fillWidth: true
            wrapMode: Text.Wrap
        }
        RowLayout {
            id: controlSlot
            spacing: Tokens.spacing
        }
    }

    ColumnLayout {
        spacing: Tokens.px(18)

        MessageBanner {
            Layout.fillWidth: true
            visible: dialog.hasExtra
            tone: "info"
            text: i18n("This rule has settings this editor does not show (for example an object size filter or transitions). They are kept when you save; the rule ID cannot be changed.")
        }

        RowLayout {
            Layout.fillWidth: true
            spacing: Tokens.spacingXLarge
            ColumnLayout {
                Layout.fillWidth: true
                spacing: Tokens.spacingMedium
                FieldLabel { text: i18nc("@label:textbox", "Rule ID:") }
                QQC2.TextField {
                    id: idField
                    objectName: "ruleId"
                    Layout.fillWidth: true
                    implicitHeight: Tokens.controlHeightLarge
                    readOnly: dialog.hasExtra
                    onTextChanged: dialog.scheduleCheck()
                }
            }
            QQC2.CheckBox {
                id: enabledBox
                Layout.alignment: Qt.AlignBottom
                implicitHeight: Tokens.controlHeightLarge
                onCheckedChanged: dialog.scheduleCheck()
                text: i18nc("@option:check", "Enabled")
            }
        }

        Card {
            Layout.fillWidth: true
            title: i18nc("@title:group", "Applies to")

            ColumnLayout {
                Layout.fillWidth: true
                spacing: Tokens.spacingMedium
                FieldLabel { text: i18nc("@label:textbox", "Prefix:") }
                QQC2.TextField {
                    id: prefixField
                    Layout.fillWidth: true
                    implicitHeight: Tokens.controlHeightLarge
                    placeholderText: i18nc("@info:placeholder", "empty = whole bucket")
                    font: Tokens.monoFont
                    onTextChanged: dialog.scheduleCheck()
                }
                HintLabel {
                    Layout.fillWidth: true
                    text: i18nc("@info", "Leave empty to apply the rule to the whole bucket.")
                }
            }
            ColumnLayout {
                Layout.fillWidth: true
                visible: dialog.limits.tagFilters !== false || tagsField.text !== ""
                spacing: Tokens.spacingMedium
                FieldLabel { text: i18nc("@label:textbox", "Tags (key=value per line):") }
                QQC2.TextArea {
                    id: tagsField
                    objectName: "ruleTags"
                    Layout.fillWidth: true
                    Layout.preferredHeight: Tokens.px(64)
                    font: Tokens.monoFont
                    onTextChanged: dialog.scheduleCheck()
                }
            }
        }

        Card {
            Layout.fillWidth: true
            title: i18nc("@title:group", "Actions (0 = off)")
            contentSpacing: Tokens.spacingMedium

            ActionRow {
                label: i18nc("@label:spinbox", "Delete objects after, days:")
                QQC2.SpinBox {
                    id: expiration
                    objectName: "ruleExpiration"
                    implicitHeight: Tokens.controlHeightMedium
                    from: 0; to: dialog.limits.maxDays || 0
                    onValueChanged: dialog.scheduleCheck()
                }
            }
            Kirigami.Separator { Layout.fillWidth: true; visible: markers.visible }
            QQC2.CheckBox {
                id: markers
                objectName: "ruleMarkers"
                visible: dialog.limits.noncurrent !== false || checked
                text: i18nc("@option:check", "Remove delete markers that have no versions left")
                onCheckedChanged: dialog.scheduleCheck()
            }
            Kirigami.Separator { Layout.fillWidth: true; visible: dialog.showNoncurrent }
            ActionRow {
                visible: dialog.showNoncurrent
                label: i18nc("@label:spinbox", "Delete old versions after, days:")
                QQC2.SpinBox {
                    id: noncurrent
                    objectName: "ruleNoncurrent"
                    implicitHeight: Tokens.controlHeightMedium
                    from: 0; to: dialog.limits.maxDays || 0
                    onValueChanged: dialog.scheduleCheck()
                }
            }
            ActionRow {
                visible: dialog.showNoncurrent
                indented: true
                label: i18nc("@label:spinbox", "…but keep the newest:")
                QQC2.SpinBox {
                    id: keepNewer
                    implicitHeight: Tokens.controlHeightMedium
                    from: 0; to: dialog.limits.maxNewerVersions || 0
                    enabled: noncurrent.value > 0
                    onValueChanged: dialog.scheduleCheck()
                }
            }
            Kirigami.Separator { Layout.fillWidth: true; visible: dialog.showAbort }
            ActionRow {
                id: abortRow
                visible: dialog.showAbort
                label: i18nc("@label:spinbox", "Abort unfinished uploads after, days:")
                QQC2.SpinBox {
                    id: abort
                    objectName: "ruleAbort"
                    implicitHeight: Tokens.controlHeightMedium
                    from: 0; to: dialog.limits.maxDays || 0
                    onValueChanged: dialog.scheduleCheck()
                }
            }
        }

        MessageBanner {
            objectName: "ruleProblem"
            Layout.fillWidth: true
            visible: dialog.checkError !== "" || (dialog.checked && dialog.problemCode !== "")
            tone: "negative"
            text: dialog.checkError || BackendTexts.detail(dialog.problemCode, dialog.problemParams)
        }
    }
}

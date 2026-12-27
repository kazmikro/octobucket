// SPDX-License-Identifier: Apache-2.0
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

ColumnLayout {
    id: tab
    spacing: 0

    property string connectionId
    property string bucket
    property string partialNote
    // lifecycle params of the bucket's profile.
    property var limits: ({})

    property var rules: []
    property bool dirty: false
    property bool loading: false
    property string error: ""
    property var warnings: []
    property bool rawMode: false
    property string rawError: ""
    // The stored rules were read: only then is there something to edit, and
    // revision names what bucket.putLifecycle saves over.
    property bool loaded: false
    property string revision: ""
    // The backend refused a save over rules that changed since: reload first.
    property bool stale: false

    // Since when the rules of "Let the provider empty it" (BucketDeleteDialog) run, as
    // bucket.getLifecycle says ("" = not emptying).
    property string emptySince: ""
    // When the provider should have deleted what was there (backend estimate).
    property string emptyExpected: ""

    Component.onCompleted: load()

    function stopEmptying() {
        loading = true
        Api.bucketCancelEmpty({ connectionId: connectionId, bucket: bucket }, (r, err) => {
            loading = false
            if (err) {
                error = BackendTexts.errorText(err)
                return
            }
            load()
        })
    }

    function load() {
        loading = true
        Api.bucketGetLifecycle({ connectionId: connectionId, bucket: bucket }, (r, err) => {
            loading = false
            error = err ? BackendTexts.errorText(err) : ""
            loaded = !err
            stale = false
            revision = err ? "" : r.revision
            rules = err ? [] : r.rules
            emptySince = err ? "" : (r.emptySince || "")
            emptyExpected = err ? "" : (r.emptyExpected || "")
            dirty = false
            rawText.text = JSON.stringify(rules, null, 2)
        })
    }

    function setRules(list) {
        rules = list
        dirty = true
        rawText.text = JSON.stringify(rules, null, 2)
    }

    function save() {
        if (rawMode && !applyRaw())
            return
        loading = true
        Api.bucketPutLifecycle({ connectionId: connectionId, bucket: bucket, revision: revision, rules: rules }, (r, err) => {
            loading = false
            if (err) {
                error = BackendTexts.errorText(err)
                stale = err.detail === "lifecycleChanged"
                return
            }
            error = ""
            warnings = r.warnings
            dirty = false
            revision = r.revision || ""
            if (revision === "")
                load()
            if (warnings.length === 0)
                applicationWindow().showPassiveNotification(i18n("Lifecycle rules saved"))
        })
    }

    function applyRaw() {
        try {
            const parsed = JSON.parse(rawText.text)
            if (!Array.isArray(parsed))
                throw new Error(i18n("expected a list of rules"))
            rules = parsed
            rawError = ""
            return true
        } catch (e) {
            rawError = e.message
            return false
        }
    }

    function extraName(x) {
        switch (x) {
        case "objectSize": return i18nc("@info lifecycle setting", "object size filter")
        case "expirationDate": return i18nc("@info lifecycle setting", "expiration date")
        case "transitions": return i18nc("@info lifecycle setting", "storage class transitions")
        case "noncurrentTransitions": return i18nc("@info lifecycle setting", "old version transitions")
        }
        return x
    }

    function actionList(r) {
        const parts = []
        if (r.expirationDays) parts.push(i18np("delete objects after %1 day", "delete objects after %1 days", r.expirationDays))
        if (r.expiredDeleteMarker) parts.push(i18n("remove orphaned delete markers"))
        if (r.noncurrentDays) parts.push(i18np("delete old versions after %1 day", "delete old versions after %1 days", r.noncurrentDays)
                                         + (r.noncurrentNewerVersions ? " " + i18np("(keep the newest %1)", "(keep the newest %1)", r.noncurrentNewerVersions) : ""))
        if (r.abortIncompleteDays) parts.push(i18np("abort unfinished uploads after %1 day", "abort unfinished uploads after %1 days", r.abortIncompleteDays))
        return parts.map(t => t.charAt(0).toLocaleUpperCase() + t.slice(1))
    }

    QQC2.ScrollView {
        id: scroll
        Layout.fillWidth: true
        Layout.fillHeight: true
        contentWidth: availableWidth

        ColumnLayout {
            width: scroll.availableWidth
            spacing: 0

            ColumnLayout {
                Layout.fillWidth: true
                Layout.maximumWidth: Tokens.px(920)
                Layout.alignment: Qt.AlignHCenter
                Layout.leftMargin: Tokens.pageMargin
                Layout.rightMargin: Tokens.pageMargin
                Layout.topMargin: Tokens.px(20)
                Layout.bottomMargin: Tokens.pageMargin
                spacing: Tokens.px(14)

                MessageBanner {
                    Layout.fillWidth: true
                    visible: tab.partialNote !== ""
                    tone: "info"
                    text: tab.partialNote
                }
                MessageBanner {
                    objectName: "emptyingBanner"
                    Layout.fillWidth: true
                    visible: tab.emptySince !== "" && !tab.dirty
                    tone: "warning"
                    compact: false
                    text: i18n("Emptying is on since %1: the rules marked “Emptying” delete all objects, old versions and delete markers, also files uploaded later.",
                               Format.day(tab.emptySince))
                          + " " + i18n("A rule deletes an object only a day after it was written (counted to the next midnight UTC), and the provider applies rules about once a day, so expect the bucket to be empty around %1.",
                                       Format.day(tab.emptyExpected))
                          + " " + i18n("Stopping keeps what is still there; what the provider has deleted already does not come back.")
                    QQC2.Button {
                        objectName: "stopEmptying"
                        text: i18nc("@action:button", "Stop Emptying")
                        icon.name: "dialog-cancel"
                        implicitHeight: Tokens.controlHeightMedium
                        enabled: !tab.loading
                        onClicked: tab.stopEmptying()
                    }
                }
                // The emptying rules are there but turned off: they delete nothing,
                // writes are allowed, and Stop Emptying still removes them.
                MessageBanner {
                    objectName: "emptyingPausedBanner"
                    Layout.fillWidth: true
                    visible: tab.emptySince === "" && !tab.dirty && tab.rules.some(r => r.managed === "empty")
                    tone: "info"
                    text: i18n("The emptying rules are disabled, so they delete nothing and files can be written into the bucket. Enabling them empties the bucket again.")
                    QQC2.Button {
                        text: i18nc("@action:button", "Remove Emptying Rules")
                        icon.name: "edit-delete"
                        implicitHeight: Tokens.controlHeightMedium
                        enabled: !tab.loading
                        onClicked: tab.stopEmptying()
                    }
                }
                MessageBanner {
                    objectName: "lifecycleError"
                    Layout.fillWidth: true
                    visible: tab.error !== ""
                    tone: "negative"
                    text: tab.error
                    QQC2.Button {
                        objectName: "reloadLifecycle"
                        text: i18nc("@action:button", "Reload Rules")
                        icon.name: "view-refresh"
                        implicitHeight: Tokens.controlHeightMedium
                        visible: !tab.loaded || tab.stale
                        enabled: !tab.loading
                        onClicked: tab.load()
                    }
                }
                MessageBanner {
                    objectName: "lifecycleWarnings"
                    Layout.fillWidth: true
                    visible: tab.warnings.length > 0
                    tone: "warning"
                    text: i18n("Saved, but the server did not keep everything:") + "\n" + tab.warnings.join("\n")
                }

                RowLayout {
                    Layout.fillWidth: true
                    spacing: Tokens.spacingLarge
                    QQC2.Label {
                        Layout.fillWidth: true
                        wrapMode: Text.Wrap
                        lineHeight: 1.1
                        text: i18n("Rules delete objects, old versions or unfinished uploads automatically after a number of days.")
                        color: Tokens.secondaryText(Kirigami.Theme)
                    }
                    SegmentedControl {
                        objectName: "rawSwitch"
                        enabled: tab.loaded
                        currentValue: tab.rawMode ? "json" : "rules"
                        model: [
                            { value: "rules", text: i18nc("@option lifecycle editing mode", "Rules") },
                            { value: "json", text: i18nc("@option lifecycle editing mode", "JSON") }
                        ]
                        onActivated: value => {
                            if (value === "rules" && !tab.applyRaw())
                                return
                            tab.rawMode = value === "json"
                        }
                    }
                }

                Repeater {
                    model: tab.rawMode ? [] : tab.rules
                    delegate: Card {
                        id: ruleCard
                        required property var modelData
                        required property int index
                        Layout.fillWidth: true
                        RowLayout {
                            Layout.fillWidth: true
                            spacing: Tokens.spacingLarge
                            ColumnLayout {
                                Layout.fillWidth: true
                                Layout.alignment: Qt.AlignTop
                                spacing: Tokens.spacingMedium
                                Flow {
                                    Layout.fillWidth: true
                                    spacing: Tokens.spacing
                                    QQC2.Label { text: ruleCard.modelData.id; font: Tokens.cardTitleFont }
                                    Badge {
                                        text: ruleCard.modelData.enabled ? i18n("Enabled") : i18n("Disabled")
                                        tone: ruleCard.modelData.enabled ? "positive" : "neutral"
                                    }
                                    Badge {
                                        objectName: "ruleManaged"
                                        visible: ruleCard.modelData.managed === "empty"
                                        text: i18nc("@info lifecycle rule badge", "Emptying")
                                        tone: "warning"
                                    }
                                    Badge {
                                        objectName: "ruleExtra"
                                        visible: !!ruleCard.modelData.extra && ruleCard.modelData.extra.length > 0
                                        text: i18nc("@info lifecycle rule badge", "More settings")
                                        tone: "warning"
                                        QQC2.ToolTip.visible: extraHover.hovered
                                        QQC2.ToolTip.text: i18n("This rule also has settings this editor does not show: %1. They are kept when you save.",
                                                                (ruleCard.modelData.extra || []).map(tab.extraName).join(", "))
                                        HoverHandler { id: extraHover }
                                    }
                                }
                                RowLayout {
                                    Layout.fillWidth: true
                                    spacing: Tokens.spacingSmall
                                    HintLabel { text: i18nc("@info lifecycle rule scope", "Where:") }
                                    QQC2.Label {
                                        Layout.fillWidth: true
                                        wrapMode: Text.Wrap
                                        font: ruleCard.modelData.prefix ? Tokens.monoFont : Tokens.smallFont
                                        text: (ruleCard.modelData.prefix ? ruleCard.modelData.prefix : i18n("Whole bucket"))
                                              + (ruleCard.modelData.tags && Object.keys(ruleCard.modelData.tags).length > 0
                                                 ? " · " + Object.keys(ruleCard.modelData.tags).map(k => k + "=" + ruleCard.modelData.tags[k]).join(", ") : "")
                                    }
                                }
                                Repeater {
                                    model: tab.actionList(ruleCard.modelData)
                                    delegate: RowLayout {
                                        id: action
                                        required property string modelData
                                        Layout.fillWidth: true
                                        spacing: Tokens.spacing
                                        StatusDot {
                                            tone: "accent"
                                            size: Tokens.px(6)
                                            Layout.alignment: Qt.AlignTop
                                            Layout.topMargin: Tokens.px(7)
                                        }
                                        QQC2.Label {
                                            Layout.fillWidth: true
                                            wrapMode: Text.Wrap
                                            text: action.modelData
                                        }
                                    }
                                }
                            }
                            RowLayout {
                                Layout.alignment: Qt.AlignTop
                                spacing: Tokens.spacingMedium
                                QQC2.Button {
                                    icon.name: "document-edit"
                                    text: i18nc("@action:button", "Edit Rule")
                                    implicitHeight: Tokens.controlHeight
                                    onClicked: ruleDialog.edit(ruleCard.index, ruleCard.modelData)
                                }
                                QQC2.Button {
                                    icon.name: "edit-delete"
                                    icon.color: Kirigami.Theme.negativeTextColor
                                    text: i18nc("@action:button", "Remove Rule")
                                    display: QQC2.AbstractButton.IconOnly
                                    implicitWidth: Tokens.controlHeight
                                    implicitHeight: Tokens.controlHeight
                                    QQC2.ToolTip.text: text
                                    QQC2.ToolTip.visible: hovered
                                    QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                                    onClicked: tab.setRules(tab.rules.filter((r, i) => i !== ruleCard.index))
                                }
                            }
                        }
                    }
                }

                Kirigami.PlaceholderMessage {
                    Layout.fillWidth: true
                    visible: tab.loaded && !tab.rawMode && tab.rules.length === 0 && !tab.loading
                    icon.name: "chronometer"
                    text: i18n("No lifecycle rules")
                }

                QQC2.TextArea {
                    id: rawText
                    objectName: "lifecycleJson"
                    visible: tab.rawMode
                    Layout.fillWidth: true
                    Layout.preferredHeight: Tokens.px(360)
                    font: Tokens.monoFont
                    readOnly: !tab.loaded
                    onTextChanged: if (tab.rawMode) tab.dirty = true
                }
                MessageBanner {
                    visible: tab.rawMode && tab.rawError !== ""
                    Layout.fillWidth: true
                    tone: "negative"
                    text: i18n("Invalid JSON: %1", tab.rawError)
                }

                QQC2.Button {
                    objectName: "addRule"
                    visible: !tab.rawMode
                    text: i18nc("@action:button", "Add Rule…")
                    icon.name: "list-add"
                    implicitHeight: Tokens.controlHeightMedium
                    enabled: tab.loaded
                    onClicked: ruleDialog.edit(-1, null)
                }
            }
        }
    }

    Card {
        Layout.fillWidth: true
        Layout.maximumWidth: Tokens.px(920)
        Layout.alignment: Qt.AlignHCenter
        Layout.leftMargin: Tokens.pageMargin
        Layout.rightMargin: Tokens.pageMargin
        Layout.bottomMargin: Tokens.pageMargin
        contentSpacing: 0

        RowLayout {
            Layout.fillWidth: true
            spacing: Tokens.spacingLarge
            StatusDot { tone: tab.dirty ? "warning" : "neutral" }
            QQC2.Label {
                Layout.fillWidth: true
                wrapMode: Text.Wrap
                text: tab.dirty ? i18nc("@info", "There are unsaved changes. They reach the server when you save.")
                                : i18nc("@info", "No unsaved changes.")
            }
            QQC2.BusyIndicator { visible: tab.loading; running: visible; implicitHeight: saveButton.implicitHeight }
            QQC2.Button {
                text: i18nc("@action:button", "Revert")
                implicitHeight: Tokens.controlHeightLarge
                enabled: tab.dirty && !tab.loading
                onClicked: tab.load()
            }
            AccentButton {
                id: saveButton
                objectName: "saveLifecycle"
                text: i18nc("@action:button", "Save Rules")
                implicitHeight: Tokens.controlHeightLarge
                enabled: tab.loaded && !tab.stale && tab.dirty && !tab.loading
                onClicked: tab.save()
            }
        }
    }

    LifecycleRuleDialog {
        id: ruleDialog
        objectName: "ruleDialog"
        connectionId: tab.connectionId
        bucket: tab.bucket
        limits: tab.limits
        onRuleAccepted: (index, rule) => {
            const list = tab.rules.slice()
            if (index < 0)
                list.push(rule)
            else
                list[index] = rule
            tab.setRules(list)
        }
    }
}

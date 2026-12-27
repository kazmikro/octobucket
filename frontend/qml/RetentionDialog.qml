// SPDX-License-Identifier: Apache-2.0
// Set or change the retention of one object version. What the change does
// and needs (the date by the backend's clock, the modes the version may get,
// a bypass, a confirmation) is the answer of object.checkRetention.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

AppDialog {
    id: dialog

    property string connectionId
    property string bucket
    property string key
    property string versionId
    property string currentMode
    property var currentUntil: null
    // objectLock params of the bucket's profile: {modes, maxDays, maxYears}.
    property var limits: ({})
    readonly property var modes: limits.modes || []
    readonly property string selectedMode: modes[modeCombo.currentIndex] || ""
    signal saved()

    property string error: ""
    property bool busy: false
    // The answer of object.checkRetention for the inputs as they are now;
    // null while a check is pending.
    property var plan: null
    readonly property var until: plan && plan.retainUntil ? new Date(plan.retainUntil) : null
    readonly property string confirmName: Format.baseName(key)
    readonly property bool confirmed: !plan || !plan.requiresConfirmation || confirmField.text === confirmName

    title: i18nc("@title:dialog", "Object Retention")
    preferredWidth: Kirigami.Units.gridUnit * 26
    closePolicy: busy ? QQC2.Popup.NoAutoClose : QQC2.Popup.CloseOnEscape | QQC2.Popup.CloseOnPressOutside
    cancelEnabled: !busy
    primaryAction: Kirigami.Action {
        text: i18nc("@action:button", "Apply")
        enabled: !dialog.busy && !!dialog.plan && !dialog.plan.reason && dialog.confirmed
        onTriggered: dialog.save()
    }

    function edit(info) {
        key = info.key
        versionId = info.versionId || ""
        currentMode = info.lockMode || ""
        currentUntil = info.retainUntil ? new Date(info.retainUntil) : null
        modeCombo.currentIndex = Math.max(0, modes.indexOf(currentMode))
        bypass.checked = false
        confirmField.text = ""
        error = ""
        plan = null
        check()
        open()
    }

    function params() {
        const p = {
            connectionId: connectionId, bucket: bucket, key: key, versionId: versionId,
            mode: selectedMode, bypassGovernance: bypass.checked
        }
        if (unitCombo.currentIndex === 0)
            p.days = period.value
        else
            p.hours = period.value
        return p
    }

    // keepError: the error of a refused save stays shown.
    function check(keepError) {
        const p = params()
        Api.objectCheckRetention(p, (r, err) => {
            if (JSON.stringify(p) !== JSON.stringify(params()))
                return
            plan = err ? null : r
            if (err || !keepError)
                error = err ? BackendTexts.errorText(err) : ""
        })
    }

    // A confirmation is of the change as it was checked (the backend takes
    // it for those inputs only): any edit asks for it again.
    function changed() {
        confirmField.text = ""
        plan = null
        checkTimer.restart()
    }

    Timer {
        id: checkTimer
        interval: 250
        onTriggered: dialog.check()
    }

    function save() {
        busy = true
        const p = params()
        if (plan.requiresConfirmation)
            p.confirmation = plan.confirmation
        Api.objectPutRetention(p, (r, err) => {
            busy = false
            if (err) {
                error = BackendTexts.errorText(err)
                confirmField.text = ""
                plan = null
                check(true)
                return
            }
            dialog.saved()
            dialog.close()
        })
    }

    ColumnLayout {
        enabled: !dialog.busy
        spacing: Tokens.spacingLarge

        HintLabel {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            text: dialog.currentMode ? i18n("Current: %1", i18n("%1 until %2", dialog.currentMode, Format.dateTime(dialog.currentUntil)))
                                     : i18n("Current: %1", i18n("none"))
        }

        RowLayout {
            spacing: Tokens.spacingXLarge
            Layout.fillWidth: true

            ColumnLayout {
                spacing: Tokens.spacingMedium
                Layout.alignment: Qt.AlignTop
                QQC2.Label {
                    text: i18nc("@label:listbox", "Mode")
                    font.weight: Font.Medium
                }
                QQC2.ComboBox {
                    id: modeCombo
                    objectName: "retentionMode"
                    implicitHeight: Tokens.controlHeightMedium
                    model: dialog.modes
                    enabled: !!dialog.plan && dialog.plan.modes.length > 1
                    onActivated: dialog.changed()
                }
            }
            ColumnLayout {
                spacing: Tokens.spacingMedium
                Layout.alignment: Qt.AlignTop
                QQC2.Label {
                    text: i18nc("@label:spinbox", "Retain for")
                    font.weight: Font.Medium
                }
                RowLayout {
                    spacing: Tokens.spacing
                    QQC2.SpinBox {
                        id: period
                        objectName: "retentionPeriod"
                        implicitHeight: Tokens.controlHeightMedium
                        from: 1; to: Math.max(1, dialog.limits.maxDays || 0); value: 30
                        onValueModified: dialog.changed()
                    }
                    QQC2.ComboBox {
                        id: unitCombo
                        objectName: "retentionUnit"
                        implicitHeight: Tokens.controlHeightMedium
                        model: [i18nc("@item:inlistbox", "days"), i18nc("@item:inlistbox", "hours")]
                        onActivated: dialog.changed()
                    }
                }
            }
        }

        Rectangle {
            Layout.fillWidth: true
            implicitHeight: untilRow.implicitHeight + 2 * Tokens.spacing
            radius: Tokens.radiusSmall
            color: Tokens.subtleBackground(Kirigami.Theme)
            border.width: 1
            border.color: Tokens.separatorColor(Kirigami.Theme)

            RowLayout {
                id: untilRow
                anchors.fill: parent
                anchors.leftMargin: Tokens.bannerPaddingH
                anchors.rightMargin: Tokens.bannerPaddingH
                spacing: Tokens.spacing
                HintLabel {
                    text: i18n("Until:")
                    Layout.fillWidth: true
                }
                QQC2.Label {
                    objectName: "retentionUntil"
                    text: dialog.until ? Format.dateTime(dialog.until) : "…"
                    font: Tokens.panelTitleFont
                }
            }
        }

        OptionCard {
            id: bypass
            objectName: "retentionBypass"
            visible: !!dialog.plan && !!dialog.plan.requiresBypass
            checkable: true
            indicatorKind: "check"
            title: i18nc("@option:check", "Bypass governance retention to shorten it")
            description: i18n("The new period is shorter than the current one. Your credentials must be allowed to bypass governance retention.")
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            onToggled: dialog.changed()
        }
        HintLabel {
            objectName: "retentionProblem"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: !!dialog.plan && !!dialog.plan.reason
            text: dialog.plan && dialog.plan.reason ? BackendTexts.detail(dialog.plan.reason, dialog.plan.params) : ""
            color: Tokens.toneText(Kirigami.Theme, "negative")
        }

        MessageBanner {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: !!dialog.plan && !!dialog.plan.requiresConfirmation
            tone: "warning"
            text: i18n("COMPLIANCE retention can only be extended. Nobody can delete this version before the date.")
        }
        ColumnLayout {
            visible: !!dialog.plan && !!dialog.plan.requiresConfirmation
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true

            QQC2.Label {
                text: i18nc("@label:textbox", "Type “%1” to confirm:", dialog.confirmName)
                font.weight: Font.Medium
                wrapMode: Text.Wrap
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
            QQC2.TextField {
                id: confirmField
                objectName: "complianceConfirmName"
                implicitHeight: Tokens.controlHeightLarge
                font: Tokens.monoFont
                Layout.fillWidth: true
                placeholderText: dialog.confirmName
            }
        }

        MessageBanner {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.error !== ""
            tone: "negative"
            text: dialog.error
        }
    }
}

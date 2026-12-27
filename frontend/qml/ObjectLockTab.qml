// SPDX-License-Identifier: Apache-2.0
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

QQC2.ScrollView {
    id: tab
    objectName: "objectLockTab"

    property string connectionId
    property string bucket
    property string partialNote
    // objectLock params of the bucket's profile: {modes, maxDays, maxYears}.
    property var limits: ({})

    property var config: null
    property string error: ""
    property bool busy: false
    // The answer of bucket.checkObjectLockDefault for the inputs as they are
    // now (the date an object written now would get, the period in both
    // units, whether it needs a confirmation, a problem); null while pending.
    property var plan: null

    contentWidth: availableWidth
    Component.onCompleted: load()

    function load() {
        Api.bucketGetObjectLock({ connectionId: connectionId, bucket: bucket }, (r, err) => {
            error = err ? BackendTexts.errorText(err) : ""
            config = err ? null : r
            if (r) {
                modeCombo.currentIndex = Math.max(0, modeValues.indexOf(r.mode || ""))
                unitCombo.currentIndex = r.years ? 1 : 0
                unitIndex = unitCombo.currentIndex
                period.to = r.years ? maxYears : maxDays
                period.value = r.years || r.days || 30
                check()
            }
        })
    }

    function params() {
        const p = { connectionId: connectionId, bucket: bucket, mode: selectedMode }
        if (selectedMode !== "") {
            if (unitIndex === 0) p.days = period.value
            else p.years = period.value
        }
        return p
    }

    function check() {
        const p = params()
        Api.bucketCheckObjectLockDefault(p, (r, err) => {
            if (JSON.stringify(p) !== JSON.stringify(params()))
                return
            plan = err ? null : r
            if (err)
                error = BackendTexts.errorText(err)
        })
    }

    function changed() {
        plan = null
        checkTimer.restart()
    }

    Timer {
        id: checkTimer
        interval: 250
        onTriggered: tab.check()
    }

    readonly property int maxDays: limits.maxDays || 0
    readonly property int maxYears: limits.maxYears || 0
    // "" (no default retention) and the modes the provider offers.
    readonly property var modeValues: [""].concat(limits.modes || [])
    readonly property string selectedMode: modeValues[modeCombo.currentIndex] || ""
    readonly property var retainUntil: plan && plan.retainUntil ? new Date(plan.retainUntil) : null

    // Switching days ↔ years takes the same period in the other unit from
    // the backend's answer instead of reinterpreting the number.
    function changeUnit(index) {
        if (index === unitIndex)
            return
        const same = plan ? (index === 1 ? plan.years : plan.days) : 0
        unitIndex = index
        period.to = index === 1 ? maxYears : maxDays
        if (same)
            period.value = same
        changed()
    }
    property int unitIndex: 0

    // A default nobody can undo is confirmed with the bucket name.
    function requestSave() {
        if (plan && !!plan.requiresConfirmation)
            complianceConfirm.open()
        else
            save()
    }

    function save() {
        busy = true
        Api.bucketSetObjectLockDefault(params(), (r, err) => {
            busy = false
            if (err) {
                error = BackendTexts.errorText(err)
                return
            }
            error = ""
            load()
            applicationWindow().showPassiveNotification(i18n("Default retention saved"))
        })
    }

    // The chosen mode: an index into modeValues (0 = no default retention).
    QtObject {
        id: modeCombo
        objectName: "lockMode"
        property int currentIndex: 0
    }

    function modeDescription(mode) {
        switch (mode) {
        case "": return i18nc("@info lock mode", "New versions are not protected automatically. Retention can still be set on a single version.")
        case "GOVERNANCE": return i18nc("@info lock mode", "Only users with the special bypass permission can delete a version before the period ends.")
        case "COMPLIANCE": return i18nc("@info lock mode", "Nobody can delete a version or shorten the period, including the account owner.")
        }
        return ""
    }

    ColumnLayout {
        width: tab.availableWidth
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
                visible: tab.error !== ""
                tone: "negative"
                text: tab.error
            }
            MessageBanner {
                Layout.fillWidth: true
                visible: tab.partialNote !== ""
                tone: "info"
                text: tab.partialNote
            }

            Card {
                objectName: "lockDisabled"
                Layout.fillWidth: true
                visible: !!tab.config && !tab.config.enabled
                Kirigami.PlaceholderMessage {
                    Layout.fillWidth: true
                    icon.name: "object-unlocked"
                    text: i18n("Object Lock is not enabled for this bucket")
                    explanation: i18n("Object Lock can only be chosen when a bucket is created. Create a new bucket with Object Lock to protect objects from deletion.")
                }
            }

            MessageBanner {
                objectName: "lockEnabled"
                Layout.fillWidth: true
                visible: !!tab.config && tab.config.enabled
                tone: "positive"
                iconName: "object-locked"
                title: i18n("Object Lock is enabled for this bucket")
                text: i18n("A version under retention or legal hold cannot be deleted until the retention ends or the hold is removed. The bucket can only be deleted once all its versions are gone. Object Lock cannot be turned off.")
            }

            Card {
                Layout.fillWidth: true
                visible: !!tab.config && tab.config.enabled
                contentSpacing: Tokens.spacingXLarge
                title: i18nc("@title:group", "Default retention")
                subtitle: i18n("Default retention applies to every new object version written to the bucket.")

                ColumnLayout {
                    Layout.fillWidth: true
                    spacing: Tokens.spacing
                    QQC2.Label {
                        text: i18nc("@label:listbox", "Default mode:")
                        font.weight: Font.DemiBold
                    }
                    Repeater {
                        model: tab.modeValues
                        delegate: OptionCard {
                            id: modeOption
                            required property string modelData
                            required property int index
                            Layout.fillWidth: true
                            title: modelData === "" ? i18nc("@item:inlistbox retention", "No default retention") : modelData
                            description: tab.modeDescription(modelData)
                            checked: modeCombo.currentIndex === index
                            onClicked: {
                                modeCombo.currentIndex = index
                                tab.changed()
                            }
                        }
                    }
                }

                RowLayout {
                    Layout.fillWidth: true
                    spacing: Tokens.spacing
                    enabled: modeCombo.currentIndex > 0
                    QQC2.Label {
                        text: i18nc("@label:spinbox", "Retain for:")
                        font.weight: Font.DemiBold
                    }
                    QQC2.SpinBox {
                        id: period
                        objectName: "lockPeriod"
                        implicitHeight: Tokens.controlHeightLarge
                        from: 1; to: tab.maxDays; value: 30
                        onValueModified: tab.changed()
                    }
                    QQC2.ComboBox {
                        id: unitCombo
                        objectName: "lockUnit"
                        implicitHeight: Tokens.controlHeightLarge
                        model: [i18nc("@item:inlistbox", "days"), i18nc("@item:inlistbox", "years")]
                        onActivated: index => tab.changeUnit(index)
                    }
                    HintLabel {
                        Layout.fillWidth: true
                        Layout.leftMargin: Tokens.spacing
                        visible: !!tab.retainUntil && tab.selectedMode !== ""
                        text: tab.retainUntil ? i18nc("@info %1 date and time", "An object uploaded now is protected until %1.", Format.dateTime(tab.retainUntil)) : ""
                    }
                }

                MessageBanner {
                    objectName: "lockProblem"
                    Layout.fillWidth: true
                    visible: !!tab.plan && !!tab.plan.reason
                    tone: "negative"
                    text: tab.plan && tab.plan.reason ? BackendTexts.detail(tab.plan.reason, tab.plan.params) : ""
                }
                MessageBanner {
                    Layout.fillWidth: true
                    visible: !!tab.plan && !!tab.plan.requiresConfirmation
                    tone: "warning"
                    text: i18n("COMPLIANCE cannot be shortened or removed by anyone, including the account owner, until it expires. Objects written during that time cannot be deleted.")
                }

                RowLayout {
                    Layout.fillWidth: true
                    Item { Layout.fillWidth: true }
                    AccentButton {
                        objectName: "saveLock"
                        text: i18nc("@action:button", "Save Default Retention")
                        implicitHeight: Tokens.controlHeightLarge
                        enabled: !tab.busy && tab.maxDays > 0 && !!tab.plan && !tab.plan.reason
                        onClicked: tab.requestSave()
                    }
                }
            }
        }
    }

    DangerConfirm {
        id: complianceConfirm
        objectName: "complianceConfirm"
        title: i18nc("@title:dialog", "Set COMPLIANCE Retention")
        message: i18n("Every new object version written to “%1” will be locked for %2 (an object uploaded now: until %3). Nobody can delete it or shorten that, including the account owner, and its storage keeps being billed. Type the bucket name to confirm.",
                      tab.bucket,
                      tab.unitIndex === 0 ? i18np("%1 day", "%1 days", period.value) : i18np("%1 year", "%1 years", period.value),
                      tab.retainUntil ? Format.dateTime(tab.retainUntil) : "…")
        confirmText: tab.bucket
        actionText: i18nc("@action:button", "Set COMPLIANCE")
        onConfirmed: tab.save()
    }
}

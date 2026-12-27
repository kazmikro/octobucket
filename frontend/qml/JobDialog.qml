// SPDX-License-Identifier: Apache-2.0
// New / edit sync job (design "Задание — редактор"), in three steps:
// from ⇄ to, what to do and the name; which files; transfer and protection.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts
import "Format.js" as Format

AppDialog {
    id: dialog

    property string jobId: "" // "" = new job
    signal saved(string id, bool created)

    property string mode: "sync"
    property bool nameTouched: false
    // "main" | "files" | "options"
    property string step: "main"
    readonly property bool optionsOpen: step === "options"
    readonly property bool filtersOpen: step === "files"
    // filters.value() as of the last edit, for the folder file counts.
    property var filterValue: ({})
    property string error: ""
    property bool busy: false
    property var buckets: []
    property bool bucketsLoading: false
    // Saved SSE-C keys: [{id, name, fingerprint}].
    property var keys: []
    // job.defaults: the mode and options of a new job, and the ranges of
    // the options.
    property var defaults: null
    readonly property var limits: defaults ? defaults.limits : null
    property int openSeq: 0
    property bool checksum: false

    Component.onCompleted: withDefaults(() => {})

    // apply gets the defaults once known (at once when they are), unless
    // the dialog was opened again meanwhile.
    function withDefaults(apply) {
        if (defaults) {
            apply(defaults)
            return
        }
        const seq = openSeq
        Api.jobDefaults({}, (r, err) => {
            if (err)
                return
            defaults = r
            if (seq === openSeq)
                apply(r)
        })
    }

    readonly property bool canSave: !busy && nameField.text.trim() !== "" && source.valid && dest.valid
                                    && problemCode === ""
    readonly property string autoName: (source.label || "…") + " → " + (dest.label || "…")

    title: jobId === "" ? i18nc("@title:dialog", "New Sync Job") : i18nc("@title:dialog", "Edit Sync Job")
    // Kirigami.Dialog takes max(preferredWidth, content width): every text that
    // could grow (warning, descriptions, option summary) has a tiny preferred
    // width and wraps or elides instead, so the dialog keeps this width.
    preferredWidth: Tokens.px(820)
    leftPadding: Tokens.pageMarginLarge + __borderWidth
    rightPadding: Tokens.pageMarginLarge + __borderWidth
    topPadding: Tokens.px(20)
    bottomPadding: Tokens.px(20)

    footerNote: jobId === "" ? i18n("Before the first run you will see the list of changes.") : ""
    primaryAction: Kirigami.Action {
        text: dialog.jobId === "" ? i18nc("@action:button", "Create Job") : i18nc("@action:button", "Save")
        icon.name: dialog.jobId === "" ? "list-add" : "document-save"
        enabled: dialog.canSave
        onTriggered: dialog.save()
    }

    // Title and the steps; the steps stay in place while the body scrolls.
    header: QQC2.Control {
        Kirigami.Theme.colorSet: Kirigami.Theme.View
        Kirigami.Theme.inherit: false
        leftPadding: 0
        rightPadding: 0
        topPadding: 0
        bottomPadding: 0
        // The dialog's width is preferredWidth: the tabs fill it rather than size it.
        implicitWidth: 0
        implicitHeight: titleRow.implicitHeight + titleRow.y + Tokens.spacingSmall + steps.implicitHeight
        contentItem: Item {
            RowLayout {
                id: titleRow
                x: Tokens.pageMarginLarge
                y: Tokens.px(14)
                width: parent.width - x - Tokens.cardPadding
                spacing: Tokens.spacing
                QQC2.Label {
                    text: dialog.title
                    font.pointSize: Tokens.pointSize(17)
                    font.weight: Font.DemiBold
                    elide: Text.ElideRight
                    Layout.fillWidth: true
                    Accessible.role: Accessible.Heading
                }
                QQC2.ToolButton {
                    visible: dialog.showCloseButton
                    icon.name: "window-close-symbolic"
                    display: QQC2.AbstractButton.IconOnly
                    text: i18nc("@action:button", "Close")
                    implicitWidth: Tokens.controlHeightLarge
                    implicitHeight: Tokens.controlHeightLarge
                    onClicked: dialog.reject()
                }
            }
            TabNav {
                id: steps
                objectName: "jobSteps"
                anchors.left: parent.left
                anchors.right: parent.right
                anchors.bottom: parent.bottom
                fillWidth: true
                sideMargin: Tokens.pageMarginLarge
                currentValue: dialog.step
                model: [
                    { value: "main", objectName: "stepMain", text: i18nc("@title:tab job editor step", "From and To"),
                      subtitle: dialog.autoName + " · " + dialog.modeTitle(dialog.mode) },
                    { value: "files", objectName: "filtersToggle", text: i18nc("@title:tab job editor step", "Which Files"),
                      subtitle: filters.summary },
                    { value: "options", objectName: "optionsToggle", text: i18nc("@title:tab job editor step", "Transfer and Protection"),
                      subtitle: dialog.optionsSummary }
                ]
                onActivated: value => dialog.step = value
            }
        }
    }

    // The connection list may still be loading when the dialog opens right
    // away (e.g. "Synchronize…" from the browser): load buckets once it is there.
    Connections {
        target: ConnectionList
        function onLoaded() {
            if (dialog.visible)
                dialog.loadBuckets()
        }
    }

    // All buckets of the connections that can sync, grouped by connection.
    function loadBuckets() {
        const list = []
        let pending = ConnectionList.count
        bucketsLoading = pending > 0 || ConnectionList.loading
        const done = () => {
            if (--pending > 0)
                return
            list.sort((a, b) => a.connectionName === b.connectionName ? a.bucket.localeCompare(b.bucket)
                                                                         : a.connectionName.localeCompare(b.connectionName))
            buckets = list
            bucketsLoading = false
        }
        for (let i = 0; i < ConnectionList.count; ++i) {
            const c = ConnectionList.get(i)
            Profiles.load(c.id, "", profile => {
                if (!Profiles.available(profile, "sync")) {
                    done()
                    return
                }
                const addressing = Profiles.addressing(profile)
                if (addressing === "paths") {
                    // A connection without buckets: its root is the one place.
                    list.push({ connectionId: c.id, connectionName: c.name, bucket: "" })
                    done()
                    return
                }
                if (addressing !== "buckets") {
                    done()
                    return
                }
                Api.bucketList({ connectionId: c.id }, (r, err) => {
                    if (!err)
                        for (const b of r.items)
                            list.push({ connectionId: c.id, connectionName: c.name, bucket: b.name })
                    done()
                })
            })
        }
    }

    function resetState(openStep) {
        ++openSeq
        error = ""
        busy = false
        step = openStep || "main"
        loadBuckets()
        Api.keyList({}, (r, err) => { if (!err) dialog.keys = r.items })
    }

    function applyOptions(o) {
        transfers.value = o.transfers
        bwLimit.value = o.bwLimitMBps
        retries.value = o.retries
        checksum = o.checksum
        maxDelete.value = o.maxDelete || 0
    }

    // New job; preset = {name?, mode?, source?, dest?}.
    function create(preset) {
        resetState()
        jobId = ""
        source.value = preset && preset.source ? preset.source : { type: "local", path: "" }
        dest.value = preset && preset.dest ? preset.dest
                   : { type: "connection", connectionId: ConnectionList.count > 0 ? ConnectionList.get(0).id : "", bucket: "", prefix: "" }
        nameTouched = !!(preset && preset.name)
        nameField.text = preset && preset.name ? preset.name : autoName
        withDefaults(d => {
            mode = preset && preset.mode ? preset.mode : d.mode
            applyOptions(d.options)
        })
        filters.load({})
        filterValue = filters.value()
        open()
    }

    // openStep: the step to show first ("main" when not given).
    function edit(job, openStep) {
        resetState(openStep)
        jobId = job.id
        mode = job.mode
        // keyId "" (not undefined): a saved job keeps "no key" and does not
        // get the bucket's default key.
        source.value = Object.assign({}, job.source, { keyId: job.source.keyId || "" })
        dest.value = Object.assign({}, job.dest, { keyId: job.dest.keyId || "" })
        nameTouched = true
        nameField.text = job.name
        // After the defaults: the spin boxes take their ranges from them.
        withDefaults(() => applyOptions(job.options))
        filters.load(job.filters)
        filterValue = filters.value()
        open()
    }

    function restoreDefaults() {
        withDefaults(d => {
            applyOptions(d.options)
            scheduleValidate()
        })
    }

    function clean(e) {
        return e.type === "local" ? { type: "local", path: e.path }
                                  : { type: "connection", connectionId: e.connectionId, bucket: e.bucket || "", prefix: e.prefix || "",
                                      prefixTyped: !!e.prefixTyped, keyId: e.keyId || "" }
    }

    function input() {
        return {
            name: nameField.text.trim(), mode: mode, source: clean(source.value), dest: clean(dest.value),
            options: { transfers: transfers.value, bwLimitMBps: bwLimit.value, retries: retries.value, checksum: checksum,
                       maxDelete: maxDelete.value },
            filters: filters.value()
        }
    }

    // The backend checks the job as it would on saving; a problem blocks
    // saving, a warning does not, and either is shown in place of the mode
    // warning.
    function validate() {
        if (!visible || !source.valid || !dest.valid) {
            clearProblem()
            return
        }
        const params = input()
        const sent = JSON.stringify(params)
        if (jobId !== "")
            params.id = jobId
        Api.jobValidate(params, (r, err) => {
            if (sent === JSON.stringify(input())) {
                problemCode = err ? "" : (r.reason || "")
                problemField = err ? "" : (r.field || "")
                problemParams = err ? null : (r.params || null)
                backendWarningCode = err || !r.warning ? "" : (r.warning.reason || "")
                backendWarningParams = err || !r.warning ? null : (r.warning.params || null)
                validated = !err
            }
        })
    }

    function clearProblem() {
        problemCode = ""
        problemField = ""
        problemParams = null
        backendWarningCode = ""
        backendWarningParams = null
        validated = false
    }

    function scheduleValidate() {
        clearProblem()
        validateTimer.restart()
    }

    Timer {
        id: validateTimer
        interval: 250
        onTriggered: dialog.validate()
    }

    onModeChanged: scheduleValidate()
    onChecksumChanged: scheduleValidate()

    function save() {
        busy = true
        error = ""
        const params = input()
        let call = Api.jobCreate
        if (jobId !== "") {
            call = Api.jobUpdate
            params.id = jobId
        }
        const created = jobId === ""
        call(params, (job, err) => {
            busy = false
            if (err) {
                error = BackendTexts.errorText(err)
                return
            }
            dialog.saved(job.id, created)
            dialog.close()
        })
    }

    function swap() {
        const s = source.value
        source.value = dest.value
        dest.value = s
        if (!nameTouched)
            nameField.text = autoName
    }

    function sourceCount() {
        const st = source.stat
        return (st.truncated ? i18np("more than %1 file", "more than %1 files", st.files) : i18np("%1 file", "%1 files", st.files))
               + " · " + Format.size(st.bytes)
    }

    function modeTitle(m) {
        return m === "sync" ? i18nc("@option:radio job mode", "Synchronize")
             : m === "copy" ? i18nc("@option:radio job mode", "Copy") : i18nc("@option:radio job mode", "Move")
    }

    readonly property string optionsSummary: i18np("%1 stream", "%1 streams", transfers.value) + " · "
                                             + (bwLimit.value > 0 ? i18n("limit %1 MB/s", bwLimit.value) : i18n("no speed limit")) + " · "
                                             + i18np("%1 retry", "%1 retries", retries.value)
                                             + (checksum ? " · " + i18n("checksum comparison") : "")
                                             + (mode === "sync" && maxDelete.value > 0
                                                ? " · " + i18np("confirm over %1 deletion", "confirm over %1 deletions", maxDelete.value) : "")

    // Mode descriptions phrased for the actual direction.
    function syncText() {
        if (source.isLocal && !dest.isLocal)
            return dest.value.bucket ? i18n("The bucket becomes an exact copy of the folder")
                                     : i18n("The remote folder becomes an exact copy of the local one")
        if (!source.isLocal && dest.isLocal)
            return source.value.bucket ? i18n("The folder becomes an exact copy of the bucket")
                                       : i18n("The local folder becomes an exact copy of the remote one")
        return i18n("The destination becomes an exact copy of the source")
    }

    // Encryption summary: which key reads and which writes, and what that
    // means for the copies. Only describes the choice; job.validate judges it.
    // Not shown where no side can use keys in a job: a key left on such a side
    // is refused by job.validate, and nothing would happen as described.
    readonly property bool keysShown: (source.keysAvailable || dest.keysAvailable)
                                      && (source.keyId !== "" || dest.keyId !== ""
                                          || (!source.isLocal && source.defaultKeyId !== "")
                                          || (!dest.isLocal && dest.defaultKeyId !== ""))
    function readLine() {
        return source.isLocal ? i18n("Read from “%1”: a local folder, no key.", source.label || "…")
             : source.keyId !== "" ? i18n("Read from “%1” with the key “%2”.", source.label || "…", source.keyName(source.keyId))
             : i18n("Read from “%1” without a key.", source.label || "…")
    }
    function writeLine() {
        return dest.isLocal ? i18n("Write to “%1”: a local folder, files are stored decrypted.", dest.label || "…")
             : dest.keyId !== "" ? i18n("Write to “%1” with the key “%2”.", dest.label || "…", dest.keyName(dest.keyId))
             : i18n("Write to “%1” without a key.", dest.label || "…")
    }
    // [text, tone]: tone "warning" when files lose their encryption.
    function keyOutcome() {
        if (source.keyId !== "" && dest.keyId === "")
            return [dest.isLocal ? i18n("The files are decrypted: the copies in the folder are not encrypted.")
                                 : i18n("The files are decrypted: the copies are written without a customer key."), "warning"]
        if (dest.keyId !== "" && dest.keyId === source.keyId)
            return [i18n("The files stay encrypted with the key “%1”.", dest.keyName(dest.keyId)), "info"]
        if (dest.keyId !== "")
            return [i18n("The copies open only with the key “%1”. Keep a copy of it: without the key the files cannot be read.",
                         dest.keyName(dest.keyId)), "info"]
        return ["", "info"]
    }

    // What job.validate found ("" = nothing, or not checked yet).
    property string problemCode: ""
    property string problemField: ""
    property var problemParams: null
    // job.validate has answered for the input as it is.
    property bool validated: false
    readonly property string problem: BackendTexts.detail(problemCode, problemParams)
    // What job.validate warns of without blocking saving.
    property string backendWarningCode: ""
    property var backendWarningParams: null
    readonly property string backendWarning: BackendTexts.detail(backendWarningCode, backendWarningParams)

    readonly property string warning: {
        if (backendWarning !== "")
            return backendWarning
        if (mode === "sync") {
            const what = i18n("Files that are not in “%1” will be deleted from “%2”.", source.label || "…", dest.label || "…")
            if (!dest.isLocal && dest.versioning === "Enabled")
                return what + " " + i18n("Thanks to versioning they can be restored.")
            return what + " " + i18n("They cannot be restored.")
        }
        if (mode === "move")
            return i18n("Files are deleted from “%1” after they have been copied.", source.label || "…")
        return ""
    }

    FontMetrics { id: textMetrics; font: Kirigami.Theme.defaultFont }
    FontMetrics { id: smallMetrics; font: Tokens.smallFont }

    component ModeChoice: OptionCard {
        id: choice
        property string modeId
        property string detail: ""
        property string tag
        property string tagTone: "positive"
        objectName: "mode-" + modeId
        Layout.fillWidth: true
        Layout.fillHeight: true
        Layout.preferredWidth: Tokens.px(220)
        checked: dialog.mode === modeId
        onClicked: dialog.mode = modeId
        HintLabel {
            text: choice.detail
            Layout.fillWidth: true
            Layout.preferredWidth: 1 // wrap instead of widening the dialog
            // at least two lines high, so the cards do not change height with the text
            Layout.minimumHeight: smallMetrics.lineSpacing * 2
            verticalAlignment: Text.AlignTop
        }
        Badge {
            text: choice.tag
            tone: choice.tagTone
            Layout.maximumWidth: parent.width
        }
    }

    // A row of a settings card: title and description on the left, the
    // control on the right.
    component OptionRow: RowLayout {
        id: row
        property string title
        property string description
        property bool last: false
        default property alias control: trailing.data
        Layout.fillWidth: true
        Layout.leftMargin: Tokens.cardPadding
        Layout.rightMargin: Tokens.cardPadding
        Layout.topMargin: Tokens.spacingLarge
        Layout.bottomMargin: Tokens.spacingLarge
        spacing: Tokens.spacingLarge
        ColumnLayout {
            Layout.fillWidth: true
            spacing: Tokens.spacingTiny
            QQC2.Label {
                text: row.title
                font.weight: Font.DemiBold
                wrapMode: Text.Wrap
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
            HintLabel {
                visible: text !== ""
                text: row.description
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
        }
        RowLayout {
            id: trailing
            spacing: Tokens.spacing
        }
    }

    component SettingsCard: QQC2.Control {
        id: settingsCard
        property string title
        default property alias content: rows.data
        Layout.fillWidth: true
        Kirigami.Theme.colorSet: Kirigami.Theme.View
        Kirigami.Theme.inherit: false
        leftPadding: 1
        rightPadding: 1
        topPadding: 1
        bottomPadding: 1
        background: Rectangle {
            color: settingsCard.Kirigami.Theme.backgroundColor
            border.color: Tokens.frameColor(settingsCard.Kirigami.Theme)
            radius: Tokens.radius
        }
        contentItem: ColumnLayout {
            spacing: 0
            QQC2.Label {
                text: settingsCard.title
                font: Tokens.cardTitleFont
                Layout.fillWidth: true
                Layout.margins: Tokens.spacingLarge
                Layout.leftMargin: Tokens.cardPadding
                Accessible.role: Accessible.Heading
            }
            Kirigami.Separator { Layout.fillWidth: true }
            ColumnLayout {
                id: rows
                spacing: 0
                Layout.fillWidth: true
            }
        }
    }

    // A radio choice with a description, as a row of a settings card.
    component CompareRow: QQC2.RadioButton {
        id: compare
        property string description
        Layout.fillWidth: true
        Layout.leftMargin: Tokens.cardPadding
        Layout.rightMargin: Tokens.cardPadding
        Layout.topMargin: Tokens.spacingLarge
        Layout.bottomMargin: Tokens.spacingLarge
        // checked follows dialog.checksum, set in onClicked.
        autoExclusive: false
        contentItem: ColumnLayout {
            spacing: Tokens.spacingTiny
            QQC2.Label {
                text: compare.text
                font.weight: Font.DemiBold
                wrapMode: Text.Wrap
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                leftPadding: compare.indicator.width + compare.spacing
            }
            HintLabel {
                text: compare.description
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                leftPadding: compare.indicator.width + compare.spacing
            }
        }
    }

    component Bullet: RowLayout {
        id: bullet
        property alias text: bulletText.text
        property alias textColor: bulletText.color
        property string tone: "info"
        property string labelName: ""
        property alias maximumLineCount: bulletText.maximumLineCount
        Layout.fillWidth: true
        spacing: Tokens.spacing
        Rectangle {
            Layout.alignment: Qt.AlignTop
            Layout.topMargin: Math.round((textMetrics.lineSpacing - height) / 2)
            implicitWidth: 6
            implicitHeight: 6
            radius: 3
            color: Tokens.toneColor(bullet.Kirigami.Theme, bullet.tone)
        }
        QQC2.Label {
            id: bulletText
            objectName: bullet.labelName
            elide: Text.ElideRight
            verticalAlignment: Text.AlignTop
            Layout.fillHeight: true
            wrapMode: Text.Wrap
            Layout.fillWidth: true
            Layout.preferredWidth: 1 // wrap instead of widening the dialog
        }
    }

    ColumnLayout {
        spacing: Tokens.cardSpacing

        // The steps: only the current one is laid out, so the dialog is as high as it.
        ColumnLayout {
            Layout.fillWidth: true
            spacing: 0

            // --- From and To ---------------------------------------------------------
            ColumnLayout {
                visible: dialog.step === "main"
                spacing: Tokens.px(20)

                // From ⇄ To
                GridLayout {
                    Layout.fillWidth: true
                    columns: dialog.width > Kirigami.Units.gridUnit * 36 ? 3 : 1
                    columnSpacing: Tokens.bannerPaddingV
                    rowSpacing: Tokens.bannerPaddingV
                    EndpointCard {
                        id: source
                        keyRole: "read"
                        keys: dialog.keys
                        filters: dialog.filterValue
                        // equal columns, independent of the content (folder vs bucket)
                        Layout.preferredWidth: Kirigami.Units.gridUnit * 20
                        objectName: "src"
                        title: i18nc("@title:group job source", "From")
                        buckets: dialog.buckets
                        bucketsLoading: dialog.bucketsLoading
                        Layout.fillWidth: true
                        Layout.fillHeight: true
                        onEdited: if (!dialog.nameTouched) nameField.text = dialog.autoName
                        // The folder hint waits for job.validate: it reports a source that is missing.
                        checkedOk: dialog.validated && dialog.problemField !== "source"
                        onValueChanged: dialog.scheduleValidate()
                        onValidChanged: dialog.scheduleValidate()
                    }
                    QQC2.RoundButton {
                        objectName: "swapEndpoints"
                        Layout.alignment: Qt.AlignCenter
                        implicitWidth: Tokens.controlHeightLarge
                        implicitHeight: Tokens.controlHeightLarge
                        icon.name: "exchange-positions"
                        text: i18nc("@action:button", "Swap source and destination")
                        display: QQC2.AbstractButton.IconOnly
                        QQC2.ToolTip.text: text
                        QQC2.ToolTip.visible: hovered
                        onClicked: dialog.swap()
                    }
                    EndpointCard {
                        id: dest
                        keyRole: "write"
                        keys: dialog.keys
                        filters: dialog.filterValue
                        // equal columns, independent of the content (folder vs bucket)
                        Layout.preferredWidth: Kirigami.Units.gridUnit * 20
                        objectName: "dst"
                        title: i18nc("@title:group job destination", "To")
                        buckets: dialog.buckets
                        bucketsLoading: dialog.bucketsLoading
                        Layout.fillWidth: true
                        Layout.fillHeight: true
                        checkedOk: dialog.validated && dialog.problemField !== "dest"
                        onEdited: if (!dialog.nameTouched) nameField.text = dialog.autoName
                        onValueChanged: dialog.scheduleValidate()
                        onValidChanged: dialog.scheduleValidate()
                    }
                }

                // What to do
                ColumnLayout {
                    Layout.fillWidth: true
                    spacing: Tokens.spacing
                    QQC2.Label {
                        text: i18nc("@title:group", "What to do")
                        font: Tokens.cardTitleFont
                        Accessible.role: Accessible.Heading
                    }
                    GridLayout {
                        Layout.fillWidth: true
                        columns: dialog.width > Kirigami.Units.gridUnit * 36 ? 3 : 1
                        columnSpacing: Tokens.spacing
                        rowSpacing: Tokens.spacing
                        ModeChoice {
                            modeId: "sync"
                            title: i18nc("@option:radio job mode", "Synchronize")
                            detail: dialog.syncText()
                            tag: i18nc("@info job mode tag", "Deletes extras in the destination")
                            tagTone: "warning"
                        }
                        ModeChoice {
                            modeId: "copy"
                            title: i18nc("@option:radio job mode", "Copy")
                            detail: i18n("Only add and update, delete nothing")
                            tag: i18nc("@info job mode tag", "Deletes nothing")
                        }
                        ModeChoice {
                            modeId: "move"
                            title: i18nc("@option:radio job mode", "Move")
                            detail: i18n("Copy, then delete from the source")
                            tag: i18nc("@info job mode tag", "Deletes from the source")
                            tagTone: "warning"
                        }
                    }
                }

                // What it results in: deletions and encryption keys
                QQC2.Control {
                    id: outcomeCard
                    Layout.fillWidth: true
                    Kirigami.Theme.colorSet: Kirigami.Theme.View
                    Kirigami.Theme.inherit: false
                    leftPadding: Tokens.cardPadding
                    rightPadding: Tokens.cardPadding
                    topPadding: Tokens.px(14)
                    bottomPadding: Tokens.px(14)
                    background: Rectangle {
                        color: outcomeCard.Kirigami.Theme.backgroundColor
                        border.color: Tokens.frameColor(outcomeCard.Kirigami.Theme)
                        radius: Tokens.radius
                    }
                    contentItem: ColumnLayout {
                        spacing: Tokens.spacingMedium
                        QQC2.Label {
                            text: i18nc("@title:group", "What You Get")
                            font: Tokens.cardTitleFont
                            Accessible.role: Accessible.Heading
                            Layout.bottomMargin: Tokens.spacingTiny
                        }
                        Bullet {
                            text: dialog.mode === "sync" ? dialog.syncText()
                                : dialog.mode === "copy" ? i18n("Only add and update, delete nothing") : i18n("Copy, then delete from the source")
                        }
                        // Always present and two lines high: switching modes must not move the dialog.
                        // What the backend reports is shown whole: it says what to do.
                        Bullet {
                            readonly property bool fromBackend: dialog.problem !== "" || dialog.backendWarning !== ""
                            tone: dialog.problem !== "" ? "negative" : dialog.warning !== "" ? "warning" : "info"
                            Layout.preferredHeight: fromBackend ? Math.max(textMetrics.lineSpacing * 2, implicitHeight)
                                                                : textMetrics.lineSpacing * 2
                            labelName: "modeWarning"
                            maximumLineCount: fromBackend ? 10 : 2
                            text: dialog.problem || dialog.warning
                                  || i18n("Nothing is deleted in “%1”.", dest.label || "…")
                            textColor: dialog.problem !== "" ? Tokens.toneText(Kirigami.Theme, "negative")
                                     : dialog.warning !== "" ? Tokens.toneText(Kirigami.Theme, "warning") : Kirigami.Theme.textColor
                        }
                        // Encryption keys
                        ColumnLayout {
                            objectName: "keySummary"
                            Layout.fillWidth: true
                            visible: dialog.keysShown
                            spacing: Tokens.spacingMedium
                            RowLayout {
                                Layout.topMargin: Tokens.spacingSmall
                                spacing: Tokens.spacingMedium
                                Kirigami.Icon { source: "dialog-password"; implicitWidth: Tokens.iconSize; implicitHeight: implicitWidth }
                                SectionLabel { text: i18nc("@title:group", "Encryption keys (SSE-C)") }
                            }
                            Bullet {
                                labelName: "keyReadLine"
                                text: dialog.readLine()
                            }
                            Bullet {
                                labelName: "keyWriteLine"
                                text: dialog.writeLine()
                            }
                            Bullet {
                                readonly property var outcome: dialog.keyOutcome()
                                visible: outcome[0] !== ""
                                tone: outcome[1]
                                labelName: "keyOutcome"
                                text: outcome[0]
                                textColor: outcome[1] === "warning" ? Tokens.toneText(Kirigami.Theme, "warning") : Kirigami.Theme.textColor
                            }
                        }
                    }
                }

                // Name
                ColumnLayout {
                    Layout.fillWidth: true
                    spacing: Tokens.spacingMedium
                    QQC2.Label {
                        text: i18nc("@label:textbox", "Name")
                        font: Tokens.cardTitleFont
                    }
                    QQC2.TextField {
                        id: nameField
                        objectName: "jobName"
                        Layout.fillWidth: true
                        implicitHeight: Tokens.controlHeightLarge
                        onTextEdited: dialog.nameTouched = text !== ""
                        onTextChanged: dialog.scheduleValidate()
                    }
                    HintLabel {
                        visible: !dialog.nameTouched
                        text: i18n("Filled in automatically until you change it.")
                        Layout.fillWidth: true
                        Layout.preferredWidth: 1
                    }
                }
            }

            // --- Which files -------------------------------------------------------------
            ColumnLayout {
                visible: dialog.step === "files"
                spacing: Tokens.cardSpacing

                // What the rules select; the folder's file count after them when it is local.
                QQC2.Control {
                    id: rulesBanner
                    objectName: "filtersSummary"
                    readonly property string text: filters.summary
                    readonly property string count: source.isLocal && !!source.stat && source.stat.isDir
                                                    ? i18n("Files to transfer: %1", dialog.sourceCount()) : ""
                    Layout.fillWidth: true
                    leftPadding: Tokens.px(14)
                    rightPadding: Tokens.bannerPaddingH
                    topPadding: Tokens.bannerPaddingV
                    bottomPadding: Tokens.bannerPaddingV
                    background: Rectangle {
                        radius: Tokens.radius
                        color: Tokens.toneBackground(rulesBanner.Kirigami.Theme, "info")
                    }
                    contentItem: RowLayout {
                        spacing: Tokens.bannerPaddingV
                        Kirigami.Icon {
                            source: "view-filter"
                            color: Tokens.toneColor(rulesBanner.Kirigami.Theme, "info")
                            implicitWidth: Tokens.iconSize
                            implicitHeight: implicitWidth
                        }
                        QQC2.Label {
                            Layout.fillWidth: true
                            Layout.preferredWidth: 1
                            wrapMode: Text.Wrap
                            textFormat: Text.StyledText
                            color: Tokens.toneText(rulesBanner.Kirigami.Theme, "info")
                            text: {
                                const rules = filters.empty ? i18n("No rules: every file is transferred.")
                                                            : i18nc("@info %1 summary of the filter rules", "Rules: %1.", rulesBanner.text)
                                return rulesBanner.count !== ""
                                       ? "<b>" + rulesBanner.count.replace(/&/g, "&amp;").replace(/</g, "&lt;") + ".</b> " + rules
                                       : rules
                            }
                        }
                        QQC2.Button {
                            visible: !filters.empty
                            text: i18nc("@action:button", "Clear All Rules")
                            implicitHeight: Tokens.controlHeightSmall
                            onClicked: filters.clear()
                        }
                    }
                }

                JobFilters {
                    id: filters
                    objectName: "jobFilters"
                    mode: dialog.mode
                    destLabel: dest.label
                    Layout.fillWidth: true
                    onEdited: {
                        dialog.filterValue = value()
                        dialog.scheduleValidate()
                    }
                }
                MessageBanner {
                    objectName: "filtersProblem"
                    visible: dialog.filtersOpen && dialog.problemField.startsWith("filters")
                    tone: "negative"
                    text: dialog.problem
                    Layout.fillWidth: true
                    Layout.preferredWidth: 1
                }
            }

            // --- Transfer and protection -------------------------------------------------
            ColumnLayout {
                visible: dialog.step === "options"
                spacing: Tokens.cardSpacing

                QQC2.Label {
                    text: i18n("The defaults suit most jobs: changing them is optional.")
                    color: Tokens.secondaryText(Kirigami.Theme)
                    wrapMode: Text.Wrap
                    Layout.fillWidth: true
                    Layout.preferredWidth: 1
                }

                SettingsCard {
                    title: i18nc("@title:group", "Speed")
                    OptionRow {
                        title: i18nc("@label:spinbox", "Parallel transfers:")
                        description: dialog.limits ? i18n("From %1 to %2.", dialog.limits.transfers.min, dialog.limits.transfers.max) : ""
                        QQC2.SpinBox {
                            id: transfers
                            objectName: "transfers"
                            implicitHeight: Tokens.controlHeightLarge
                            from: dialog.limits ? dialog.limits.transfers.min : 0
                            to: dialog.limits ? dialog.limits.transfers.max : 0
                            onValueModified: dialog.scheduleValidate()
                        }
                    }
                    Kirigami.Separator { Layout.fillWidth: true; opacity: 0.5 }
                    OptionRow {
                        title: i18nc("@label:spinbox", "Bandwidth limit, MB/s (0 = none):")
                        QQC2.SpinBox {
                            id: bwLimit
                            implicitHeight: Tokens.controlHeightLarge
                            from: dialog.limits ? dialog.limits.bwLimitMBps.min : 0
                            to: dialog.limits ? dialog.limits.bwLimitMBps.max : 0
                            onValueModified: dialog.scheduleValidate()
                        }
                    }
                    Kirigami.Separator { Layout.fillWidth: true; opacity: 0.5 }
                    OptionRow {
                        title: i18nc("@label:spinbox", "Retries on error:")
                        description: dialog.limits ? i18n("From %1 to %2.", dialog.limits.retries.min, dialog.limits.retries.max) : ""
                        QQC2.SpinBox {
                            id: retries
                            objectName: "retries"
                            implicitHeight: Tokens.controlHeightLarge
                            from: dialog.limits ? dialog.limits.retries.min : 0
                            to: dialog.limits ? dialog.limits.retries.max : 0
                            onValueModified: dialog.scheduleValidate()
                        }
                    }
                }

                SettingsCard {
                    title: i18nc("@title:group", "How to Tell a File Has Changed")
                    CompareRow {
                        objectName: "compareModTime"
                        checked: !dialog.checksum
                        text: i18nc("@option:radio", "By size and modification time")
                        description: i18n("Fast, and right almost always.")
                        onClicked: dialog.checksum = false
                    }
                    Kirigami.Separator { Layout.fillWidth: true; opacity: 0.5 }
                    CompareRow {
                        objectName: "checksum"
                        checked: dialog.checksum
                        text: i18nc("@option:check", "Compare by checksum instead of modification time")
                        description: i18n("More exact, but slower.")
                        onClicked: dialog.checksum = true
                    }
                }

                SettingsCard {
                    title: i18nc("@title:group", "Protection Against Accidental Deletion")
                    // Shown (disabled) for every mode, so the dialog keeps its size.
                    OptionRow {
                        enabled: dialog.mode === "sync"
                        title: i18nc("@label:spinbox", "Ask for confirmation when more files would be deleted than:")
                        description: i18n("A sync that would delete more files asks you to confirm their number before it starts.")
                        QQC2.SpinBox {
                            id: maxDelete
                            objectName: "maxDelete"
                            implicitHeight: Tokens.controlHeightLarge
                            from: dialog.limits ? dialog.limits.maxDelete.min : 0
                            to: dialog.limits ? dialog.limits.maxDelete.max : 0
                            editable: true
                            textFromValue: (value, locale) => value === 0 ? i18nc("@item:inrange delete threshold", "No limit")
                                                                          : Number(value).toLocaleString(locale, "f", 0)
                            valueFromText: (text, locale) => {
                                try {
                                    return Number.fromLocaleString(locale, text)
                                } catch (e) {
                                    return 0 // "No limit" or nothing
                                }
                            }
                            onValueModified: dialog.scheduleValidate()
                        }
                    }
                    FooterBar {
                        Layout.fillWidth: true
                        subtle: true
                        radius: Tokens.radius - 1
                        note: i18n("Only a sync deletes files in the destination: copying and moving never do.")
                    }
                }

                RowLayout {
                    QQC2.Button {
                        objectName: "restoreDefaults"
                        text: i18nc("@action:button", "Restore Defaults")
                        implicitHeight: Tokens.controlHeight
                        enabled: dialog.defaults !== null
                        onClicked: dialog.restoreDefaults()
                    }
                }
            }
        }

        // job.validate's answer, on the steps that do not show it in place.
        MessageBanner {
            objectName: "stepProblem"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.problem !== "" && dialog.step !== "main"
                     && !(dialog.step === "files" && dialog.problemField.startsWith("filters"))
            tone: "negative"
            text: dialog.problem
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

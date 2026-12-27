// SPDX-License-Identifier: Apache-2.0
// Sync jobs: list on the left; the selected job's route, dry-run preview,
// options and run state on the right.
pragma ComponentBehavior: Bound
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

Kirigami.Page {
    id: page

    property string currentId: ""
    // Re-evaluates `job` when the model changes.
    property int revision: 0

    readonly property var job: lookup(revision, currentId)
    readonly property var plan: job && job.plan ? job.plan : null
    readonly property string runState: job ? job.run.state : ""
    readonly property bool active: runState === "running" || runState === "queued"

    property bool dryRunning: false
    property string error: ""
    // Saved SSE-C keys, for their names: [{id, name, fingerprint}].
    property var keys: []

    function loadKeys() {
        Api.keyList({}, (r, err) => { if (!err) page.keys = r.items })
    }

    function keyName(id) {
        const k = keys.find(k => k.id === id)
        return k ? k.name : id
    }

    // One line of a key check: what reading a sample of a side has shown.
    function keyCheckText(c) {
        const side = c.side === "source" ? i18nc("@info job side", "Source") : i18nc("@info job side", "Destination")
        const key = c.keyId ? i18n("key “%1”", keyName(c.keyId)) : i18n("no key")
        if (c.checked === 0)
            return i18n("%1, %2: no files to check yet.", side, key)
        if (c.needKey + c.otherKey === 0)
            return i18np("%2, %3: %1 checked file opens.", "%2, %3: all %1 checked files open.", c.checked, side, key)
        let t = i18n("%1, %2: %3 of %4 checked files do not open", side, key, c.needKey + c.otherKey, c.checked)
        if (c.needKey > 0)
            t += " · " + i18np("%1 needs a key", "%1 need a key", c.needKey)
        if (c.otherKey > 0)
            t += " · " + i18np("%1 is under another key or none", "%1 are under another key or none", c.otherKey)
        if (c.examples.length > 0)
            t += " (" + c.examples.join(", ") + ")"
        return t
    }

    // Set by the browser's "Synchronize…" to open a prefilled new job.
    property var preset: null

    title: i18nc("@title", "Synchronization")
    padding: 0
    globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None

    header: PageHeader {
        title: page.title
        AccentButton {
            objectName: "newJobButton"
            visible: !page.empty
            enabled: ConnectionList.count > 0
            implicitHeight: Tokens.controlHeightMedium
            icon.name: "list-add"
            text: i18nc("@action:intoolbar", "New Job…")
            onClicked: jobDialog.create(null)
        }
    }

    Component.onCompleted: {
        loadKeys()
        if (preset)
            jobDialog.create(preset)
        else if (Jobs.count > 0)
            currentId = Jobs.idAt(0)
    }

    Connections {
        target: Jobs
        function onDataChanged() { page.revision++ }
        function onCountChanged() {
            page.revision++
            if (page.currentId !== "" && Jobs.indexOf(page.currentId) < 0)
                page.currentId = ""
        }
        function onModelReset() { page.revision++ }
    }

    // `rev` only creates the binding dependency on model changes.
    function formatAge(seconds) {
        return seconds % 86400 === 0 ? i18np("%1 day", "%1 days", seconds / 86400)
                                     : i18np("%1 hour", "%1 hours", Math.round(seconds / 3600))
    }

    function lookup(rev, id) {
        return id !== "" ? Jobs.get(id) : null
    }

    function dryRun() {
        dryRunning = true
        error = ""
        Api.jobDryRun({ id: currentId }, (r, err) => {
            dryRunning = false
            if (err)
                error = BackendTexts.errorText(err)
        })
    }

    // A plan with a confirmReason runs only once the user has typed the
    // number of deletions (the backend checks it).
    function run() {
        if (plan && plan.confirmReason) {
            confirmDeletes.open()
            return
        }
        start({ id: currentId })
    }

    function start(params) {
        error = ""
        Api.jobRun(params, (r, err) => { if (err) error = BackendTexts.errorText(err) })
    }

    function cancel() {
        Api.jobCancel({ id: currentId }, (r, err) => { if (err) error = BackendTexts.errorText(err) })
    }

    // What to show for a finished run: its code translated, else its message.
    function runText(message, detail) {
        return BackendTexts.detail(detail) || message
    }

    function stateText(state) {
        switch (state) {
        case "queued": return i18nc("@info job state", "Waiting")
        case "running": return i18nc("@info job state", "Running")
        case "done": return i18nc("@info job state", "Finished")
        case "failed": return i18nc("@info job state", "Error")
        case "canceled": return i18nc("@info job state", "Canceled")
        case "interrupted": return i18nc("@info job state", "Interrupted")
        default: return i18nc("@info job state", "Ready")
        }
    }

    function stateTone(state) {
        switch (state) {
        case "queued":
        case "running": return "info"
        case "done": return "positive"
        case "failed": return "negative"
        case "canceled":
        case "interrupted": return "warning"
        default: return "neutral"
        }
    }

    function modeText(mode) {
        return mode === "sync" ? i18nc("@info job mode", "Sync")
             : mode === "copy" ? i18nc("@info job mode", "Copy") : i18nc("@info job mode", "Move")
    }

    function modeDescription(mode) {
        return mode === "sync" ? i18n("The destination becomes an exact copy of the source")
             : mode === "copy" ? i18n("Only add and update, delete nothing") : i18n("Copy, then delete from the source")
    }

    function changeCount(p) {
        return p.add + p.update + p.delete + (p.deleteSource || 0) + (p.deleteDirs || 0)
    }

    // When the dry run expires ("" = not known).
    readonly property string planExpiry: plan && plan.expiresAt && new Date(plan.expiresAt).getFullYear() > 2000
                                         ? Format.time(plan.expiresAt) : ""

    readonly property bool empty: Jobs.count === 0 && !Jobs.loading

    // No jobs yet (design "Синхронизация — пустое состояние")
    SyncEmptyState {
        objectName: "syncEmpty"
        anchors.fill: parent
        visible: page.empty
        onCreateRequested: jobDialog.create(null)
    }

    // Dropping a folder anywhere starts a new job from it.
    DropArea {
        anchors.fill: parent
        enabled: ConnectionList.count > 0
        keys: ["text/uri-list"]
        onDropped: drop => {
            if (!drop.hasUrls)
                return
            const url = drop.urls[0].toString()
            jobDialog.create({ source: { type: "local", path: decodeURIComponent(url.replace(/^file:\/\//, "")) } })
            drop.acceptProposedAction()
        }
        Rectangle {
            anchors.fill: parent
            visible: parent.containsDrag
            color: Qt.alpha(Kirigami.Theme.highlightColor, 0.12)
            border.color: Kirigami.Theme.highlightColor
            border.width: 2
            QQC2.Label {
                anchors.centerIn: parent
                text: i18n("Drop a folder to create a sync job for it")
                font.weight: Font.DemiBold
            }
        }
    }

    // White bordered block of the job screen.
    component Panel: QQC2.Control {
        id: panel
        Kirigami.Theme.colorSet: Kirigami.Theme.View
        Kirigami.Theme.inherit: false
        leftPadding: 1
        rightPadding: 1
        topPadding: 1
        bottomPadding: 1
        background: Rectangle {
            color: panel.Kirigami.Theme.backgroundColor
            border.color: Tokens.frameColor(panel.Kirigami.Theme)
            radius: Tokens.radius
        }
    }

    component PlanCounter: Badge {
        small: false
        height: Tokens.controlHeightSmall
        radius: Tokens.radius
        horizontalPadding: Tokens.spacingLarge
    }

    // One side of the route: icon, "FROM · FOLDER", name, path.
    component RouteEnd: RowLayout {
        id: end
        property var endpoint: null
        property string caption
        readonly property bool local: !!endpoint && endpoint.type === "local"
        spacing: Tokens.bannerPaddingV
        Kirigami.Icon {
            source: end.local ? "folder" : "folder-cloud"
            isMask: false
            // 32, not the mockup's 28: Breeze has full-colour folders only from 32 px.
            implicitWidth: Kirigami.Units.iconSizes.medium
            implicitHeight: implicitWidth
        }
        ColumnLayout {
            Layout.fillWidth: true
            spacing: 1
            SectionLabel {
                text: end.caption + " · " + (end.local ? i18nc("@info job side kind", "Folder") : i18nc("@info job side kind", "Storage"))
                Layout.fillWidth: true
            }
            QQC2.Label {
                text: !end.endpoint ? ""
                      : end.local ? Format.baseName(end.endpoint.path || "")
                      : (end.endpoint.bucket || page.connectionName(end.endpoint.connectionId))
                        + (end.endpoint.prefix ? " / " + end.endpoint.prefix.replace(/\/$/, "") : "")
                font: Tokens.cardTitleFont
                elide: Text.ElideMiddle
                Layout.fillWidth: true
            }
            HintLabel {
                text: !end.endpoint ? ""
                      : end.local ? end.endpoint.path
                      : [page.connectionName(end.endpoint.connectionId),
                         end.endpoint.keyId ? i18n("key “%1”", page.keyName(end.endpoint.keyId)) : ""].filter(s => s !== "").join(" · ")
                mono: end.local
                wrapMode: Text.NoWrap
                elide: Text.ElideMiddle
                Layout.fillWidth: true
            }
        }
    }

    // A column of the settings strip: caption with a "Change" link, value, note.
    component SettingCell: ColumnLayout {
        id: cell
        property string caption
        property string value
        property string note
        property string step
        property string noteName
        Layout.fillWidth: true
        Layout.preferredWidth: 1
        Layout.alignment: Qt.AlignTop
        Layout.margins: Tokens.bannerPaddingV
        Layout.leftMargin: Tokens.cardPadding
        Layout.rightMargin: Tokens.cardPadding
        spacing: Tokens.spacingTiny
        RowLayout {
            Layout.fillWidth: true
            SectionLabel { text: cell.caption; Layout.fillWidth: true }
            Kirigami.LinkButton {
                text: i18nc("@action:button change a job setting", "Change")
                font: Tokens.smallFont
                enabled: !page.active
                onClicked: jobDialog.edit(page.job, cell.step)
            }
        }
        QQC2.Label {
            text: cell.value
            font.weight: Font.DemiBold
            wrapMode: Text.Wrap
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
        HintLabel {
            objectName: cell.noteName
            visible: text !== ""
            text: cell.note
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
    }

    QQC2.SplitView {
        anchors.fill: parent
        visible: !page.empty

        // --- jobs ---------------------------------------------------------------
        QQC2.ScrollView {
            QQC2.SplitView.preferredWidth: Tokens.px(264)
            QQC2.SplitView.minimumWidth: Kirigami.Units.gridUnit * 12
            QQC2.ScrollBar.horizontal.policy: QQC2.ScrollBar.AlwaysOff

            ListView {
                id: listView
                objectName: "jobList"
                model: Jobs
                spacing: Tokens.spacingMedium
                topMargin: Tokens.spacingLarge
                bottomMargin: Tokens.spacingLarge
                leftMargin: Tokens.spacingLarge
                rightMargin: Tokens.spacingLarge

                delegate: QQC2.ItemDelegate {
                    id: card
                    required property string jobId
                    required property string name
                    required property string route
                    required property string runState
                    required property real progress
                    required property var stats
                    required property var plan
                    required property string message
                    required property string runDetail

                    readonly property bool current: jobId === page.currentId
                    readonly property bool running: runState === "running"

                    width: ListView.view.width - Tokens.spacingLarge * 2
                    leftInset: 0
                    rightInset: 0
                    topInset: 0
                    bottomInset: 0
                    leftPadding: Tokens.spacingLarge
                    rightPadding: Tokens.spacingLarge
                    topPadding: Tokens.bannerPaddingV
                    bottomPadding: Tokens.bannerPaddingV
                    onClicked: page.currentId = jobId
                    Kirigami.Theme.colorSet: Kirigami.Theme.View
                    Kirigami.Theme.inherit: false
                    // Not highlighted: the selection fill would turn the grey
                    // texts and the progress bar unreadable.
                    background: Rectangle {
                        radius: Tokens.radius
                        color: card.current ? Tokens.toneBackground(card.Kirigami.Theme, "accent")
                             : card.hovered ? Kirigami.ColorUtils.tintWithAlpha(card.Kirigami.Theme.backgroundColor, card.Kirigami.Theme.highlightColor, 0.05)
                             : card.Kirigami.Theme.backgroundColor
                        border.width: card.visualFocus ? 2 : 1
                        border.color: card.visualFocus ? card.Kirigami.Theme.focusColor
                                    : card.current ? card.Kirigami.Theme.highlightColor : Tokens.frameColor(card.Kirigami.Theme)
                    }

                    contentItem: ColumnLayout {
                        spacing: Tokens.spacingSmall
                        RowLayout {
                            spacing: Tokens.spacing
                            StatusDot {
                                // A checked plan waits to be applied.
                                tone: card.runState === "idle" || card.runState === ""
                                      ? (card.plan ? "warning" : "neutral") : page.stateTone(card.runState)
                            }
                            QQC2.Label {
                                text: card.name
                                font.weight: Font.DemiBold
                                elide: Text.ElideRight
                                Layout.fillWidth: true
                            }
                        }
                        HintLabel {
                            Layout.fillWidth: true
                            Layout.leftMargin: Tokens.dotSize + Tokens.spacing
                            text: card.route
                            mono: true
                            font: Tokens.monoSmallFont
                            wrapMode: Text.NoWrap
                            elide: Text.ElideMiddle
                        }
                        HintLabel {
                            Layout.fillWidth: true
                            Layout.leftMargin: Tokens.dotSize + Tokens.spacing
                            wrapMode: Text.NoWrap
                            elide: Text.ElideRight
                            color: card.runState === "failed" ? Tokens.toneText(card.Kirigami.Theme, "negative")
                                                              : Tokens.secondaryText(card.Kirigami.Theme)
                            text: {
                                const extra = card.running
                                      ? i18n("%1 of %2 · %3/s", Format.size(card.stats.bytes), Format.size(card.stats.totalBytes), Format.size(card.stats.speed))
                                      : card.runState === "failed" ? page.runText(card.message, card.runDetail)
                                      : card.plan ? i18n("Dry run: %1 changes", card.plan.add + card.plan.update + card.plan.delete)
                                      : ""
                                return page.stateText(card.runState) + (extra !== "" ? " · " + extra : "")
                            }
                        }
                        ThinProgress {
                            visible: card.running
                            thickness: 4
                            value: card.progress
                            Layout.fillWidth: true
                            Layout.leftMargin: Tokens.dotSize + Tokens.spacing
                        }
                    }
                }
            }

            background: Rectangle {
                color: Kirigami.Theme.backgroundColor
            }
        }

        // --- details ---------------------------------------------------------------
        // The dry-run list fills the free height and scrolls by itself; when the
        // window is too low for it, the details above scroll instead. The run bar
        // stays below them, always visible.
        Item {
            QQC2.SplitView.fillWidth: true

            ColumnLayout {
                anchors.fill: parent
                visible: !!page.job
                spacing: 0

                QQC2.ScrollView {
                    id: detailsScroll
                    Layout.fillWidth: true
                    Layout.fillHeight: true
                    contentWidth: availableWidth
                    contentHeight: detailsBox.height + detailsBox.y + Tokens.px(14)
                    background: null
                    QQC2.ScrollBar.horizontal.policy: QQC2.ScrollBar.AlwaysOff

                    Item {
                        id: detailsBox
                        x: Tokens.pageMarginLarge
                        y: Tokens.px(20)
                        // Not availableWidth: the scroll bar shows in the margin, so its
                        // appearing does not rewrap the texts (and change the height again).
                        width: detailsScroll.width - Tokens.pageMarginLarge * 2
                        // Only the dry-run list takes the free height (three rows at least: it has
                        // no height of its own); without it the cards keep their own heights, as a
                        // stretched column would spread them apart.
                        // Delayed: the layout's implicit height follows the height it is given.
                        Binding on height {
                            delayed: true
                            value: !planList.visible ? details.implicitHeight
                                   : Math.max(details.implicitHeight + Tokens.controlHeightMedium * 3,
                                              detailsScroll.availableHeight - detailsBox.y - Tokens.px(14))
                        }

                    ColumnLayout {
                        id: details
                        anchors.fill: parent
                        spacing: Tokens.px(14)

                        // Title and actions
                        GridLayout {
                            Layout.fillWidth: true
                            Layout.fillHeight: false
                            columns: 3
                            columnSpacing: Tokens.bannerPaddingV
                            rowSpacing: Tokens.spacingSmall
                            QQC2.Label {
                                objectName: "jobTitle"
                                text: page.job ? page.job.name : ""
                                font: Tokens.headingLargeFont
                                elide: Text.ElideRight
                                Layout.fillWidth: true
                                Accessible.role: Accessible.Heading
                            }
                            QQC2.Button {
                                objectName: "editJobButton"
                                icon.name: "document-edit"
                                text: i18nc("@action:button", "Edit…")
                                implicitHeight: Tokens.controlHeightMedium
                                enabled: !page.active
                                onClicked: jobDialog.edit(page.job)
                            }
                            QQC2.Button {
                                objectName: "deleteJobButton"
                                icon.name: "edit-delete"
                                icon.color: enabled ? Kirigami.Theme.negativeTextColor : Kirigami.Theme.disabledTextColor
                                text: i18nc("@action:button", "Delete…")
                                display: QQC2.AbstractButton.IconOnly
                                implicitWidth: Tokens.controlHeightMedium
                                implicitHeight: Tokens.controlHeightMedium
                                enabled: !page.active
                                QQC2.ToolTip.text: text
                                QQC2.ToolTip.visible: hovered
                                QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                                onClicked: deleteJob.open()
                            }
                            HintLabel {
                                visible: page.active
                                Layout.columnSpan: 3
                                Layout.fillWidth: true
                                text: i18n("The job cannot be changed or deleted while it runs.")
                            }
                        }

                        // What the job does: from → to, the mode, its settings
                        Panel {
                            Layout.fillWidth: true
                            contentItem: ColumnLayout {
                                spacing: 0
                                GridLayout {
                                    Layout.fillWidth: true
                                    Layout.margins: Tokens.px(14)
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    columns: width > Tokens.px(520) ? 3 : 1
                                    columnSpacing: Tokens.spacingLarge
                                    rowSpacing: Tokens.spacing
                                    RouteEnd {
                                        endpoint: page.job ? page.job.source : null
                                        caption: i18nc("@title:group job source", "From")
                                        Layout.fillWidth: true
                                        Layout.preferredWidth: 1
                                    }
                                    ColumnLayout {
                                        Layout.alignment: Qt.AlignHCenter
                                        spacing: Tokens.spacingSmall
                                        Badge {
                                            objectName: "jobMode"
                                            Layout.alignment: Qt.AlignHCenter
                                            tone: "accent"
                                            small: false
                                            horizontalPadding: Tokens.bannerPaddingV
                                            text: page.job ? page.modeText(page.job.mode) : ""
                                        }
                                        QQC2.Label {
                                            Layout.alignment: Qt.AlignHCenter
                                            text: "⟶"
                                            font.pointSize: Tokens.pointSize(20)
                                            color: Kirigami.Theme.highlightColor
                                            Accessible.ignored: true
                                        }
                                    }
                                    RouteEnd {
                                        endpoint: page.job ? page.job.dest : null
                                        caption: i18nc("@title:group job destination", "To")
                                        Layout.fillWidth: true
                                        Layout.preferredWidth: 1
                                    }
                                }
                                Kirigami.Separator { Layout.fillWidth: true; opacity: 0.6 }
                                QQC2.Label {
                                    Layout.fillWidth: true
                                    leftPadding: Tokens.cardPadding
                                    rightPadding: Tokens.cardPadding
                                    topPadding: Tokens.bannerPaddingV
                                    bottomPadding: Tokens.bannerPaddingV
                                    wrapMode: Text.Wrap
                                    text: page.job ? page.modeDescription(page.job.mode) : ""
                                    background: Rectangle { color: Tokens.subtleBackground(Kirigami.Theme) }
                                }
                                Kirigami.Separator { Layout.fillWidth: true; opacity: 0.6 }
                                RowLayout {
                                    Layout.fillWidth: true
                                    spacing: 0
                                    SettingCell {
                                        caption: i18nc("@title:group job setting", "Which Files")
                                        step: "files"
                                        readonly property var f: page.job && page.job.filters ? page.job.filters : null
                                        value: f ? i18nc("@info job filters", "Filtered") : i18nc("@info job filters", "All files")
                                        noteName: "jobFiltersLine"
                                        note: !f ? "" : [
                                            ...(f.exclude || []).map(p => "−" + p),
                                            ...(f.include || []).map(p => "+" + p),
                                            f.minSizeBytes ? "≥ " + Format.size(f.minSizeBytes) : "",
                                            f.maxSizeBytes ? "≤ " + Format.size(f.maxSizeBytes) : "",
                                            f.minAgeSeconds ? i18nc("files older than", "older than %1", page.formatAge(f.minAgeSeconds)) : "",
                                            f.maxAgeSeconds ? i18nc("files newer than", "newer than %1", page.formatAge(f.maxAgeSeconds)) : "",
                                            f.deleteExcluded ? i18n("excluded files are deleted") : ""
                                        ].filter(s => s !== "").join(" · ")
                                    }
                                    Kirigami.Separator { Layout.fillHeight: true; opacity: 0.6 }
                                    SettingCell {
                                        caption: i18nc("@title:group job setting", "Transfer")
                                        step: "options"
                                        readonly property var o: page.job ? page.job.options : null
                                        value: !o ? "" : i18np("%1 stream", "%1 streams", o.transfers) + " · "
                                                         + (o.bwLimitMBps > 0 ? i18n("limit %1 MB/s", o.bwLimitMBps) : i18n("no speed limit"))
                                        note: !o ? "" : i18np("%1 retry", "%1 retries", o.retries)
                                                        + (o.checksum ? " · " + i18n("checksum comparison") : "")
                                    }
                                    Kirigami.Separator {
                                        visible: deletionCell.visible
                                        Layout.fillHeight: true
                                        opacity: 0.6
                                    }
                                    SettingCell {
                                        id: deletionCell
                                        visible: !!page.job && page.job.mode === "sync"
                                        caption: i18nc("@title:group job setting", "Deletion Protection")
                                        step: "options"
                                        value: !page.job ? ""
                                               : page.job.options.maxDelete > 0
                                                 ? i18ncp("@info delete threshold", "Confirm over %1 deletion", "Confirm over %1 deletions", page.job.options.maxDelete)
                                                 : i18nc("@info:inrange delete threshold", "No limit")
                                        note: page.plan && page.plan.delete > 0 ? i18np("The dry run deletes %1 file.", "The dry run deletes %1 files.", page.plan.delete) : ""
                                    }
                                }
                            }
                        }

                        MessageBanner {
                            Layout.fillWidth: true
                            visible: page.error !== "" || page.runState === "interrupted"
                            tone: page.error !== "" ? "negative" : "warning"
                            text: page.error !== "" ? page.error : (page.job ? page.runText(page.job.run.message || "", page.job.run.detail) : "")
                        }

                        // Run state
                        Panel {
                            Layout.fillWidth: true
                            visible: page.runState !== "" && page.runState !== "idle"
                            contentItem: ColumnLayout {
                                spacing: Tokens.spacingLarge
                                RowLayout {
                                    Layout.fillWidth: true
                                    Layout.topMargin: Tokens.px(14)
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    spacing: Tokens.spacing
                                    StatusDot {
                                        size: Tokens.px(10)
                                        tone: page.stateTone(page.runState)
                                    }
                                    QQC2.Label {
                                        Layout.fillWidth: true
                                        text: page.stateText(page.runState)
                                        font: Tokens.panelTitleFont
                                        Accessible.role: Accessible.Heading
                                    }
                                    HintLabel {
                                        text: page.job && page.job.run.finished ? i18n("Finished %1", Format.dateTime(new Date(page.job.run.finished)))
                                              : page.job && page.job.run.started ? i18n("Started %1", Format.dateTime(new Date(page.job.run.started))) : ""
                                    }
                                }
                                // Running: percentage, bar and counters
                                ColumnLayout {
                                    id: progressBox
                                    visible: page.active
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    spacing: Tokens.spacingLarge
                                    readonly property var st: page.job ? page.job.run.stats : null
                                    readonly property bool measured: !!st && page.runState === "running" && st.totalBytes > 0
                                    RowLayout {
                                        visible: progressBox.measured
                                        spacing: Tokens.spacingLarge
                                        QQC2.Label {
                                            text: progressBox.measured ? Math.round(progressBox.st.bytes / progressBox.st.totalBytes * 100) + "%" : ""
                                            font.pointSize: Tokens.pointSize(36)
                                            font.weight: Font.DemiBold
                                        }
                                        QQC2.Label {
                                            visible: !!progressBox.st && !!progressBox.st.eta
                                            text: progressBox.st && progressBox.st.eta ? i18n("%1 s left", Math.round(progressBox.st.eta)) : ""
                                            font.pointSize: Tokens.pointSize(14)
                                            Layout.alignment: Qt.AlignBaseline
                                        }
                                    }
                                    ThinProgress {
                                        id: runProgress
                                        objectName: "runProgress"
                                        thickness: Tokens.px(10)
                                        indeterminate: page.runState === "queued" || !page.job || page.job.run.stats.totalBytes === 0
                                        value: page.job && page.job.run.stats.totalBytes > 0
                                               ? page.job.run.stats.bytes / page.job.run.stats.totalBytes : 0
                                        Layout.fillWidth: true
                                        Accessible.name: i18nc("@info:progress", "Run progress")
                                    }
                                    GridLayout {
                                        visible: page.runState === "running" && !!progressBox.st
                                        Layout.fillWidth: true
                                        columns: width > Tokens.px(600) ? 4 : 2
                                        columnSpacing: Tokens.spacingLarge
                                        rowSpacing: Tokens.spacingLarge
                                        Repeater {
                                            model: {
                                                const st = page.job ? page.job.run.stats : null
                                                if (!st)
                                                    return []
                                                return [
                                                    { label: i18nc("@label run statistics", "Transferred"), value: i18nc("amount done of total", "%1 of %2", Format.size(st.bytes), Format.size(st.totalBytes)) },
                                                    { label: i18nc("@label run statistics", "Files"), value: i18nc("amount done of total", "%1 of %2", st.transfers, st.totalTransfers) },
                                                    { label: i18nc("@label run statistics", "Speed"), value: st.speed > 0 ? Format.size(st.speed) + "/s" : "—" },
                                                    { label: i18nc("@label run statistics", "Deleted"), value: String(st.deletes) }
                                                ]
                                            }
                                            delegate: ColumnLayout {
                                                required property var modelData
                                                spacing: Tokens.spacingTiny
                                                Layout.fillWidth: true
                                                Layout.preferredWidth: 1
                                                HintLabel { text: modelData.label }
                                                QQC2.Label { text: modelData.value; font.weight: Font.DemiBold }
                                            }
                                        }
                                    }
                                }
                                // Finished: what was done
                                QQC2.Label {
                                    objectName: "runStats"
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    wrapMode: Text.Wrap
                                    visible: !!page.job && !page.active
                                    text: {
                                        if (!page.job)
                                            return ""
                                        const st = page.job.run.stats
                                        let t = i18n("%1 of %2 transferred · %3 of %4 files", Format.size(st.bytes), Format.size(st.totalBytes), st.transfers, st.totalTransfers)
                                        if (st.deletes > 0)
                                            t += " · " + i18np("%1 deleted", "%1 deleted", st.deletes)
                                        if (page.runState === "running" && st.speed > 0)
                                            t += " · " + Format.size(st.speed) + "/s"
                                        if (page.runState === "running" && st.eta)
                                            t += " · " + i18n("%1 s left", Math.round(st.eta))
                                        return t
                                    }
                                }
                                MessageBanner {
                                    objectName: "runVerify"
                                    readonly property var verify: page.job && page.job.run.verify ? page.job.run.verify : null
                                    visible: !!verify
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    tone: verify && verify.failedCount > 0 ? "negative" : "positive"
                                    iconName: verify && verify.failedCount > 0 ? "dialog-error" : "object-locked"
                                    text: !verify ? ""
                                          : verify.failedCount > 0
                                          ? i18n("Read back with the key “%1”: %2 of %3 checked files do not open (%4).", page.keyName(verify.keyId),
                                                 verify.failedCount, verify.checked, verify.failed.join(", "))
                                          : verify.checked === verify.written
                                          ? i18np("Read back with the key “%2”: the written file opens.", "Read back with the key “%2”: all %1 written files open.",
                                                  verify.checked, page.keyName(verify.keyId))
                                          : i18n("Read back with the key “%1”: %2 random files of %3 written open.", page.keyName(verify.keyId),
                                                 verify.checked, verify.written)
                                }
                                JobSkippedBanner {
                                    objectName: "runSkipped"
                                    report: page.job && !page.active ? page.job.run.skipped : null
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                }
                                MessageBanner {
                                    id: runMessage
                                    objectName: "runMessage"
                                    readonly property var errors: page.job ? page.job.run.errors.slice(0, 20) : []
                                    readonly property string message: page.job && page.runState === "failed"
                                                                      ? page.runText(page.job.run.message || "", page.job.run.detail) : ""
                                    visible: message !== "" || errors.length > 0
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    tone: "negative"
                                    showIcon: false
                                    text: message
                                    Repeater {
                                        model: runMessage.errors
                                        delegate: QQC2.Label {
                                            required property var modelData
                                            Layout.fillWidth: true
                                            wrapMode: Text.WrapAnywhere
                                            font: Tokens.monoFont
                                            color: Tokens.toneText(Kirigami.Theme, "negative")
                                            text: (modelData.path ? modelData.path + ": " : "") + modelData.message
                                        }
                                    }
                                }
                                Item { implicitHeight: Tokens.spacingSmall }
                            }
                        }

                        // Dry run preview
                        Panel {
                            Layout.fillWidth: true
                            Layout.fillHeight: planList.visible
                            contentItem: ColumnLayout {
                                spacing: 0
                                RowLayout {
                                    Layout.fillWidth: true
                                    Layout.margins: Tokens.spacingLarge
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    spacing: Tokens.bannerPaddingV
                                    QQC2.Label {
                                        Layout.fillWidth: true
                                        text: page.plan ? i18n("Preview (dry run) · %1", Format.dateTime(new Date(page.plan.at))) : i18n("Preview (dry run)")
                                        font: Tokens.panelTitleFont
                                        elide: Text.ElideRight
                                        Accessible.role: Accessible.Heading
                                    }
                                    // The backend says when a dry run is outdated (runBlocked).
                                    RowLayout {
                                        readonly property bool stale: !!page.job && page.job.runBlocked === "jobDryRunStale"
                                        visible: page.planExpiry !== ""
                                        spacing: Tokens.spacingMedium
                                        Kirigami.Icon {
                                            source: parent.stale ? "dialog-warning" : "dialog-ok"
                                            implicitWidth: Tokens.iconSize
                                            implicitHeight: implicitWidth
                                        }
                                        QQC2.Label {
                                            objectName: "planFreshness"
                                            font: Tokens.smallFont
                                            color: Tokens.toneText(Kirigami.Theme, parent.stale ? "warning" : "positive")
                                            text: parent.stale ? i18nc("@info dry run", "Outdated")
                                                               : i18nc("@info dry run", "Valid until %1", page.planExpiry)
                                        }
                                    }
                                }
                                // Counters
                                Flow {
                                    visible: !!page.plan
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    Layout.bottomMargin: Tokens.spacingLarge
                                    spacing: Tokens.spacing
                                    PlanCounter { objectName: "planAdd"; tone: "positive"; text: page.plan ? i18n("+%1 upload", page.plan.add) : "" }
                                    PlanCounter { objectName: "planUpdate"; tone: "info"; text: page.plan ? i18n("~%1 update", page.plan.update) : "" }
                                    PlanCounter { objectName: "planDeleteSource"; visible: !!page.plan && page.plan.deleteSource > 0; tone: "negative"; text: page.plan ? i18n("−%1 from source", page.plan.deleteSource || 0) : "" }
                                    PlanCounter { objectName: "planDeleteDirs"; visible: !!page.plan && page.plan.deleteDirs > 0; tone: "negative"; text: page.plan ? i18np("Remove %1 folder", "Remove %1 folders", page.plan.deleteDirs || 0) : "" }
                                    PlanCounter { objectName: "planDelete"; visible: !!page.plan && page.job.mode === "sync"; tone: "negative"; text: page.plan ? i18n("−%1 delete", page.plan.delete) : "" }
                                    HintLabel {
                                        visible: !!page.plan && page.changeCount(page.plan) > 0 && page.plan.same > 0
                                        height: Tokens.controlHeightSmall
                                        verticalAlignment: Text.AlignVCenter
                                        text: page.plan ? i18np("%1 file already matches", "%1 files already match", page.plan.same) : ""
                                    }
                                }
                                HintLabel {
                                    visible: !page.plan
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    Layout.bottomMargin: Tokens.px(14)
                                    font: Tokens.defaultFont
                                    color: Kirigami.Theme.textColor
                                    text: page.job && page.job.mode === "sync"
                                          ? i18n("A sync can delete files in the destination. Run a dry run to see the changes before starting.")
                                          : page.job && page.job.mode === "move"
                                            ? i18n("Run a dry run to see which files would be moved or removed from the source.")
                                            : i18n("Run a dry run to see what would be copied.")
                                }
                                JobSkippedBanner {
                                    objectName: "planSkipped"
                                    planned: true
                                    report: page.plan ? page.plan.skipped : null
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    Layout.bottomMargin: Tokens.px(14)
                                }
                                MessageBanner {
                                    visible: !!page.plan && page.changeCount(page.plan) === 0
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    Layout.bottomMargin: Tokens.px(14)
                                    tone: "positive"
                                    text: i18n("Everything is up to date (%1 identical files).", page.plan ? page.plan.same : 0)
                                }
                                Kirigami.Separator { visible: planList.visible; Layout.fillWidth: true; opacity: 0.6 }
                                ListView {
                                    id: planList
                                    objectName: "planList"
                                    visible: count > 0
                                    Layout.fillWidth: true
                                    Layout.fillHeight: true
                                    clip: true
                                    boundsBehavior: Flickable.StopAtBounds
                                    model: page.plan ? page.plan.items : []
                                    QQC2.ScrollBar.vertical: QQC2.ScrollBar {}
                                    delegate: Item {
                                        id: planRow
                                        required property var modelData
                                        readonly property bool removal: modelData.op === "delete" || modelData.op === "deleteSource" || modelData.op === "deleteDir"
                                        width: ListView.view.width
                                        implicitHeight: Tokens.controlHeightMedium
                                        RowLayout {
                                            anchors.fill: parent
                                            anchors.leftMargin: Tokens.cardPadding
                                            anchors.rightMargin: Tokens.cardPadding + Tokens.spacing // room for the scroll bar
                                            spacing: Tokens.spacing
                                            Item {
                                                implicitWidth: Tokens.px(88)
                                                implicitHeight: mark.implicitHeight
                                                Badge {
                                                    id: mark
                                                    radius: 3
                                                    tone: planRow.modelData.op === "add" ? "positive" : planRow.removal ? "negative" : "info"
                                                    text: planRow.modelData.op === "add" ? i18nc("@item plan operation", "Add")
                                                        : planRow.removal ? i18nc("@item plan operation", "Remove")
                                                        : i18nc("@item plan operation", "Update")
                                                }
                                            }
                                            QQC2.Label {
                                                text: planRow.modelData.path
                                                textFormat: Text.PlainText
                                                font: Tokens.monoFont
                                                elide: Text.ElideMiddle
                                                Layout.fillWidth: true
                                            }
                                            QQC2.Label {
                                                text: planRow.modelData.op === "deleteSource" ? i18n("Remove from source")
                                                    : planRow.modelData.op === "deleteDir" ? (page.job.mode === "move" ? i18n("Remove source folder") : i18n("Remove destination folder"))
                                                    : planRow.modelData.op === "delete" ? "" : Format.size(planRow.modelData.size)
                                                color: Tokens.secondaryText(Kirigami.Theme)
                                            }
                                        }
                                        Kirigami.Separator {
                                            anchors.left: parent.left
                                            anchors.right: parent.right
                                            anchors.bottom: parent.bottom
                                            opacity: 0.4
                                        }
                                    }
                                }
                                ColumnLayout {
                                    Layout.fillWidth: true
                                    Layout.leftMargin: Tokens.cardPadding
                                    Layout.rightMargin: Tokens.cardPadding
                                    spacing: Tokens.spacing
                                    // (not the children's visible: they are hidden while this is)
                                    visible: !!page.plan && (!!page.plan.truncated || (page.plan.keyChecks || []).length > 0
                                                             || !!page.plan.confirmReason || (page.plan.delete > 0 && page.job.mode === "sync"))
                                    Item { implicitHeight: Tokens.spacingSmall }
                                    HintLabel {
                                        visible: !!page.plan && !!page.plan.truncated
                                        text: i18n("…and more")
                                    }
                                    Repeater {
                                        model: page.plan && page.plan.keyChecks ? page.plan.keyChecks : []
                                        delegate: RowLayout {
                                            required property var modelData
                                            readonly property bool ok: modelData.needKey + modelData.otherKey === 0
                                            objectName: "planKeyCheck-" + modelData.side
                                            Layout.fillWidth: true
                                            spacing: Tokens.spacing
                                            Kirigami.Icon {
                                                source: parent.ok ? "object-locked" : "dialog-warning"
                                                implicitWidth: Tokens.iconSize
                                                implicitHeight: implicitWidth
                                                Layout.alignment: Qt.AlignTop
                                            }
                                            QQC2.Label {
                                                Layout.fillWidth: true
                                                wrapMode: Text.Wrap
                                                font: Tokens.smallFont
                                                color: parent.ok ? Tokens.secondaryText(Kirigami.Theme) : Tokens.toneText(Kirigami.Theme, "negative")
                                                text: page.keyCheckText(parent.modelData)
                                            }
                                        }
                                    }
                                    MessageBanner {
                                        objectName: "planConfirmReason"
                                        Layout.fillWidth: true
                                        visible: !!page.plan && !!page.plan.confirmReason
                                        tone: page.plan && page.plan.sourceEmpty ? "negative" : "warning"
                                        text: !page.plan || !page.plan.confirmReason ? ""
                                              : i18np("The sync would delete %1 file.", "The sync would delete %1 files.", page.plan.delete)
                                                + " " + BackendTexts.detail(page.plan.confirmReason)
                                    }
                                    MessageBanner {
                                        Layout.fillWidth: true
                                        visible: !!page.plan && page.plan.delete > 0 && page.job.mode === "sync"
                                        tone: page.plan && page.plan.deletesRecoverable ? "info" : "warning"
                                        text: !page.plan ? ""
                                              : page.plan.deletesRecoverable
                                              ? i18np("The sync will delete %1 object in the bucket. Versioning is enabled: it becomes a delete marker and can be restored.",
                                                      "The sync will delete %1 objects in the bucket. Versioning is enabled: they become delete markers and can be restored.", page.plan.delete)
                                              : i18np("The sync will delete %1 file in the destination. This cannot be undone.",
                                                      "The sync will delete %1 files in the destination. This cannot be undone.", page.plan.delete)
                                    }
                                    Item { implicitHeight: Tokens.spacingSmall }
                                }
                            }
                        }

                    }
                    }
                }

                // Run bar: why Run is unavailable, dry run, run / cancel
                Panel {
                    Layout.fillWidth: true
                    Layout.leftMargin: Tokens.pageMarginLarge
                    Layout.rightMargin: Tokens.pageMarginLarge
                    Layout.bottomMargin: Tokens.px(20)
                    contentItem: FooterBar {
                        subtle: true
                        topBorder: false
                        radius: Tokens.radius - 1
                        topPadding: Tokens.spacingLarge
                        bottomPadding: Tokens.spacingLarge
                        // The backend says whether job.run would start the job (canRun) and why not.
                        note: !page.job || page.active || page.job.canRun ? "" : BackendTexts.detail(page.job.runBlocked || "")
                        QQC2.BusyIndicator {
                            visible: page.dryRunning
                            running: visible
                            implicitWidth: Tokens.controlHeightLarge
                            implicitHeight: Tokens.controlHeightLarge
                        }
                        QQC2.Button {
                            objectName: "dryRunButton"
                            implicitHeight: Tokens.controlHeightLarge
                            text: page.plan ? i18nc("@action:button", "Repeat Dry Run") : i18nc("@action:button", "Dry Run")
                            enabled: !page.active && !page.dryRunning
                            onClicked: page.dryRun()
                        }
                        QQC2.Button {
                            objectName: "cancelButton"
                            visible: page.active
                            implicitHeight: Tokens.controlHeightLarge
                            text: i18nc("@action:button", "Cancel")
                            icon.name: "media-playback-stop"
                            onClicked: page.cancel()
                        }
                        AccentButton {
                            objectName: "runButton"
                            visible: !page.active
                            implicitHeight: Tokens.controlHeightLarge
                            text: page.job && page.job.mode === "sync" ? i18nc("@action:button", "Start Sync")
                                  : page.job && page.job.mode === "move" ? i18nc("@action:button", "Start Move") : i18nc("@action:button", "Start Copy")
                            icon.name: "media-playback-start"
                            // The backend says whether job.run would start the job, and
                            // sends a job.event when a dry run expires.
                            enabled: !!page.job && !page.dryRunning && !!page.job.canRun
                            QQC2.ToolTip.text: page.job ? BackendTexts.detail(page.job.runBlocked || "") : ""
                            QQC2.ToolTip.visible: hovered && !enabled && QQC2.ToolTip.text !== ""
                            onClicked: page.run()
                        }
                    }
                }
            }

            Kirigami.PlaceholderMessage {
                anchors.centerIn: parent
                visible: !page.job && listView.count > 0
                text: i18n("Select a job")
            }
        }
    }

    function connectionName(id) {
        const i = ConnectionList.indexOf("id", id)
        return i >= 0 ? ConnectionList.get(i).name : ""
    }

    JobDialog {
        id: jobDialog
        objectName: "jobDialog"
        onSaved: (id, created) => {
            page.loadKeys()
            page.currentId = id
            // "Before the first run you will see the list of changes."
            if (created && jobDialog.mode === "sync")
                page.dryRun()
        }
    }

    DangerConfirm {
        id: deleteJob
        title: i18nc("@title:dialog", "Delete Sync Job")
        message: i18n("Delete the job “%1”? Files are not touched.", page.job ? page.job.name : "")
        actionText: i18nc("@action:button", "Delete Job")
        onConfirmed: Api.jobDelete({ id: page.currentId }, (r, err) => { if (err) page.error = BackendTexts.errorText(err) })
    }

    DangerConfirm {
        id: confirmDeletes
        objectName: "confirmDeletes"
        title: i18nc("@title:dialog", "Confirm Deletions")
        confirmText: page.plan ? String(page.plan.delete) : ""
        message: {
            if (!page.plan || !page.job)
                return ""
            const count = i18np("The sync would delete %1 file.", "The sync would delete %1 files.", page.plan.delete)
            const undo = page.plan.deletesRecoverable
                       ? i18n("Versioning is enabled: they become delete markers and can be restored.")
                       : i18n("This cannot be undone.")
            return count + " " + BackendTexts.detail(page.plan.confirmReason) + " " + undo
        }
        actionText: i18nc("@action:button", "Start Sync")
        // The number typed is what the backend checks against the plan.
        onConfirmed: page.start({ id: page.currentId, confirmDeletes: parseInt(confirmText) })
    }
}

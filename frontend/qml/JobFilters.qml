// SPDX-License-Identifier: Apache-2.0
// Filters of a sync job: name patterns, size and age limits, deleting
// excluded files. The backend normalizes and checks them (job.validate).
pragma ComponentBehavior: Bound
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app

ColumnLayout {
    id: root

    property string mode: "sync"
    // The destination's name, for the texts.
    property string destLabel: ""
    signal edited()

    readonly property var sizeUnits: [
        { text: i18nc("@item:inlistbox size unit", "KiB"), factor: 1024 },
        { text: i18nc("@item:inlistbox size unit", "MiB"), factor: 1024 * 1024 },
        { text: i18nc("@item:inlistbox size unit", "GiB"), factor: 1024 * 1024 * 1024 }
    ]
    readonly property var ageUnits: [
        { text: i18nc("@item:inlistbox age unit", "hours"), factor: 3600 },
        { text: i18nc("@item:inlistbox age unit", "days"), factor: 86400 }
    ]

    function load(f) {
        f = f || {}
        exclude.load((f.exclude || []).join("\n"))
        include.load((f.include || []).join("\n"))
        minSize.load(f.minSizeBytes || 0)
        maxSize.load(f.maxSizeBytes || 0)
        minAge.load(f.minAgeSeconds || 0)
        maxAge.load(f.maxAgeSeconds || 0)
        deleteExcluded.checked = !!f.deleteExcluded
    }

    // The backend trims the lines and drops empty ones.
    function value() {
        return {
            exclude: exclude.allText.split("\n"), include: include.allText.split("\n"),
            minSizeBytes: minSize.amount, maxSizeBytes: maxSize.amount,
            minAgeSeconds: minAge.amount, maxAgeSeconds: maxAge.amount,
            // the choice is only offered for a sync
            deleteExcluded: mode === "sync" && deleteExcluded.checked
        }
    }

    function count(text) {
        return text.split("\n").filter(l => l.trim() !== "").length
    }

    readonly property string summary: {
        const parts = []
        const ex = count(exclude.allText), inc = count(include.allText)
        if (ex > 0)
            parts.push(i18np("%1 exclusion", "%1 exclusions", ex))
        if (inc > 0)
            parts.push(i18np("only %1 pattern", "only %1 patterns", inc))
        if (minSize.amount > 0)
            parts.push(i18nc("files of at least this size", "≥ %1", minSize.label))
        if (maxSize.amount > 0)
            parts.push(i18nc("files of at most this size", "≤ %1", maxSize.label))
        if (minAge.amount > 0)
            parts.push(i18nc("files older than", "older than %1", minAge.label))
        if (maxAge.amount > 0)
            parts.push(i18nc("files newer than", "newer than %1", maxAge.label))
        if (mode === "sync" && deleteExcluded.checked)
            parts.push(i18n("excluded files are deleted"))
        return parts.length > 0 ? parts.join(" · ") : i18n("all files")
    }

    readonly property bool empty: summary === i18n("all files")

    function clear() {
        load({})
        edited()
    }

    // A limit: a number and a unit; 0 = no limit.
    component Limit: RowLayout {
        id: limit
        property var units: []
        readonly property real amount: number.value * units[unit.currentIndex].factor
        readonly property string label: number.value + " " + units[unit.currentIndex].text
        function load(v) {
            let i = units.length - 1
            while (i > 0 && (v === 0 || v % units[i].factor !== 0))
                --i
            unit.currentIndex = i
            number.value = Math.round(v / units[i].factor)
        }
        spacing: Tokens.spacing
        QQC2.SpinBox {
            id: number
            implicitHeight: Tokens.controlHeightMedium
            from: 0
            to: 1000000
            editable: true
            textFromValue: (value, locale) => value === 0 ? i18nc("@item:inrange filter limit", "No limit")
                                                          : Number(value).toLocaleString(locale, "f", 0)
            valueFromText: (text, locale) => {
                try {
                    return Number.fromLocaleString(locale, text)
                } catch (e) {
                    return 0 // "No limit" or nothing
                }
            }
            onValueModified: root.edited()
        }
        QQC2.ComboBox {
            id: unit
            implicitHeight: Tokens.controlHeightMedium
            model: limit.units.map(u => u.text)
            onActivated: root.edited()
        }
    }

    // A list of patterns: the saved ones as rows, and a field for the next.
    // text holds the list one pattern per line; what is typed into the field
    // counts too, so nothing typed is lost on saving.
    component RuleList: ColumnLayout {
        id: rules
        property string text: ""
        property string emptyText
        property alias placeholderText: field.placeholderText
        property string fieldName
        readonly property var items: text.split("\n").filter(l => l.trim() !== "")
        readonly property string allText: field.text.trim() === "" ? text : items.concat([field.text]).join("\n")

        function load(t) {
            text = t
            field.text = ""
        }
        function add() {
            if (field.text.trim() === "")
                return
            const t = items.concat([field.text.trim()]).join("\n")
            field.text = ""
            text = t
        }
        function remove(i) {
            const list = items.slice()
            list.splice(i, 1)
            text = list.join("\n")
        }

        onTextChanged: root.edited()
        spacing: Tokens.spacingMedium

        Repeater {
            model: rules.items
            delegate: Rectangle {
                id: row
                required property string modelData
                required property int index
                Layout.fillWidth: true
                implicitHeight: Tokens.controlHeightMedium
                radius: Tokens.radiusSmall
                color: Tokens.subtleBackground(Kirigami.Theme)
                border.color: Tokens.frameColor(Kirigami.Theme)
                RowLayout {
                    anchors.fill: parent
                    anchors.leftMargin: Tokens.bannerPaddingV
                    anchors.rightMargin: Tokens.spacingSmall
                    spacing: Tokens.spacing
                    QQC2.Label {
                        text: row.modelData
                        textFormat: Text.PlainText
                        font: Tokens.monoFont
                        elide: Text.ElideMiddle
                        Layout.fillWidth: true
                    }
                    QQC2.ToolButton {
                        icon.name: "window-close-symbolic"
                        display: QQC2.AbstractButton.IconOnly
                        text: i18nc("@action:button", "Remove rule %1", row.modelData)
                        implicitWidth: Tokens.px(28)
                        implicitHeight: Tokens.px(28)
                        QQC2.ToolTip.text: text
                        QQC2.ToolTip.visible: hovered
                        QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                        onClicked: rules.remove(row.index)
                    }
                }
            }
        }
        Rectangle {
            visible: rules.items.length === 0
            Layout.fillWidth: true
            implicitHeight: Math.max(Tokens.px(52), emptyLabel.implicitHeight + Tokens.spacing * 2)
            radius: Tokens.radiusSmall
            color: "transparent"
            border.color: Tokens.frameColor(Kirigami.Theme)
            HintLabel {
                id: emptyLabel
                anchors.fill: parent
                anchors.margins: Tokens.spacing
                horizontalAlignment: Text.AlignHCenter
                verticalAlignment: Text.AlignVCenter
                text: rules.emptyText
            }
        }
        RowLayout {
            Layout.fillWidth: true
            spacing: Tokens.spacingMedium
            QQC2.TextField {
                id: field
                objectName: rules.fieldName
                Layout.fillWidth: true
                implicitHeight: Tokens.controlHeightMedium
                font: Tokens.monoFont
                onTextEdited: root.edited()
                onAccepted: rules.add()
            }
            QQC2.Button {
                objectName: rules.objectName + "Add"
                implicitHeight: Tokens.controlHeightMedium
                text: i18nc("@action:button add a filter pattern", "Add")
                enabled: field.text.trim() !== ""
                onClicked: rules.add()
            }
        }
    }

    component Section: QQC2.Control {
        id: section
        property string title
        property string subtitle
        default property alias content: body.data
        Layout.fillWidth: true
        Kirigami.Theme.colorSet: Kirigami.Theme.View
        Kirigami.Theme.inherit: false
        leftPadding: Tokens.px(14)
        rightPadding: Tokens.px(14)
        topPadding: Tokens.px(14)
        bottomPadding: Tokens.px(14)
        background: Rectangle {
            color: section.Kirigami.Theme.backgroundColor
            border.color: Tokens.frameColor(section.Kirigami.Theme)
            radius: Tokens.radius
        }
        contentItem: ColumnLayout {
            spacing: Tokens.bannerPaddingV
            ColumnLayout {
                spacing: Tokens.spacingTiny
                Layout.fillWidth: true
                QQC2.Label {
                    text: section.title
                    font: Tokens.cardTitleFont
                    Layout.fillWidth: true
                    wrapMode: Text.Wrap
                    Accessible.role: Accessible.Heading
                }
                HintLabel {
                    visible: text !== ""
                    text: section.subtitle
                    Layout.fillWidth: true
                    Layout.preferredWidth: 1
                }
            }
            ColumnLayout {
                id: body
                spacing: Tokens.bannerPaddingV
                Layout.fillWidth: true
            }
        }
    }

    readonly property var helpRules: [
        { rule: "*.tmp", text: i18n("Every file ending in .tmp, in any folder: a pattern without a leading “/” applies at any depth.") },
        { rule: "drafts/**", text: i18n("Everything inside the drafts folder: “**” matches across folders.") },
        { rule: "/cache/**", text: i18n("Only the cache folder at the top of the source: a leading “/” ties the pattern to the source folder or prefix.") },
        { rule: "photo-*.jpg", text: i18n("“*” matches any characters within one folder or file name.") }
    ]

    QtObject {
        id: deleteExcluded
        objectName: "deleteExcluded"
        property bool checked: false
    }

    spacing: Tokens.cardSpacing

    GridLayout {
        Layout.fillWidth: true
        columns: root.width > Tokens.px(660) ? 2 : 1
        columnSpacing: Tokens.spacingLarge
        rowSpacing: Tokens.spacingLarge

        Section {
            Layout.alignment: Qt.AlignTop
            Layout.preferredWidth: 1
            title: i18nc("@title:group filter patterns", "Do Not Transfer")
            subtitle: i18n("Files and folders to skip.")
            RuleList {
                id: exclude
                objectName: "filterExclude"
                fieldName: "filterExcludeField"
                Layout.fillWidth: true
                emptyText: i18n("Nothing is excluded.")
                placeholderText: "*.tmp, node_modules/**"
            }
        }
        Section {
            Layout.alignment: Qt.AlignTop
            Layout.preferredWidth: 1
            title: i18nc("@title:group filter patterns", "Transfer Only")
            subtitle: i18n("If the list is empty, all files are transferred.")
            RuleList {
                id: include
                objectName: "filterInclude"
                fieldName: "filterIncludeField"
                Layout.fillWidth: true
                emptyText: i18n("The list is empty: all files are transferred, except the excluded ones.")
                placeholderText: "*.jpg, photos/**"
            }
            HintLabel {
                text: i18n("A file that matches both lists is not transferred: exclusions win.")
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
        }
    }

    // How to write rules (collapsed)
    QQC2.Control {
        id: help
        property bool open: false
        Layout.fillWidth: true
        Kirigami.Theme.colorSet: Kirigami.Theme.View
        Kirigami.Theme.inherit: false
        leftPadding: 1
        rightPadding: 1
        topPadding: 1
        bottomPadding: 1
        background: Rectangle {
            color: help.Kirigami.Theme.backgroundColor
            border.color: Tokens.frameColor(help.Kirigami.Theme)
            radius: Tokens.radius
        }
        contentItem: ColumnLayout {
            spacing: 0
            QQC2.ItemDelegate {
                objectName: "filterHelpToggle"
                Layout.fillWidth: true
                implicitHeight: Tokens.rowHeightLarge - 2
                leftPadding: Tokens.px(13)
                onClicked: help.open = !help.open
                Accessible.role: Accessible.Button
                Accessible.name: helpTitle.text
                contentItem: RowLayout {
                    spacing: Tokens.bannerPaddingV
                    Kirigami.Icon {
                        source: help.open ? "arrow-down" : "arrow-right"
                        implicitWidth: Tokens.iconSize
                        implicitHeight: implicitWidth
                    }
                    QQC2.Label {
                        id: helpTitle
                        text: i18nc("@title:group", "How to Write Rules")
                        font.weight: Font.DemiBold
                        Layout.fillWidth: true
                    }
                }
            }
            GridLayout {
                visible: help.open
                columns: 2
                columnSpacing: Tokens.px(14)
                rowSpacing: Tokens.spacingMedium
                Layout.fillWidth: true
                Layout.leftMargin: Tokens.px(13)
                Layout.rightMargin: Tokens.px(13)
                Layout.bottomMargin: Tokens.spacingLarge

                Repeater {
                    model: root.helpRules
                    delegate: QQC2.Label {
                        required property var modelData
                        required property int index
                        text: modelData.rule
                        font: Tokens.monoFont
                        Layout.row: index
                        Layout.column: 0
                        Layout.alignment: Qt.AlignTop
                    }
                }
                Repeater {
                    model: root.helpRules
                    delegate: HintLabel {
                        required property var modelData
                        required property int index
                        text: modelData.text
                        color: Kirigami.Theme.textColor
                        Layout.row: index
                        Layout.column: 1
                        Layout.fillWidth: true
                        Layout.preferredWidth: 1
                    }
                }
            }
        }
    }

    Section {
        title: i18nc("@title:group", "Size and Modification Time")
        GridLayout {
            Layout.fillWidth: true
            columns: root.width > Tokens.px(660) ? 4 : 2
            columnSpacing: Tokens.spacingLarge
            rowSpacing: Tokens.spacing
            QQC2.Label { text: i18nc("@label:spinbox", "Files of at least:") }
            Limit { id: minSize; objectName: "filterMinSize"; units: root.sizeUnits; Layout.fillWidth: true }
            QQC2.Label { text: i18nc("@label:spinbox", "Files of at most:") }
            Limit { id: maxSize; objectName: "filterMaxSize"; units: root.sizeUnits; Layout.fillWidth: true }
            QQC2.Label { text: i18nc("@label:spinbox", "Files older than:") }
            Limit { id: minAge; objectName: "filterMinAge"; units: root.ageUnits; Layout.fillWidth: true }
            QQC2.Label { text: i18nc("@label:spinbox", "Files newer than:") }
            Limit { id: maxAge; objectName: "filterMaxAge"; units: root.ageUnits; Layout.fillWidth: true }
        }
    }

    // Excluded files already in the destination. Offered for a sync only;
    // shown (disabled) for the other modes too, so the dialog keeps its size.
    Section {
        title: root.destLabel !== "" ? i18nc("@title:group", "Excluded Files Already in “%1”", root.destLabel)
                                     : i18nc("@title:group", "Excluded Files Already in the Destination")
        OptionCard {
            objectName: "keepExcluded"
            Layout.fillWidth: true
            compact: true
            enabled: root.mode === "sync"
            checked: root.mode !== "sync" || !deleteExcluded.checked
            title: i18nc("@option:radio excluded files", "Leave them as they are")
            description: i18n("Files the filters exclude stay in the destination untouched.")
            onClicked: if (deleteExcluded.checked) { deleteExcluded.checked = false; root.edited() }
        }
        OptionCard {
            objectName: "deleteExcludedOption"
            Layout.fillWidth: true
            compact: true
            enabled: root.mode === "sync"
            checked: root.mode === "sync" && deleteExcluded.checked
            title: i18nc("@option:check", "Delete excluded files from the destination")
            description: i18n("Files the filters exclude are deleted from the destination too. The dry run lists them.")
            onClicked: if (!deleteExcluded.checked) { deleteExcluded.checked = true; root.edited() }
        }
        HintLabel {
            text: i18n("Only a sync can delete excluded files from the destination.")
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
    }
}

import AppKit
import SwiftUI

// The look shared by the screens: what the system has no control or color
// for (tones, chips, banners, cards, grouped rows, the frame of a sheet).
// Windows, sidebars, toolbars, tables, alerts, menus, fields, toggles and
// segments stay the system's.

extension Color {
    /// A color of its own for light and dark (no asset catalog: actool comes
    /// only with Xcode).
    static func adaptive(light: UInt32, dark: UInt32) -> Color {
        Color(
            nsColor: NSColor(name: nil) { appearance in
                let hex = appearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua ? dark : light
                return NSColor(
                    srgbRed: CGFloat((hex >> 16) & 0xff) / 255, green: CGFloat((hex >> 8) & 0xff) / 255,
                    blue: CGFloat(hex & 0xff) / 255, alpha: 1)
            })
    }
}

enum Palette {
    /// Text between primary and secondary: table cells but the name, group
    /// headers, status lines.
    static let strongSecondary = Color(nsColor: .labelColor).opacity(0.85)
    static let groupFill = Color(nsColor: .tertiarySystemFill)
    static let neutralFill = Color(nsColor: .secondarySystemFill)
    /// systemRed is too light for text (3.6:1 on white).
    static let dangerText = Color.adaptive(light: 0xb3261b, dark: 0xff8078)
    static let dangerFill = Color.adaptive(light: 0xc4271b, dark: 0xc93a2f)
}

/// The tone of chips, operation marks and banners: dark ink on a light fill
/// of the same hue (light from the design; dark keeps the ink ≥ 4.5:1).
enum Tone {
    case success, info, warning, danger, neutral

    var fill: Color {
        switch self {
        case .success: .adaptive(light: 0xdcf2e3, dark: 0x1f3a27)
        case .info: .adaptive(light: 0xe3eefc, dark: 0x1c2f4a)
        case .warning: .adaptive(light: 0xfdebd0, dark: 0x3d2c14)
        case .danger: .adaptive(light: 0xfde4e1, dark: 0x45201d)
        case .neutral: Palette.neutralFill
        }
    }

    var ink: Color {
        switch self {
        case .success: .adaptive(light: 0x19642f, dark: 0x6fdc8c)
        case .info: .adaptive(light: 0x0b4f9c, dark: 0x7cb8ff)
        case .warning: .adaptive(light: 0x8a4600, dark: 0xffb35c)
        case .danger: .adaptive(light: 0xa3231a, dark: 0xff8a80)
        case .neutral: Palette.strongSecondary
        }
    }

    var bannerFill: Color {
        switch self {
        case .success: .adaptive(light: 0xe9f6ed, dark: 0x1a3121)
        case .info: .adaptive(light: 0xe3eefc, dark: 0x1a2a40)
        case .warning: .adaptive(light: 0xfff3e0, dark: 0x382a14)
        case .danger: .adaptive(light: 0xfdeceb, dark: 0x3d1d1a)
        case .neutral: Palette.groupFill
        }
    }

    var bannerInk: Color {
        switch self {
        case .success: .adaptive(light: 0x17552a, dark: 0x8fe3a5)
        case .info: .adaptive(light: 0x0b4f9c, dark: 0x8fc3ff)
        case .warning: .adaptive(light: 0x6e3b00, dark: 0xffc27a)
        case .danger: .adaptive(light: 0x8a1d15, dark: 0xff9b92)
        case .neutral: .primary
        }
    }

    var symbol: String {
        switch self {
        case .success: "checkmark.circle"
        case .info, .neutral: "info.circle"
        case .warning: "exclamationmark.triangle"
        case .danger: "xmark.octagon"
        }
    }
}

// On macOS caption is 10 pt; the design's smallest text is 11 (subheadline).
extension Font {
    static let sheetTitle = Font.system(size: 14, weight: .bold)
    static let groupHeader = Font.callout.weight(.semibold)
    static let chip = Font.callout.weight(.medium)
    static let note = Font.subheadline
    static let noteMono = Font.subheadline.monospaced()
    static let lockTitle = Font.system(size: 20, weight: .bold)
    static let sectionHeader = Font.subheadline.weight(.semibold)
}

// MARK: Chips

struct StatusChip: View {
    enum Variant {
        case filled
        /// A hairline, no fill: a state not known yet.
        case outlined
        /// Text only, aligned with the chips' text.
        case plain
    }

    let text: String
    var tone: Tone
    var variant: Variant
    /// In a selected table row (white on the accent).
    var selected: Bool

    // A literal goes to the LocalizedStringResource overload and is translated
    // (and extracted, as by Text); a String is shown as it is. The same in
    // GroupedRows, FormRow and SheetScaffold.
    // periphery:ignore - the literal overload of the family; callers pass String(localized:) for now
    init(
        _ text: LocalizedStringResource, tone: Tone = .neutral, variant: Variant = .filled,
        selected: Bool = false
    ) {
        self.init(String(localized: text), tone: tone, variant: variant, selected: selected)
    }

    @_disfavoredOverload
    init(_ text: String, tone: Tone = .neutral, variant: Variant = .filled, selected: Bool = false) {
        self.text = text
        self.tone = tone
        self.variant = variant
        self.selected = selected
    }

    var body: some View {
        Text(text)
            .font(.chip)
            .lineLimit(1)
            .padding(.horizontal, variant == .plain ? 0 : 8)
            .frame(minHeight: 20)
            .foregroundStyle(foreground)
            .background(background, in: Capsule())
            .overlay {
                if variant == .outlined && !selected {
                    Capsule().strokeBorder(.secondary, lineWidth: 1)
                }
            }
    }

    private var foreground: AnyShapeStyle {
        if selected { return AnyShapeStyle(.white) }
        return variant == .filled ? AnyShapeStyle(tone.ink) : AnyShapeStyle(.secondary)
    }

    private var background: AnyShapeStyle {
        if selected { return variant == .plain ? AnyShapeStyle(.clear) : AnyShapeStyle(.white.opacity(0.24)) }
        return variant == .filled ? AnyShapeStyle(tone.fill) : AnyShapeStyle(.clear)
    }
}

struct OpMark: View {
    let symbol: String
    let tone: Tone

    init(_ symbol: String, tone: Tone) {
        self.symbol = symbol
        self.tone = tone
    }

    var body: some View {
        Text(symbol)
            .font(.callout.bold())
            .foregroundStyle(tone.ink)
            .frame(width: 18, height: 18)
            .background(tone.fill, in: .rect(cornerRadius: 5))
    }
}

struct CounterPill: View {
    let count: Int

    init(_ count: Int) {
        self.count = count
    }

    var body: some View {
        Text(Formats.integer(count))
            .font(.note.weight(.semibold))
            .monospacedDigit()
            .foregroundStyle(Palette.strongSecondary)
            .padding(.horizontal, 6)
            .frame(minWidth: 18, minHeight: 18)
            .background(Palette.neutralFill, in: Capsule())
    }
}

/// A 5 pt progress bar for rows and cards, where the system's bar is too heavy.
struct ThinProgress: View {
    let value: Double

    var body: some View {
        let fraction = value.isFinite ? min(max(value, 0), 1) : 0
        GeometryReader { g in
            Capsule().fill(Color(nsColor: .systemFill))
                .overlay(alignment: .leading) {
                    Capsule().fill(.tint)
                        .frame(width: g.size.width * fraction)
                }
        }
        .frame(height: 5)
        .accessibilityElement()
        .accessibilityValue(Text(fraction, format: .percent.precision(.fractionLength(0))))
    }
}

// MARK: Icons

/// The icon of a folder or a file (the table, the inspector, a job's places):
/// the design's own colors, not the accent.
struct ObjectIcon: View {
    let isFolder: Bool
    var size: CGFloat = 18

    private static let folderFill = Color.adaptive(light: 0x7cbdf2, dark: 0x3f7fba)
    private static let folderLine = Color.adaptive(light: 0x3b8fd6, dark: 0x7cbdf2)
    private static let fileFill = Color.adaptive(light: 0xffffff, dark: 0x3a3a3c)
    private static let fileLine = Color.adaptive(light: 0xa1a1a6, dark: 0x98989d)

    var body: some View {
        ZStack {
            if isFolder {
                Glyph(kind: .folder).fill(Self.folderFill)
                Glyph(kind: .folder).stroke(Self.folderLine, style: line)
                Glyph(kind: .folderTab).stroke(Self.folderLine, style: line)
            } else {
                Glyph(kind: .file).fill(Self.fileFill)
                Glyph(kind: .file).stroke(Self.fileLine, style: line)
                Glyph(kind: .fileFold).stroke(Self.fileLine, style: line)
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }

    private var line: StrokeStyle {
        StrokeStyle(lineWidth: size / 24, lineJoin: .round)
    }

    /// The design's 24-unit paths.
    private struct Glyph: Shape {
        enum Kind {
            case folder, folderTab, file, fileFold
        }

        let kind: Kind

        func path(in rect: CGRect) -> Path {
            let u = rect.width / 24
            func pt(_ x: CGFloat, _ y: CGFloat) -> CGPoint { CGPoint(x: x * u, y: y * u) }
            var p = Path()
            switch kind {
            case .folder:
                p.move(to: pt(2.5, 9.5))
                p.addArc(tangent1End: pt(2.5, 5.5), tangent2End: pt(4.5, 5.5), radius: 2 * u)
                p.addLine(to: pt(8.8, 5.5))
                p.addLine(to: pt(10.8, 7.5))
                p.addLine(to: pt(19.5, 7.5))
                p.addArc(tangent1End: pt(21.5, 7.5), tangent2End: pt(21.5, 9.5), radius: 2 * u)
                p.addLine(to: pt(21.5, 17.5))
                p.addArc(tangent1End: pt(21.5, 19.5), tangent2End: pt(19.5, 19.5), radius: 2 * u)
                p.addLine(to: pt(4.5, 19.5))
                p.addArc(tangent1End: pt(2.5, 19.5), tangent2End: pt(2.5, 17.5), radius: 2 * u)
                p.closeSubpath()
            case .folderTab:
                p.move(to: pt(2.5, 10))
                p.addLine(to: pt(21.5, 10))
            case .file:
                p.move(to: pt(6, 2.5))
                p.addLine(to: pt(14.5, 2.5))
                p.addLine(to: pt(19, 7))
                p.addLine(to: pt(19, 21.5))
                p.addLine(to: pt(6, 21.5))
                p.closeSubpath()
            case .fileFold:
                p.move(to: pt(14.5, 2.5))
                p.addLine(to: pt(14.5, 7))
                p.addLine(to: pt(19, 7))
            }
            return p
        }
    }
}

/// A bucket: the design's own icon (SF Symbols has none).
struct BucketIcon: View {
    var size: CGFloat = 15

    var body: some View {
        BucketShape()
            .stroke(.foreground, style: StrokeStyle(lineWidth: size * 1.6 / 24, lineCap: .round, lineJoin: .round))
            .frame(width: size, height: size)
            .accessibilityHidden(true)
    }
}

private struct BucketShape: Shape {
    func path(in rect: CGRect) -> Path {
        let u = rect.width / 24
        func pt(_ x: CGFloat, _ y: CGFloat) -> CGPoint { CGPoint(x: x * u, y: y * u) }
        var p = Path()
        p.move(to: pt(4, 7))
        p.addLine(to: pt(20, 7))
        p.addLine(to: pt(18.4, 19.2))
        p.addQuadCurve(to: pt(16.4, 21), control: pt(18.3, 21))
        p.addLine(to: pt(7.6, 21))
        p.addQuadCurve(to: pt(5.6, 19.2), control: pt(5.7, 21))
        p.closeSubpath()
        p.move(to: pt(4, 7))
        p.addCurve(to: pt(12, 4), control1: pt(4, 5.3), control2: pt(7.6, 4))
        p.addCurve(to: pt(20, 7), control1: pt(16.4, 4), control2: pt(20, 5.3))
        return p
    }
}

// MARK: Surfaces

struct Banner<Content: View>: View {
    let tone: Tone
    var systemImage: String?
    var showsIcon: Bool
    @ViewBuilder let content: Content

    /// `systemImage` replaces the tone's icon; `showsIcon: false` leaves the
    /// icons to the content (a list of warnings with their own).
    init(_ tone: Tone, systemImage: String? = nil, showsIcon: Bool = true, @ViewBuilder content: () -> Content) {
        self.tone = tone
        self.systemImage = systemImage
        self.showsIcon = showsIcon
        self.content = content()
    }

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            if showsIcon {
                Image(systemName: systemImage ?? tone.symbol)
                    .font(.body)
                    .accessibilityHidden(true)
            }
            VStack(alignment: .leading, spacing: 8) {
                content
            }
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .font(.callout)
        .foregroundStyle(tone.bannerInk)
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tone.bannerFill, in: .rect(cornerRadius: 10))
    }
}

struct Card<Content: View>: View {
    var inset: Bool
    @ViewBuilder let content: Content

    /// `inset: false` for content that pads its own rows (a list).
    init(inset: Bool = true, @ViewBuilder content: () -> Content) {
        self.inset = inset
        self.content = content()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            content
        }
        .padding(.horizontal, inset ? 14 : 0)
        .padding(.vertical, inset ? 12 : 0)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color(nsColor: .controlBackgroundColor), in: .rect(cornerRadius: 12))
        .overlay { RoundedRectangle(cornerRadius: 12).strokeBorder(.separator, lineWidth: 0.5) }
    }
}

enum RowDensity {
    case regular
    case compact

    var minHeight: CGFloat { self == .regular ? 38 : 30 }
}

// Not @Entry: the Command Line Tools have no SwiftUI macro plugin.
private struct RowDensityKey: EnvironmentKey {
    static let defaultValue = RowDensity.regular
}

extension EnvironmentValues {
    var rowDensity: RowDensity {
        get { self[RowDensityKey.self] }
        set { self[RowDensityKey.self] = newValue }
    }
}

/// Rows grouped in a rounded block outside a `Form` (sheets laid out by hand,
/// the inspector); the rows are `FormRow`s with `Divider()`s between them.
struct GroupedRows<Content: View>: View {
    enum Surface {
        /// White with a hairline: on a sheet or a gray window.
        case raised
        /// The group fill, no hairline: on a white surface.
        case filled
    }

    var title: String?
    var footer: String?
    var density: RowDensity
    var surface: Surface
    @ViewBuilder let rows: Content

    init(
        _ title: LocalizedStringResource, footer: String? = nil, density: RowDensity = .regular,
        surface: Surface = .raised, @ViewBuilder rows: () -> Content
    ) {
        self.init(String(localized: title), footer: footer, density: density, surface: surface, rows: rows)
    }

    @_disfavoredOverload
    init(
        _ title: String? = nil, footer: String? = nil, density: RowDensity = .regular,
        surface: Surface = .raised, @ViewBuilder rows: () -> Content
    ) {
        self.title = title
        self.footer = footer
        self.density = density
        self.surface = surface
        self.rows = rows()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if let title {
                Text(title).font(.groupHeader).foregroundStyle(Palette.strongSecondary)
            }
            VStack(alignment: .leading, spacing: 0) {
                rows
            }
            .padding(.horizontal, 12)
            .environment(\.rowDensity, density)
            .background(
                surface == .raised ? Color(nsColor: .controlBackgroundColor) : Palette.groupFill,
                in: .rect(cornerRadius: 10)
            )
            .overlay {
                if surface == .raised {
                    RoundedRectangle(cornerRadius: 10).strokeBorder(.separator, lineWidth: 0.5)
                }
            }
            if let footer {
                Text(footer).noteText().fixedSize(horizontal: false, vertical: true)
            }
        }
    }
}

struct FormRow<Input: View>: View {
    @Environment(\.rowDensity) private var density
    let label: String
    var problem: String?
    var hint: String?
    var vertical: Bool
    var labelWidth: CGFloat
    @ViewBuilder let input: Input

    init(
        _ label: LocalizedStringResource, problem: String? = nil, hint: String? = nil, vertical: Bool = false,
        labelWidth: CGFloat = 150, @ViewBuilder input: () -> Input
    ) {
        self.init(
            String(localized: label), problem: problem, hint: hint, vertical: vertical,
            labelWidth: labelWidth, input: input)
    }

    @_disfavoredOverload
    init(
        _ label: String, problem: String? = nil, hint: String? = nil, vertical: Bool = false,
        labelWidth: CGFloat = 150, @ViewBuilder input: () -> Input
    ) {
        self.label = label
        self.problem = problem
        self.hint = hint
        self.vertical = vertical
        self.labelWidth = labelWidth
        self.input = input()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            if vertical {
                Text(label)
                input
            } else {
                HStack(spacing: 12) {
                    Text(label)
                        .frame(width: labelWidth, alignment: .leading)
                    input
                        .frame(maxWidth: .infinity, alignment: .trailing)
                }
            }
            if let problem {
                Text(problem)
                    .errorText()
                    .frame(maxWidth: .infinity, alignment: vertical ? .leading : .trailing)
            } else if let hint, !hint.isEmpty {
                Text(hint)
                    .noteText()
                    .frame(maxWidth: .infinity, alignment: vertical ? .leading : .trailing)
            }
        }
        .padding(.vertical, 6)
        .frame(minHeight: density.minHeight)
    }
}

// MARK: Sheets

/// The frame of a sheet: the title (and a subtitle), the content, and the
/// buttons on the right of the footer with `leading` (progress, a secondary
/// action, a status) on its left.
struct SheetScaffold<Content: View, Leading: View, Buttons: View>: View {
    enum Layout {
        /// Padding 20 around everything, no separators (390 pt by default).
        case plain
        /// A header and a footer of their own, divided from the content,
        /// which pads (or scrolls) itself.
        case sectioned
    }

    let title: String
    var subtitle: String?
    var layout: Layout
    var width: CGFloat?
    @ViewBuilder let content: Content
    @ViewBuilder let leading: Leading
    @ViewBuilder let buttons: Buttons

    init(
        _ title: LocalizedStringResource, subtitle: String? = nil, layout: Layout = .plain,
        width: CGFloat? = 390, @ViewBuilder content: () -> Content,
        @ViewBuilder leading: () -> Leading = { EmptyView() }, @ViewBuilder buttons: () -> Buttons
    ) {
        self.init(
            String(localized: title), subtitle: subtitle, layout: layout, width: width,
            content: content, leading: leading, buttons: buttons)
    }

    @_disfavoredOverload
    init(
        _ title: String, subtitle: String? = nil, layout: Layout = .plain, width: CGFloat? = 390,
        @ViewBuilder content: () -> Content, @ViewBuilder leading: () -> Leading = { EmptyView() },
        @ViewBuilder buttons: () -> Buttons
    ) {
        self.title = title
        self.subtitle = subtitle
        self.layout = layout
        self.width = width
        self.content = content()
        self.leading = leading()
        self.buttons = buttons()
    }

    var body: some View {
        switch layout {
        case .plain:
            VStack(alignment: .leading, spacing: 12) {
                header
                content
                SheetFooter {
                    leading
                } buttons: {
                    buttons
                }
                .padding(.top, 2)
            }
            .padding(20)
            .frame(width: width)
        case .sectioned:
            VStack(spacing: 0) {
                header
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 20)
                    .padding(.vertical, 14)
                Divider()
                content
                Divider()
                SheetFooter {
                    leading
                } buttons: {
                    buttons
                }
                .padding(.horizontal, 20)
                .padding(.vertical, 12)
            }
            .frame(width: width)
        }
    }

    private var header: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(title)
                .font(.sheetTitle)
                .fixedSize(horizontal: false, vertical: true)
            if let subtitle {
                Text(subtitle)
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }
}

extension SheetScaffold where Leading == EmptyView {
    // periphery:ignore - the literal overload of the family (see StatusChip)
    init(
        _ title: LocalizedStringResource, subtitle: String? = nil, layout: Layout = .plain,
        width: CGFloat? = 390, @ViewBuilder content: () -> Content, @ViewBuilder buttons: () -> Buttons
    ) {
        self.init(
            String(localized: title), subtitle: subtitle, layout: layout, width: width,
            content: content, leading: { EmptyView() }, buttons: buttons)
    }

    @_disfavoredOverload
    init(
        _ title: String, subtitle: String? = nil, layout: Layout = .plain, width: CGFloat? = 390,
        @ViewBuilder content: () -> Content, @ViewBuilder buttons: () -> Buttons
    ) {
        self.init(
            title, subtitle: subtitle, layout: layout, width: width, content: content,
            leading: { EmptyView() }, buttons: buttons)
    }
}

/// The footer of a sheet on its own, for a sheet with a header of its own.
/// Large controls: on macOS 26 they are the design's 28 pt capsules.
struct SheetFooter<Leading: View, Buttons: View>: View {
    @ViewBuilder let leading: Leading
    @ViewBuilder let buttons: Buttons

    init(@ViewBuilder leading: () -> Leading = { EmptyView() }, @ViewBuilder buttons: () -> Buttons) {
        self.leading = leading()
        self.buttons = buttons()
    }

    var body: some View {
        HStack(spacing: 8) {
            leading
            Spacer(minLength: 8)
            buttons
        }
        .controlSize(.large)
    }
}

// MARK: Modifiers

extension View {
    func invalid(_ on: Bool) -> some View {
        overlay {
            if on {
                RoundedRectangle(cornerRadius: 7)
                    .strokeBorder(Color.red, lineWidth: 2)
                    .padding(-2)
                    .allowsHitTesting(false)
            }
        }
    }

    func errorText() -> some View {
        font(.callout).foregroundStyle(Palette.dangerText)
    }

    func noteText() -> some View {
        font(.note).foregroundStyle(.secondary)
    }

    /// The status line under a table, in its `safeAreaInset`: 11 pt on the
    /// content's background (not the bar material) under a separator.
    func statusBar() -> some View {
        font(.note)
            .foregroundStyle(Palette.strongSecondary)
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
            .background(.background)
            .overlay(alignment: .top) { Divider() }
    }

    func dangerProminent() -> some View {
        buttonStyle(.borderedProminent).tint(Palette.dangerFill)
    }

    /// `.bordered` with a red foreground would tint the fill red too.
    func dangerSecondary() -> some View {
        buttonStyle(DangerSecondaryButtonStyle())
    }
}

struct DangerSecondaryButtonStyle: ButtonStyle {
    @Environment(\.controlSize) private var size
    @Environment(\.isEnabled) private var enabled

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(size == .small || size == .mini ? .callout.weight(.medium) : .body.weight(.medium))
            .foregroundStyle(enabled ? AnyShapeStyle(Palette.dangerText) : AnyShapeStyle(.tertiary))
            .lineLimit(1)
            .padding(.horizontal, size == .large ? 14 : 10)
            .frame(minHeight: height)
            .background(configuration.isPressed ? Color(nsColor: .systemFill) : Palette.neutralFill, in: Capsule())
            .contentShape(Capsule())
    }

    private var height: CGFloat {
        switch size {
        case .mini, .small: 20
        case .large, .extraLarge: 28
        default: 24
        }
    }
}

// MARK: Formats

enum Formats {
    enum Month {
        /// «18 нояб. 2026», «Nov 18, 2026».
        case abbreviated
        /// «2 ноября 2026», «November 2, 2026».
        case wide
    }

    /// A date (and its time) as the design writes it: the locale's own
    /// pattern without the year marker some locales add (ru «г.»), joined to
    /// the time as the short form joins it («18 нояб. 2026, 18:30»).
    static func date(_ date: Date, month: Month = .abbreviated, time: Bool = true) -> String {
        let f =
            switch (month, time) {
            case (.abbreviated, true): abbreviatedTime
            case (.abbreviated, false): abbreviatedDay
            case (.wide, true): wideTime
            case (.wide, false): wideDay
            }
        return f.string(from: date)
    }

    static func integer(_ n: some BinaryInteger) -> String {
        Int64(n).formatted(.number)
    }

    private static let abbreviatedTime = formatter("yMMMdjmm", wide: false)
    private static let abbreviatedDay = formatter("yMMMd", wide: false)
    private static let wideTime = formatter("yMMMdjmm", wide: true)
    private static let wideDay = formatter("yMMMd", wide: true)

    /// The wide forms widen the month of the short pattern rather than ask for
    /// a long one: the long one joins the time with a word (ru «в»).
    private static func formatter(_ template: String, wide: Bool) -> DateFormatter {
        var pattern = DateFormatter.dateFormat(fromTemplate: template, options: 0, locale: .current) ?? template
        if wide {
            pattern = pattern.replacingOccurrences(of: "MMM", with: "MMMM")
                .replacingOccurrences(of: "LLL", with: "LLLL")
        }
        pattern = pattern.replacingOccurrences(of: #"(y+)\s*'[^']+'\."#, with: "$1", options: .regularExpression)
        let f = DateFormatter()
        f.locale = .current
        f.dateFormat = pattern
        return f
    }
}

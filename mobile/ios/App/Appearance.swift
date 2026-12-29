import SwiftUI

extension Color {
    private static func adaptive(_ light: Int, _ dark: Int) -> Color {
        Color(uiColor: UIColor { traits in
            let rgb = traits.userInterfaceStyle == .dark ? dark : light
            return UIColor(red: CGFloat(rgb >> 16) / 255, green: CGFloat(rgb >> 8 & 255) / 255,
                           blue: CGFloat(rgb & 255) / 255, alpha: 1)
        })
    }
    static let canvas = adaptive(0xfafaf9, 0x1b1c20)
    static let panel = adaptive(0xffffff, 0x24252a)
    static let field = adaptive(0xededef, 0x2a2b31)
    static let muted = adaptive(0x666973, 0xa1a3ad)
    static let hop = adaptive(0x975100, 0xffca73)
    static let amber = adaptive(0xffc566, 0xffca73)
    static let onAmber = adaptive(0x211500, 0x271b0b)
    static let sky = adaptive(0x2c56a1, 0xacc6ff)
    static let iris = adaptive(0x7042aa, 0xc9b6ff)
}

struct PrimaryButtonStyle: ButtonStyle {
    @Environment(\.isEnabled) private var enabled

    func makeBody(configuration: Configuration) -> some View {
        configuration.label.font(.headline)
            .foregroundStyle(enabled ? Color.onAmber : .muted)
            .padding(.horizontal).frame(maxWidth: .infinity, minHeight: 51)
            .background(enabled ? Color.amber : .field, in: RoundedRectangle(cornerRadius: 17))
            .opacity(configuration.isPressed ? 0.7 : 1)
    }
}

struct SecondaryButtonStyle: ButtonStyle {
    @Environment(\.isEnabled) private var enabled

    func makeBody(configuration: Configuration) -> some View {
        let tint: Color = configuration.role == .destructive ? .red : .hop
        configuration.label
            .font(.subheadline.weight(.semibold)).multilineTextAlignment(.center)
            .foregroundStyle(enabled ? tint : .muted)
            .padding(.horizontal, 16).padding(.vertical, 7).frame(minHeight: 44)
            .background(tint.opacity(configuration.isPressed ? 0.2 : 0.1), in: Capsule())
            .contentShape(Capsule())
    }
}

struct SheetButton: View {
    let title: LocalizedStringKey
    let icon: String
    let action: () -> Void

    init(_ title: LocalizedStringKey, icon: String, action: @escaping () -> Void) {
        self.title = title
        self.icon = icon
        self.action = action
    }

    var body: some View {
        Button(action: action) { Label(title, systemImage: icon) }.labelStyle(.iconOnly)
    }
}

enum MainTab: Int, CaseIterable {
    case messages, devices, settings

    var label: LocalizedStringKey {
        switch self {
        case .messages: return "Messages"
        case .devices: return "Devices"
        case .settings: return "Settings"
        }
    }

    var icon: String {
        switch self {
        case .messages: return "ellipsis.bubble"
        case .devices: return "macbook.and.iphone"
        case .settings: return "gearshape"
        }
    }
}

struct HomeTabs<Content: View>: View {
    @Binding var selection: MainTab
    @ViewBuilder var content: (MainTab) -> Content
    @Environment(\.horizontalSizeClass) private var pageSize

    var body: some View {
        if #available(iOS 26, *) {
            TabView(selection: $selection) {
                ForEach(MainTab.allCases, id: \.self) { tab in
                    Tab(value: tab) {
                        content(tab).environment(\.horizontalSizeClass, pageSize)
                    } label: {
                        Label(tab.label, systemImage: tab.icon)
                    }
                    .accessibilityIdentifier("tab.\(tab)")
                }
            }
            .tabViewStyle(.tabBarOnly)
            // Keep the native bar at the bottom on iPad without compacting the pages.
            .environment(\.horizontalSizeClass, .compact)
        } else {
            content(selection).safeAreaInset(edge: .bottom) { LegacyTabs(selection: $selection) }
        }
    }
}

private struct LegacyTabs: View {
    @Binding var selection: MainTab
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var opaque
    @Environment(\.layoutDirection) private var direction
    @GestureState private var slide: CGFloat?
    @ScaledMetric(relativeTo: .caption) private var height = 57.0

    var body: some View {
        GeometryReader { geometry in
            let width = geometry.size.width / CGFloat(MainTab.allCases.count)
            let position = slide ?? CGFloat(selection.rawValue)
            HStack(spacing: 0) {
                ForEach(MainTab.allCases, id: \.self) { tab in
                    Button { selection = tab } label: {
                        VStack(spacing: 4) {
                            Image(systemName: tab.icon).font(.system(size: 21, weight: .medium))
                            Text(tab.label).font(.caption2.weight(.semibold)).lineLimit(1)
                        }
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .foregroundStyle(tab.rawValue == Int(position.rounded()) ? Color.hop : .primary)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityAddTraits(selection == tab ? .isSelected : [])
                    .accessibilityIdentifier("tab.\(tab)")
                }
            }
            .background(alignment: .leading) {
                Capsule().fill(Color.primary.opacity(opaque ? 0.16 : 0.10))
                    .frame(width: width)
                    .offset(x: position * width * (direction == .rightToLeft ? -1 : 1))
                    .animation(reduceMotion || slide != nil ? nil : .spring(response: 0.3, dampingFraction: 0.78), value: position)
            }
            .simultaneousGesture(DragGesture(minimumDistance: 6)
                .updating($slide) { value, state, _ in
                    let fraction = index(value.location.x, width)
                    state = reduceMotion ? fraction.rounded() : fraction
                }
                .onEnded { value in
                    guard geometry.frame(in: .local).insetBy(dx: -24, dy: -24).contains(value.location) else { return }
                    selection = MainTab(rawValue: Int(index(value.location.x, width).rounded())) ?? selection
                })
        }
        .frame(height: min(height, 88)).padding(5)
        .modifier(BarGlass(opaque: opaque))
        .shadow(color: .black.opacity(0.12), radius: 12, y: 5)
        .frame(maxWidth: 420).padding(.horizontal, 18).padding(.bottom, 5)
    }

    private func index(_ x: CGFloat, _ width: CGFloat) -> CGFloat {
        let end = CGFloat(MainTab.allCases.count - 1)
        let position = min(end, max(0, x / max(width, 1) - 0.5))
        return direction == .rightToLeft ? end - position : position
    }
}

private struct BarGlass: ViewModifier {
    let opaque: Bool

    @ViewBuilder func body(content: Content) -> some View {
        if opaque {
            content.background(Color.panel, in: Capsule())
        } else {
            content.background(.regularMaterial, in: Capsule())
                .overlay(Capsule().stroke(Color.primary.opacity(0.13), lineWidth: 0.5))
        }
    }
}

struct PageHeader<Actions: View>: View {
    let title: LocalizedStringKey
    @ViewBuilder var actions: () -> Actions

    var body: some View {
        HStack {
            Text(title).font(.largeTitle.weight(.bold)).accessibilityAddTraits(.isHeader)
            Spacer()
            actions()
        }.padding(.top, 12).padding(.bottom, 6)
    }
}

struct PlusIcon: View {
    let label: LocalizedStringKey

    var body: some View {
        Image(systemName: "plus").font(.title2).foregroundStyle(Color.hop)
            .frame(width: 44, height: 44).background(Color.field, in: Circle())
            .accessibilityLabel(Text(label))
    }
}

struct PaddedPage<Content: View>: View {
    @ViewBuilder var content: () -> Content

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 16) { content() }
                .padding(.horizontal, 20).padding(.bottom, 24).frame(maxWidth: 760)
                .frame(maxWidth: .infinity)
        }.scrollDismissesKeyboard(.interactively).background(Color.canvas.ignoresSafeArea())
    }
}

struct Panel<Content: View>: View {
    var title: LocalizedStringKey?
    @ViewBuilder var content: () -> Content

    var body: some View {
        VStack(alignment: .leading, spacing: 9) {
            if let title {
                Text(title).font(.footnote.weight(.medium)).foregroundStyle(Color.muted)
                    .padding(.top, 8).accessibilityAddTraits(.isHeader)
            }
            VStack(alignment: .leading, spacing: 0) { content() }
                .padding(.horizontal, 16).frame(maxWidth: .infinity, alignment: .leading)
                .background(Color.panel, in: RoundedRectangle(cornerRadius: 22))
        }
    }
}

struct PanelLabelStyle: LabelStyle {
    static let standardWidth: CGFloat = 28
    private static let avatarWidth: CGFloat = 40
    static let device = PanelLabelStyle(iconWidth: avatarWidth)

    let iconWidth: CGFloat
    let spacing: CGFloat = 12
    var textInset: CGFloat { iconWidth + spacing }

    init(iconWidth: CGFloat) {
        self.iconWidth = min(iconWidth, Self.avatarWidth)
    }

    func makeBody(configuration: Configuration) -> some View {
        HStack(spacing: spacing) {
            // Keep symbols within the device avatar column, even at accessibility sizes.
            configuration.icon.dynamicTypeSize(...DynamicTypeSize.xxxLarge).frame(width: iconWidth)
            configuration.title.multilineTextAlignment(.leading)
                .alignmentGuide(.listRowSeparatorLeading) { $0[.leading] }
        }
    }
}

extension View {
    func panelRow() -> some View {
        padding(.vertical, 10).frame(minHeight: 58).contentShape(Rectangle())
    }
}

struct PanelActionLabel: View {
    let title: LocalizedStringKey
    let icon: String
    var external = false

    var body: some View {
        HStack(spacing: 8) {
            Label(title, systemImage: icon)
            Spacer(minLength: 0)
            MoreIndicator(external: external)
        }.panelRow()
    }
}

struct MoreIndicator: View {
    var external = false

    var body: some View {
        Image(systemName: external ? "arrow.up.forward" : "chevron.forward").font(.caption.bold())
            .foregroundStyle(.secondary).accessibilityHidden(true)
    }
}

extension View {
    @MainActor func operationAlert(_ model: SampleModel) -> some View {
        alert("KiteHop", isPresented: Binding(get: { model.actionError != nil }, set: {
            if !$0 { model.actionError = nil }
        })) {
            Button("OK", role: .cancel) {}
        } message: {
            if let problem = model.actionError { Text(problem) }
        }
    }
}

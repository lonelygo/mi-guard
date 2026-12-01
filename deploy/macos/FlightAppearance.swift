import AppKit
import SwiftUI

enum FlightAppearanceChoice: String, CaseIterable, Identifiable {
    case automatic
    case dracula
    case native

    static let preferenceKey = "dashboard.appearance"
    var id: String { rawValue }

    var title: String {
        switch self {
        case .automatic: return "跟随系统"
        case .dracula: return "Dracula"
        case .native: return "原生"
        }
    }

    var detail: String {
        switch self {
        case .automatic: return "浅色时使用 macOS 原生外观，深色时使用 Dracula。"
        case .dracula: return "始终使用 Dracula 深色外观。"
        case .native: return "始终跟随 macOS 原生浅色或深色外观。"
        }
    }

    static func stored(in preferences: UserDefaults) -> FlightAppearanceChoice {
        preferences.string(forKey: preferenceKey).flatMap(Self.init(rawValue:)) ?? .automatic
    }

    func usesDracula(colorScheme: ColorScheme) -> Bool {
        switch self {
        case .automatic: return colorScheme == .dark
        case .dracula: return true
        case .native: return false
        }
    }

    var windowAppearance: NSAppearance? {
        self == .dracula ? NSAppearance(named: .darkAqua) : nil
    }
}

private struct FlightUsesDraculaKey: EnvironmentKey {
    static let defaultValue = false
}

extension EnvironmentValues {
    var flightUsesDracula: Bool {
        get { self[FlightUsesDraculaKey.self] }
        set { self[FlightUsesDraculaKey.self] = newValue }
    }
}

private struct FlightSecondaryTextModifier: ViewModifier {
    @Environment(\.flightUsesDracula) private var usesDracula

    func body(content: Content) -> some View {
        content.foregroundColor(usesDracula ? FlightAppearancePalette.secondaryText : .secondary)
    }
}

extension View {
    func flightSecondaryText() -> some View { modifier(FlightSecondaryTextModifier()) }
}

enum FlightAppearancePalette {
    // Official Dracula palette: https://draculatheme.com/contribute
    static let windowBackground = NSColor(srgbRed: 40 / 255, green: 42 / 255, blue: 54 / 255, alpha: 1)
    static let background = Color(nsColor: windowBackground)
    static let surface = Color(hex: 0x44475A)
    static let foreground = Color(hex: 0xF8F8F2)
    static let comment = Color(hex: 0x6272A4)
    // The official comment blue is reserved for decoration; this lighter neutral
    // provides sufficient contrast for small secondary text on the dark surface.
    static let secondaryText = Color(hex: 0xC5C8D8)
    static let orange = Color(hex: 0xFFB86C)
    static let green = Color(hex: 0x50FA7B)
    static let cyan = Color(hex: 0x8BE9FD)
    static let purple = Color(hex: 0xBD93F9)
}

extension Color {
    fileprivate init(hex: UInt32) {
        self.init(red: Double((hex >> 16) & 0xff) / 255,
                  green: Double((hex >> 8) & 0xff) / 255,
                  blue: Double(hex & 0xff) / 255)
    }
}

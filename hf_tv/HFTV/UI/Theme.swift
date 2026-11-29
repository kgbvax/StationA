// The `dc` scheme of hf_console (`lib/ui/theme.dart`), the only scheme of
// hf_tv. Sizes are the hf_console sizes times [k], for reading from the
// sofa on a 1920×1080 point screen.
import SwiftUI

enum Theme {
    /// The scale from hf_console dp to tvOS points.
    static let k: CGFloat = 2

    static let page = Color(hex: 0x0A0C10)
    static let pane = Color(hex: 0x0F1218)
    static let card = Color(hex: 0x151923)
    static let cardLine = Color(hex: 0x2A3142)
    static let cardLineHi = Color(hex: 0x3D4558)
    static let txt = Color(hex: 0xDEE3EC)
    static let txtMute = Color(hex: 0x8C97AB)
    static let txtFaint = Color(hex: 0x5B6579)
    static let accent = Color(hex: 0x5FB2C9)
    static let accentDim = Color(hex: 0x5FB2C9, alpha: 0x1E / 255.0)
    static let green = Color(hex: 0x5CCB8A)
    static let amber = Color(hex: 0xD7B04A)
    static let red = Color(hex: 0xD9685C)
    static let orange = Color(hex: 0xD99A5F)
    static let activeButtonText = Color.black

    static func color(_ t: Tone) -> Color {
        switch t {
        case .txt: txt
        case .mute: txtMute
        case .faint: txtFaint
        case .accent: accent
        case .green: green
        case .amber: amber
        case .red: red
        case .orange: orange
        }
    }

    static func bandColor(_ band: String) -> Color {
        let hex: UInt32 = switch band {
        case "160m": 0x8B0000
        case "80m": 0x800080
        case "60m": 0x4B0082
        case "40m": 0x0000FF
        case "30m": 0x03B1B1
        case "20m": 0x008000
        case "17m": 0x808000
        case "15m": 0xFFA500
        case "12m": 0x00FFFF
        case "10m": 0xFF0000
        case "6m": 0xFF00FF
        case "4m": 0xFF1493
        case "2m": 0x008080
        case "70cm": 0xFFFFFF
        default: 0x555555
        }
        return Color(hex: hex)
    }

    // --- Fonts: as hf_console, each at size + 1, times k -------------------------

    enum Weight { case extraLight, regular, medium, semibold, bold }

    /// The PostScript name of the bundled font file. A name that no file
    /// has makes SwiftUI fall back to the system font without a warning.
    /// The IBM Plex files use short names (`IBMPlexMono`, `-ExtLt`, `-Medm`,
    /// `-SmBld`). Only IBM Plex Mono has the extra light file.
    private static func name(_ family: String, _ w: Weight) -> String {
        if family.hasPrefix("IBMPlex") {
            return switch w {
            case .extraLight: "\(family)-ExtLt"
            case .regular: family
            case .medium: "\(family)-Medm"
            case .semibold: "\(family)-SmBld"
            case .bold: "\(family)-Bold"
            }
        }
        return switch w {
        case .extraLight: "\(family)-ExtraLight"
        case .regular: "\(family)-Regular"
        case .medium: "\(family)-Medium"
        case .semibold: "\(family)-SemiBold"
        case .bold: "\(family)-Bold"
        }
    }

    static func mono(_ size: CGFloat, _ w: Weight = .regular) -> Font {
        .custom(name("IBMPlexMono", w), fixedSize: (size + 1) * k)
    }

    static func body(_ size: CGFloat, _ w: Weight = .regular) -> Font {
        .custom(name("IBMPlexSans", w), fixedSize: (size + 1) * k)
    }

    static func display(_ size: CGFloat, _ w: Weight = .regular) -> Font {
        .custom(name("SairaCondensed", w), fixedSize: (size + 1) * k)
    }
}

extension Color {
    init(hex: UInt32, alpha: Double = 1) {
        self.init(.sRGB,
                  red: Double((hex >> 16) & 0xFF) / 255,
                  green: Double((hex >> 8) & 0xFF) / 255,
                  blue: Double(hex & 0xFF) / 255,
                  opacity: alpha)
    }
}

/// `blend(c, a)` of hf_console: the color at alpha a.
func blend(_ c: Color, _ a: Double) -> Color { c.opacity(a) }

import SwiftUI

extension Color {
    private static func adaptive(_ light: Int, _ dark: Int) -> Color {
        Color(uiColor: UIColor { traits in
            let rgb = traits.userInterfaceStyle == .dark ? dark : light
            return UIColor(red: CGFloat(rgb >> 16) / 255, green: CGFloat(rgb >> 8 & 255) / 255,
                           blue: CGFloat(rgb & 255) / 255, alpha: 1)
        })
    }

    static let canvas = Color("KiteCanvas")
    static let panel = adaptive(0xffffff, 0x242424)
    static let field = adaptive(0xededed, 0x2d2d2d)
    static let muted = adaptive(0x626262, 0xadadad)
    static let controlInk = adaptive(0x202020, 0xf4f4f4)
    static let onControl = adaptive(0xffffff, 0x191919)
    // Keep the white system switch thumb distinct from its active track.
    static let switchOn = adaptive(0x2f66ee, 0x4277ec)
    static let outgoingBubble = adaptive(0x292929, 0x464646)
    static let hop = adaptive(0x2f66ee, 0x6fa0ff)
}

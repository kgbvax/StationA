// The card frame of the 75AUTO page (`auto_card.dart`): a title strip on
// the pane color over the card body, square corners.
import SwiftUI

struct AutoCard<Trailing: View, Content: View>: View {
    let title: String
    @ViewBuilder var trailing: () -> Trailing
    @ViewBuilder var content: () -> Content

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8 * Theme.k) {
                Text(verbatim: title.uppercased())
                    .font(Theme.display(11))
                    .tracking(0.08 * 12 * Theme.k)
                    .foregroundStyle(Theme.txtMute)
                    .lineLimit(1)
                Spacer(minLength: 0)
                trailing()
            }
            .padding(.horizontal, 8 * Theme.k)
            .frame(height: 22 * Theme.k)
            .background(Theme.pane, ignoresSafeAreaEdges: [])
            .overlay(alignment: .bottom) { Rectangle().fill(Theme.cardLine).frame(height: 1) }
            content()
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        }
        .background(Theme.card, ignoresSafeAreaEdges: [])
        .overlay(Rectangle().strokeBorder(Theme.cardLine, lineWidth: 1))
        .clipped()
    }
}

extension AutoCard where Trailing == EmptyView {
    init(title: String, @ViewBuilder content: @escaping () -> Content) {
        self.title = title
        self.trailing = { EmptyView() }
        self.content = content
    }
}

/// A small outlined tag, for example TGT or NEW.
struct Tag: View {
    let text: String
    let color: Color

    var body: some View {
        Text(verbatim: text)
            .font(Theme.display(10))
            .foregroundStyle(color)
            .padding(.horizontal, 3 * Theme.k)
            .overlay(RoundedRectangle(cornerRadius: 3 * Theme.k).strokeBorder(color, lineWidth: 1))
    }
}

/// The empty text of a list.
struct EmptyLine: View {
    let text: String

    var body: some View {
        Text(verbatim: text)
            .font(Theme.mono(12))
            .foregroundStyle(Theme.txtFaint)
            .padding(8 * Theme.k)
    }
}

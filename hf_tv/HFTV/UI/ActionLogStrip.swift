// The bottom strip of the 75AUTO page: the action log newest first
// (`action_log_strip.dart`), or the error line with the input faults
// (`auto_page.dart`, `input_faults.dart`).
import SwiftUI

struct ActionLogStrip: View {
    let store: AutoOpStore

    var body: some View {
        let entries = actionLogEntries(store.view)
        HStack(spacing: 18 * Theme.k) {
            if entries.isEmpty {
                Text(verbatim: "no actions yet").foregroundStyle(Theme.txtFaint)
            } else {
                ForEach(Array(entries.enumerated()), id: \.offset) { _, e in
                    Text(verbatim: e.text).foregroundStyle(Theme.color(e.tone)).fixedSize()
                }
            }
            Spacer(minLength: 0)
        }
        .font(Theme.mono(12))
        .lineLimit(1)
        .padding(.horizontal, 10 * Theme.k)
        // The lines are wider than the screen when the log is long. The
        // strip keeps its width and cuts off the oldest lines on the right.
        .frame(minWidth: 0, maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
        .background(Theme.card, ignoresSafeAreaEdges: [])
        .overlay(Rectangle().strokeBorder(Theme.cardLine, lineWidth: 1))
        .clipped()
    }
}

struct ErrorLine: View {
    let text: String

    var body: some View {
        Text(verbatim: text)
            .font(Theme.mono(12, .semibold))
            .foregroundStyle(Theme.red)
            .lineLimit(2)
            .padding(.horizontal, 10 * Theme.k)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 4 * Theme.k).fill(blend(Theme.red, 0.12)))
            .overlay(RoundedRectangle(cornerRadius: 4 * Theme.k).strokeBorder(blend(Theme.red, 0.7), lineWidth: 1))
    }
}

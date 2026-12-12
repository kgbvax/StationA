// The widget extension of hf_console. It holds only the 75AUTO Live
// Activity; the app has no home screen widgets.

import SwiftUI
import WidgetKit

@main
struct LiveActivityBundle: WidgetBundle {
  var body: some Widget {
    AutoOpLiveActivity()
  }
}

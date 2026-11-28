// The path map of the TV page, in place of the RX frequency list of
// hf_console: the great circle (short path) from the own position to the
// DX station on an Apple Maps map, with the bearing and the distance in the
// title. 75auto publishes both ends in `station.path`. The map only shows,
// so it takes no focus and no input.
import MapKit
import SwiftUI

struct PathMap: View {
    let store: AutoOpStore

    var body: some View {
        let st = store.view?.station
        AutoCard(title: pathTitle(st)) {
            if let p = st?.path {
                PathMapBody(path: p, call: st?.dxCall ?? "")
                    // A new path frames the map again.
                    .id(p)
            } else {
                EmptyLine(text: store.view == nil ? "no data" : st?.dxCall == nil ? "no DX call" : "no position")
            }
        }
    }
}

private struct PathMapBody: View {
    let path: AutoOpPath
    let call: String
    @State private var position: MapCameraPosition = .automatic

    var body: some View {
        let de = CLLocationCoordinate2D(latitude: path.deLat, longitude: path.deLon)
        let dx = CLLocationCoordinate2D(latitude: path.dxLat, longitude: path.dxLon)
        Map(position: $position, interactionModes: []) {
            MapPolyline(coordinates: [de, dx], contourStyle: .geodesic)
                .stroke(Theme.accent, style: StrokeStyle(lineWidth: 2 * Theme.k, lineCap: .round))
            Annotation(coordinate: de) {
                Circle().fill(Theme.txt).frame(width: 7 * Theme.k, height: 7 * Theme.k)
            } label: {
                EmptyView()
            }
            Annotation(coordinate: dx) {
                Circle().fill(Theme.accent).frame(width: 9 * Theme.k, height: 9 * Theme.k)
                    .overlay(Circle().strokeBorder(Theme.page, lineWidth: 1.5 * Theme.k))
            } label: {
                Text(verbatim: call).font(Theme.display(13, .semibold)).foregroundStyle(Theme.accent)
            }
        }
        .mapStyle(.standard(elevation: .flat, emphasis: .muted, pointsOfInterest: .excludingAll, showsTraffic: false))
        .environment(\.colorScheme, .dark)
        .focusable(false)
        .allowsHitTesting(false)
    }
}

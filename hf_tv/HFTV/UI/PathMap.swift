// The path map of the TV page, in place of the RX frequency list of
// hf_console: the great circle (short path) from the own position to the
// DX station on an Apple Maps map, with the bearing and the distance in the
// title. 75auto publishes both ends in `station.path`. The map only shows,
// so it takes no focus and no input.
//
// While the radio is on a band of the HF beam (6 m to 20 m), the map also
// draws the radiation cone of the beam from the own position, with the
// logic of the hf_console compass (`beamCones`): the rotator azimuth and the
// direction of the antenna control. The cones are light, so the path stays
// the main line.
import MapKit
import SwiftUI

struct PathMap: View {
    let store: AutoOpStore

    var body: some View {
        let st = store.view?.station
        AutoCard(title: pathTitle(st)) {
            if let p = st?.path {
                let cones = beamCones(az: store.rotatorAz, direction: store.antDirection, band: st?.band,
                                      rotatorOnline: store.rotatorStatus == "online" && store.linkUp,
                                      antenna: store.antSelected)
                PathMapBody(path: p, call: st?.dxCall ?? "", cones: cones)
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
    let cones: [BeamCone]
    @State private var position: MapCameraPosition

    init(path: AutoOpPath, call: String, cones: [BeamCone]) {
        self.path = path
        self.call = call
        self.cones = cones
        // The camera frames the great circle only, never the cones: a cone
        // reaches far past the DX and must not move the map.
        var ends = [CLLocationCoordinate2D(latitude: path.deLat, longitude: path.deLon),
                    CLLocationCoordinate2D(latitude: path.dxLat, longitude: path.dxLon)]
        let arc = MKGeodesicPolyline(coordinates: &ends, count: 2).boundingMapRect
        let pad = max(arc.width, arc.height) * 0.15 + 200_000
        _position = State(initialValue: .rect(arc.insetBy(dx: -pad, dy: -pad)))
    }

    var body: some View {
        let de = CLLocationCoordinate2D(latitude: path.deLat, longitude: path.deLon)
        let dx = CLLocationCoordinate2D(latitude: path.dxLat, longitude: path.dxLon)
        // The cones reach as far as the DX, at least 1000 km, so they fit
        // the frame of the path.
        let km = max(geoDistanceKm(path.deLat, path.deLon, path.dxLat, path.dxLon), 1000)
        Map(position: $position, interactionModes: []) {
            ForEach(Array(cones.enumerated()), id: \.offset) { _, cone in
                let c = cone.reverse ? Theme.amber : Theme.accent
                MapPolygon(coordinates: conePolygon(lat: path.deLat, lon: path.deLon, cone: cone, km: km)
                    .map { CLLocationCoordinate2D(latitude: $0.lat, longitude: $0.lon) })
                    .foregroundStyle(c.opacity(0.12))
                    .stroke(c.opacity(0.35), lineWidth: 1 * Theme.k)
            }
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

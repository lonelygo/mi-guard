import SwiftUI

struct FlightTargetHeat {
    struct Region: Identifiable {
        let id: String
        let bytes: Int64
        let intensity: Double

        var name: String { Locale.autoupdatingCurrent.localizedString(forRegionCode: id) ?? id }
    }

    let regions: [Region]
    let unknownBytes: Int64

    init(routes: [FlightRoute]) {
        var totals: [String: Int64] = [:]
        var unknown: Int64 = 0
        for route in routes {
            guard let code = route.target.map({ ($0.countryCode ?? $0.id).uppercased() }),
                  FlightOrigins.anchors[code] != nil else {
                unknown = FlightMapData.addBytes(unknown, route.bytes)
                continue
            }
            totals[code] = FlightMapData.addBytes(totals[code, default: 0], route.bytes)
        }
        let peak = Double(max(1, totals.values.max() ?? 0))
        regions = totals.map { code, bytes in
            Region(id: code, bytes: bytes, intensity: sqrt(Double(bytes) / peak))
        }.sorted { $0.bytes == $1.bytes ? $0.id < $1.id : $0.bytes > $1.bytes }
        unknownBytes = unknown
    }
}

enum FlightCountryShapes {
    // Unit-square paths are shared by every viewport and every time range.
    static let paths: [String: CGPath] = {
        var rings: [String: [[FlightCoordinate]]] = [:]
        for row in FlightCountryRings.encoded.split(separator: "\n") {
            let values = row.split(separator: " ", maxSplits: 1)
            guard values.count == 2 else { continue }
            rings[String(values[0]), default: []].append(FlightNaturalEarth.ring(values[1]))
        }
        return rings.mapValues(FlightProjection.regionFill)
    }()

    static func draw(_ heat: FlightTargetHeat, in rect: CGRect, scale: CGFloat, dark: Bool, context: GraphicsContext) {
        let tint = dark ? FlightMapStyle.teal : Color(red: 0.0, green: 0.40, blue: 0.43)
        var unit = context
        unit.translateBy(x: rect.minX, y: rect.minY)
        unit.scaleBy(x: rect.width, y: rect.height)
        for region in heat.regions where region.bytes > 0 {
            let fill = GraphicsContext.Shading.color(tint.opacity(0.12 + 0.67 * region.intensity))
            if let path = paths[region.id] {
                unit.fill(Path(path), with: fill, style: FillStyle(eoFill: true))
            } else if let coord = FlightOrigins.coordinate(for: region.id),
                      let center = FlightProjection.point(for: coord, in: rect.size) {
                let radius = 4 / scale
                let dot = CGRect(x: rect.minX + center.x - radius, y: rect.minY + center.y - radius,
                                 width: 2 * radius, height: 2 * radius)
                context.fill(Path(ellipseIn: dot), with: fill)
            }
        }
    }
}

struct FlightHeatLegend: View {
    let heat: FlightTargetHeat
    @State private var expanded = false

    var body: some View {
        Button { expanded.toggle() } label: {
            HStack(spacing: 6) {
                Text("目标地区流量")
                Capsule().fill(LinearGradient(colors: [FlightMapStyle.teal.opacity(0.16), FlightMapStyle.teal],
                                              startPoint: .leading, endPoint: .trailing))
                    .frame(width: 38, height: 6)
                Image(systemName: "chevron.down")
            }
            .font(.caption.weight(.medium)).padding(.horizontal, 8).padding(.vertical, 5).flightGlass(8)
        }
        .buttonStyle(.plain).accessibilityLabel("查看目标地区观测流量")
        .popover(isPresented: $expanded) {
            VStack(alignment: .leading, spacing: 9) {
                Text("目标地区观测流量").font(.headline)
                ScrollView {
                    VStack(spacing: 8) {
                        ForEach(heat.regions) { region in
                            HStack {
                                Text(region.name)
                                Spacer()
                                Text(FlightMapFormat.bytes(region.bytes)).monospacedDigit()
                            }
                        }
                        Divider()
                        HStack {
                            Text("目标地区未知")
                            Spacer()
                            Text(FlightMapFormat.bytes(heat.unknownBytes)).monospacedDigit()
                        }
                    }.font(.callout)
                }
            }.padding(14).frame(width: 255, height: min(320, CGFloat(heat.regions.count) * 25 + 90))
        }
    }
}

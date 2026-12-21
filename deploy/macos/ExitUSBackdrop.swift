import SwiftUI

/// The focused map projects paths into the visible canvas, avoiding a bitmap
/// the size of the entire zoomed world. Everything uses FlightProjection.
struct ExitUSBackdrop: View {
    let layout: ExitRegionLayout
    let selected: ExitUSCity?
    @Environment(\.flightUsesDracula) private var dracula
    @Environment(\.colorScheme) private var scheme
    @Environment(\.colorSchemeContrast) private var contrast

    private struct Shape {
        let code: String
        let path: CGPath
        let label: CGPoint
    }

    private static let shapes: [Shape] = ExitUSState.all.keys.sorted().compactMap { code in
        guard let state = ExitUSState.all[code], state.center.count == 2,
              let anchor = FlightProjection.point(for: .init(latitude: state.center[1], longitude: state.center[0]),
                                                  in: CGSize(width: 1, height: 0.5)) else { return nil }
        let rings = state.rings.map { ring in
            ring.compactMap { pair -> FlightCoordinate? in
                guard pair.count == 2 else { return nil }
                return FlightCoordinate(latitude: pair[1], longitude: pair[0])
            }
        }
        return Shape(code: code, path: FlightProjection.regionFill(rings), label: anchor)
    }

    var body: some View {
        let land = dracula ? FlightAppearancePalette.surface :
            scheme == .dark ? Color(red: 0.145, green: 0.204, blue: 0.249) : Color(red: 0.83, green: 0.88, blue: 0.91)
        let border = Color.primary.opacity(contrast == .increased ? 0.43 : 0.18)
        let text = Color.primary.opacity(contrast == .increased ? 0.66 : 0.39)
        let accent = DashboardStyle.accent
        Canvas { context, size in
            let rect = layout.world
            let bounds = CGRect(origin: .zero, size: size)
            let unit = CGAffineTransform(a: rect.width, b: 0, c: 0, d: rect.height, tx: rect.minX, ty: rect.minY)
            var reserved = layout.markers.compactMap(\.labelRect)
            for marker in layout.markers {
                reserved.append(CGRect(x: marker.point.x - 14, y: marker.point.y - 14, width: 28, height: 28))
            }
            let states = Set(layout.markers.compactMap { $0.region.city?.state })
            for shape in Self.shapes {
                guard shape.path.boundingBoxOfPath.applying(unit).intersects(bounds) else { continue }
                let state = Path(shape.path).applying(unit)
                context.fill(state, with: .color(land))
                if states.contains(shape.code) {
                    context.fill(state, with: .color(accent.opacity(shape.code == selected?.state ? 0.22 : 0.09)))
                }
                context.stroke(state, with: .color(border), lineWidth: 0.65)
                let p = CGPoint(x: rect.minX + shape.label.x * rect.width, y: rect.minY + shape.label.y * rect.width)
                let box = CGRect(x: p.x - 16, y: p.y - 11, width: 32, height: 22)
                if bounds.contains(box) && !reserved.contains(where: { $0.intersects(box) }) {
                    context.draw(Text(shape.code).font(.caption.weight(.semibold)).foregroundColor(text), at: p)
                    reserved.append(box)
                }
            }
        }
    }
}

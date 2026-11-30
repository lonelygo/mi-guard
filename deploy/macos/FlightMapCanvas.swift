import SwiftUI

private final class FlightSceneCache: ObservableObject {
    private var input: FlightMapScene.Input?
    private var last: FlightMapScene?

    func scene(_ next: FlightMapScene.Input) -> FlightMapScene {
        if input == next, let last { return last }
        let scene = FlightMapScene(next, at: ProcessInfo.processInfo.systemUptime, previous: last)
        input = next
        last = scene
        return scene
    }
}

struct FlightMapCanvas: View {
    let routes: [FlightRoute]
    let origin: FlightPlace?
    let showTargets: Bool
    let animated: Bool
    let interval: Double?
    let selectedRouteID: String?
    let focusedRouteID: String?
    let topReserved: CGFloat
    let bottomReserved: CGFloat
    let emptyState: FlightMapEmptyState?
    let hover: (String?, CGPoint?) -> Void
    let select: (String) -> Void

    @StateObject private var cache = FlightSceneCache()
    @Environment(\.colorScheme) private var scheme
    @Environment(\.colorSchemeContrast) private var contrast
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.controlActiveState) private var windowActivity

    var body: some View {
        GeometryReader { geometry in
            let scene = cache.scene(.init(routes: routes, origin: origin, showTargets: showTargets, live: animated,
                                          interval: interval, size: geometry.size, top: topReserved, bottom: bottomReserved))
            ZStack {
                Canvas { context, size in
                    drawMap(scene, context: &context, size: size)
                }
                if scene.hasMovingTraffic && !reduceMotion && windowActivity != .inactive {
                    TimelineView(.animation(minimumInterval: 1.0 / 30.0)) { _ in
                        Canvas { context, _ in
                            context.clip(to: Path(scene.rect))
                            let now = ProcessInfo.processInfo.systemUptime
                            for route in scene.drawings where route.weight > 0 && (focusedRouteID == nil || route.id == focusedRouteID) {
                                for (i, leg) in route.legs.enumerated() {
                                    let tint = color(leg.kind)
                                    let offset = Double(i) * 0.19
                                    for curve in leg.curves {
                                        if route.upload.speed > 0 {
                                            let t = (route.upload.position(at: now) + offset).truncatingRemainder(dividingBy: 1)
                                            pulse(t, curve, route.width, tint, context: &context)
                                        }
                                        if route.download.speed > 0 {
                                            let t = (route.download.position(at: now) + offset).truncatingRemainder(dividingBy: 1)
                                            pulse(1 - t, curve, route.width, tint, context: &context)
                                        }
                                    }
                                }
                            }
                        }
                    }
                    .allowsHitTesting(false)
                }
                FlightMapInteraction(scene: scene, preferred: focusedRouteID ?? selectedRouteID, hover: hover, select: select)
                if let emptyState {
                    VStack(spacing: 7) {
                        Image(systemName: emptyState.symbol).font(.title2).foregroundColor(FlightMapStyle.cyan)
                        Text(emptyState.title).font(.headline)
                        Text(emptyState.detail).font(.callout).foregroundColor(.secondary)
                            .multilineTextAlignment(.center).fixedSize(horizontal: false, vertical: true)
                    }
                    .padding(15).frame(maxWidth: 480)
                    .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 12))
                    .padding(.horizontal, 22).padding(.top, topReserved).padding(.bottom, bottomReserved)
                    .allowsHitTesting(false).accessibilityElement(children: .combine)
                }
            }
        }
        .accessibilityElement(children: .contain).accessibilityLabel("网络线路地图")
    }

    private func drawMap(_ scene: FlightMapScene, context: inout GraphicsContext, size: CGSize) {
        let dark = scheme == .dark
        let ocean = dark ? [Color(red: 0.065, green: 0.109, blue: 0.153), Color(red: 0.025, green: 0.049, blue: 0.083)]
                         : [Color(red: 0.91, green: 0.95, blue: 0.97), Color(red: 0.83, green: 0.90, blue: 0.93)]
        context.fill(Path(CGRect(origin: .zero, size: size)), with: .linearGradient(Gradient(colors: ocean), startPoint: .zero, endPoint: CGPoint(x: size.width, y: size.height)))
        let rect = scene.rect
        context.clip(to: Path(rect))
        var grid = Path()
        for i in 1..<12 {
            let x = rect.minX + rect.width * CGFloat(i) / 12
            grid.move(to: CGPoint(x: x, y: rect.minY)); grid.addLine(to: CGPoint(x: x, y: rect.maxY))
        }
        for i in 1..<6 {
            let y = rect.minY + rect.height * CGFloat(i) / 6
            grid.move(to: CGPoint(x: rect.minX, y: y)); grid.addLine(to: CGPoint(x: rect.maxX, y: y))
        }
        context.stroke(grid, with: .color((dark ? Color.white : .black).opacity(0.055)), style: StrokeStyle(lineWidth: 0.5, dash: [2, 5]))
        let land = dark ? Color(red: 0.145, green: 0.204, blue: 0.249) : Color(red: 0.74, green: 0.82, blue: 0.83)
        context.fill(Path(scene.land), with: .color(land))
        context.stroke(Path(scene.boundaries), with: .color((dark ? Color.white : .black).opacity(contrast == .increased ? 0.25 : 0.11)), lineWidth: 0.55)
        context.stroke(Path(scene.coast), with: .color((dark ? Color.white : .black).opacity(contrast == .increased ? 0.43 : 0.20)), lineWidth: 0.65)

        let featured = focusedRouteID ?? selectedRouteID
        for route in scene.drawings where route.id != featured {
            draw(route, foreground: false, context: &context)
        }
        let top = scene.drawings.first { $0.id == featured }
        if let top { draw(top, foreground: true, context: &context) }

        let highlighted = Set((top?.markers ?? []) + [scene.originID].compactMap { $0 })
        for (id, marker) in scene.markers {
            let origin = id == scene.originID, strong = highlighted.contains(id)
            let tint = origin ? color(.originToEntry) : color(marker.kind)
            let dot = CGRect(x: marker.point.x - 2.8, y: marker.point.y - 2.8, width: 5.6, height: 5.6)
            let alpha = focusedRouteID == nil || strong ? 1.0 : 0.24
            context.fill(Path(ellipseIn: dot.insetBy(dx: -3, dy: -3)), with: .color(tint.opacity(0.18 * alpha)))
            context.fill(Path(ellipseIn: dot), with: .color(tint.opacity(alpha)))
            if origin { context.stroke(Path(ellipseIn: dot.insetBy(dx: -5, dy: -5)), with: .color(tint.opacity(0.75)), lineWidth: 0.9) }
        }
        // Label the selected path's endpoints. Short country codes remain legible at cluster scale.
        var labels: [CGRect] = []
        var labeled = Set<String>()
        for id in [scene.originID, top?.markers.last].compactMap({ $0 }) where labeled.insert(id).inserted {
            guard let m = scene.markers[id], let code = m.place.countryCode ?? (id.count == 2 ? id : nil) else { continue }
            let text = context.resolve(Text(verbatim: code).font(.system(size: 10, weight: .semibold, design: .monospaced))
                .foregroundColor(dark ? .white : Color(red: 0.08, green: 0.18, blue: 0.22)))
            let area = CGRect(x: min(max(rect.minX + 1, m.point.x + 8), rect.maxX - 28),
                              y: min(max(rect.minY + 1, m.point.y - 20), rect.maxY - 17), width: 27, height: 16)
            guard !labels.contains(where: { $0.intersects(area) }) else { continue }
            labels.append(area)
            context.fill(Path(roundedRect: area, cornerRadius: 4), with: .color((dark ? Color.black : .white).opacity(0.66)))
            context.draw(text, at: CGPoint(x: area.midX, y: area.midY), anchor: .center)
        }
    }

    private func draw(_ route: FlightRouteDrawing, foreground: Bool, context: inout GraphicsContext) {
        let focused = foreground && focusedRouteID != nil
        let idle = route.weight == 0
        let alpha = focused ? 1.0 : focusedRouteID != nil ? 0.12 : idle ? 0.23 : foreground ? 0.96 : 0.66
        for leg in route.legs {
            let path = Path(leg.stroke), tint = color(leg.kind)
            if focused || (foreground && !idle) {
                context.stroke(path, with: .color(tint.opacity(focused ? 0.22 : 0.11)),
                               style: StrokeStyle(lineWidth: route.width + (focused ? 5 : 3), lineCap: .round))
            }
            context.stroke(path, with: .color(tint.opacity(alpha)),
                           style: StrokeStyle(lineWidth: route.width + (focused ? 0.5 : 0), lineCap: .round))
            if animated, foreground, !idle {
                for curve in leg.curves {
                    if route.upload.speed > 0 { arrow(0.38, forward: true, curve, tint, context: &context) }
                    if route.download.speed > 0 { arrow(0.69, forward: false, curve, tint, context: &context) }
                }
            }
        }
    }

    private func arrow(_ t: Double, forward: Bool, _ arc: (CGPoint, CGPoint, CGPoint), _ tint: Color, context: inout GraphicsContext) {
        let dx = (1 - t) * (arc.1.x - arc.0.x) + t * (arc.2.x - arc.1.x)
        let dy = (1 - t) * (arc.1.y - arc.0.y) + t * (arc.2.y - arc.1.y)
        let length = hypot(dx, dy)
        guard length > 25 else { return }
        let sign: CGFloat = forward ? 1 : -1, ux = sign * dx / length, uy = sign * dy / length
        let p = FlightProjection.quadraticPoint(t, start: arc.0, control: arc.1, end: arc.2)
        var path = Path()
        path.move(to: CGPoint(x: p.x - 4 * ux + 3 * uy, y: p.y - 4 * uy - 3 * ux))
        path.addLine(to: CGPoint(x: p.x + 1.7 * ux, y: p.y + 1.7 * uy))
        path.addLine(to: CGPoint(x: p.x - 4 * ux - 3 * uy, y: p.y - 4 * uy + 3 * ux))
        context.stroke(path, with: .color(tint), style: StrokeStyle(lineWidth: 2, lineCap: .round, lineJoin: .round))
    }

    private func pulse(_ t: Double, _ arc: (CGPoint, CGPoint, CGPoint), _ width: CGFloat, _ tint: Color, context: inout GraphicsContext) {
        let p = FlightProjection.quadraticPoint(t, start: arc.0, control: arc.1, end: arc.2)
        let radius = 1.4 + width * 0.34
        let dot = CGRect(x: p.x - radius, y: p.y - radius, width: 2 * radius, height: 2 * radius)
        context.fill(Path(ellipseIn: dot.insetBy(dx: -2.7, dy: -2.7)), with: .color(tint.opacity(0.24)))
        context.fill(Path(ellipseIn: dot), with: .color(tint))
        context.fill(Path(ellipseIn: dot.insetBy(dx: radius * 0.50, dy: radius * 0.50)), with: .color(.white.opacity(0.85)))
    }

    private func color(_ kind: FlightLegKind) -> Color {
        switch kind {
        case .originToEntry: return scheme == .dark ? FlightMapStyle.cyan : Color(red: 0.025, green: 0.43, blue: 0.62)
        case .entryToExit: return scheme == .dark ? FlightMapStyle.teal : Color(red: 0.0, green: 0.47, blue: 0.36)
        case .exitToTarget: return scheme == .dark ? FlightMapStyle.violet : Color(red: 0.49, green: 0.22, blue: 0.72)
        }
    }
}

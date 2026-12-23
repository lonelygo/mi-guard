import Foundation
import CoreGraphics

struct FlightPulse {
    let phase: Double
    let started: TimeInterval
    let speed: Double

    init(bytesPerSecond: Double, at now: TimeInterval, previous: FlightPulse?, seed: Double) {
        started = now
        phase = previous?.position(at: now) ?? seed
        speed = bytesPerSecond > 0 ? 0.06 + 0.33 * FlightMapScene.intensity(bytesPerSecond) : 0
    }

    func position(at now: TimeInterval) -> Double {
        (phase + max(0, now - started) * speed).truncatingRemainder(dividingBy: 1)
    }
}

struct FlightRouteDrawing {
    struct Leg {
        let kind: FlightLegKind
        let stroke: CGPath
        let hitArea: CGPath
        let curves: [(CGPoint, CGPoint, CGPoint)]
    }
    let id: String
    let legs: [Leg]
    let markers: [FlightRolePoint]
    let weight: Double
    let width: CGFloat
    let upload: FlightPulse
    let download: FlightPulse
}

struct FlightMapScene {
    struct Marker {
        let place: FlightPlace
        let point: CGPoint
        let kind: FlightLegKind
    }
    struct Input: Equatable {
        let routes: [FlightRoute]
        let origin: FlightPlace?
        let showTargets: Bool
        let live: Bool
        let interval: Double?
        let size: CGSize
        let top: CGFloat
        let bottom: CGFloat
    }
    let rect: CGRect
    let land: CGPath
    let coast: CGPath
    let boundaries: CGPath
    let drawings: [FlightRouteDrawing] // quietest first; hottest wins a shared hit area
    let markers: [String: Marker]
    let originID: String?
    let hasMovingTraffic: Bool
    let roleClusters: [FlightRoleCluster]
    let rolePaths: [FlightRolePath]
    let localRoleLinks: [FlightLocalRoleLink]
    let newlyActivePlaceIDs: Set<String>
    let hasLiveSample: Bool
    private let placeActivity: [String: Double]

    static func intensity(_ bytesPerSecond: Double) -> Double {
        // The same rate keeps its appearance when a different route gets busy.
        min(1, log1p(max(0, bytesPerSecond) / 1024) / log1p(4096))
    }

    init(_ input: Input, at now: TimeInterval, previous: FlightMapScene? = nil) {
        let top = min(input.top, input.size.height * 0.20)
        let bottom = min(input.bottom, input.size.height * 0.22)
        let size = CGSize(width: input.size.width, height: max(1, input.size.height - top - bottom))
        var translation = CGAffineTransform(translationX: 0, y: top)
        rect = FlightProjection.mapRect(in: size).offsetBy(dx: 0, dy: top)
        if let previous, rect == previous.rect {
            land = previous.land
            coast = previous.coast
            boundaries = previous.boundaries
        } else {
            land = FlightProjection.landPath(in: size).copy(using: &translation) ?? CGMutablePath()
            coast = FlightProjection.coastline(in: size).copy(using: &translation) ?? CGMutablePath()
            boundaries = FlightProjection.boundaries(in: size).copy(using: &translation) ?? CGMutablePath()
        }
        originID = input.origin?.id
        let visibleRolePaths = FlightRoleModel.paths(routes: input.routes, origin: input.origin, includeTarget: input.showTargets)
        let observedRolePaths = input.showTargets ? visibleRolePaths
            : FlightRoleModel.paths(routes: input.routes, origin: input.origin, includeTarget: true)
        rolePaths = visibleRolePaths
        roleClusters = FlightRoleModel.clusters(paths: visibleRolePaths, origin: input.origin)
        localRoleLinks = FlightRoleModel.localLinks(paths: visibleRolePaths)
        var places: [String: Marker] = [:]
        func mark(_ place: FlightPlace?, _ kind: FlightLegKind) {
            guard let place, let coordinate = place.coordinate,
                  let point = FlightProjection.point(for: coordinate, in: size) else { return }
            places[place.id] = Marker(place: place, point: point.applying(translation), kind: kind)
        }
        mark(input.origin, .originToEntry)
        let prior = Dictionary(uniqueKeysWithValues: (previous?.drawings ?? []).map { ($0.id, $0) })
        let maxObserved = Double(max(1, input.routes.map(\.bytes).max() ?? 1))
        let items: [FlightRouteDrawing] = zip(input.routes, visibleRolePaths).map { route, path in
            let legs = path.legs.compactMap { leg -> FlightRouteDrawing.Leg? in
                guard let from = leg.from.coordinate, let to = leg.to.coordinate else { return nil }
                let curves = FlightProjection.shiftedArcs(from: from, to: to, in: size).map {
                    ($0.0.applying(translation), $0.1.applying(translation), $0.2.applying(translation))
                }
                let path = CGMutablePath()
                for curve in curves {
                    path.move(to: curve.0)
                    path.addQuadCurve(to: curve.2, control: curve.1)
                }
                guard !path.isEmpty else { return nil }
                let hitArea = path.copy(strokingWithWidth: 16, lineCap: .round, lineJoin: .round, miterLimit: 1)
                return FlightRouteDrawing.Leg(kind: leg.kind, stroke: path, hitArea: hitArea, curves: curves)
            }
            let stops = path.points.filter { $0.role != .origin }
            for stop in stops { mark(stop.place, stop.role.legKind) }
            let seconds = input.interval ?? 0
            let up = input.live && seconds > 0 ? Double(max(0, route.recent?.up ?? 0)) / seconds : 0
            let down = input.live && seconds > 0 ? Double(max(0, route.recent?.down ?? 0)) / seconds : 0
            let weight = input.live ? up + down : Double(route.bytes)
            let amount = input.live ? Self.intensity(weight) : log1p(weight) / log1p(maxObserved)
            return FlightRouteDrawing(id: route.id, legs: legs, markers: stops, weight: weight,
                                      width: weight == 0 ? 0.9 : 1.5 + 2.5 * amount,
                                      upload: FlightPulse(bytesPerSecond: up, at: now, previous: prior[route.id]?.upload, seed: 0.21),
                                      download: FlightPulse(bytesPerSecond: down, at: now, previous: prior[route.id]?.download, seed: 0.43))
        }
        drawings = items.sorted { $0.weight == $1.weight ? $0.id > $1.id : $0.weight < $1.weight }
        markers = places
        hasMovingTraffic = input.live && items.contains { $0.weight > 0 && !$0.legs.isEmpty }
        hasLiveSample = input.live && (input.interval ?? 0) > 0
        let weights = Dictionary(uniqueKeysWithValues: items.map { ($0.id, $0.weight) })
        var activity: [String: Double] = [:]
        if hasLiveSample {
            for path in observedRolePaths where (weights[path.id] ?? 0) > 0 {
                for id in Set(path.points.filter { $0.role != .origin }.map { $0.place.id }) {
                    activity[id, default: 0] += weights[path.id] ?? 0
                }
            }
            // Retain known silent places so a later 0 -> positive transition is
            // distinguishable from a first frame or a newly applied filter.
            for path in observedRolePaths {
                for id in Set(path.points.filter { $0.role != .origin }.map { $0.place.id }) {
                    activity[id, default: 0] += 0
                }
            }
        }
        placeActivity = activity
        if hasLiveSample, previous?.hasLiveSample == true {
            let visible = Set(roleClusters.map(\.id))
            newlyActivePlaceIDs = Set(activity.compactMap { id, value in
                guard value > 0, previous?.placeActivity[id] == 0, visible.contains(id) else { return nil }
                return id
            })
        } else {
            newlyActivePlaceIDs = []
        }
    }

    func visibleStopXs(for id: String, viewport: FlightViewport) -> [CGFloat] {
        guard let path = rolePaths.first(where: { $0.id == id }) else { return [] }
        return path.points.compactMap { stop in
            guard let marker = markers[stop.place.id] else { return nil }
            let point = viewport.screenPoint(from: marker.point, in: rect)
            return rect.contains(point) ? point.x : nil
        }
    }

    private func hit(_ item: FlightRouteDrawing, _ point: CGPoint) -> Bool {
        func touchesMarker(_ id: String) -> Bool {
            guard let p = markers[id]?.point else { return false }
            return hypot(p.x - point.x, p.y - point.y) <= 9
        }
        if item.markers.contains(where: { touchesMarker($0.place.id) }) { return true }
        if !item.legs.isEmpty, let originID, touchesMarker(originID) { return true }
        return item.legs.contains { $0.hitArea.boundingBoxOfPath.contains(point) && $0.hitArea.contains(point) }
    }

    func route(at point: CGPoint, preferred: String?) -> String? {
        guard rect.contains(point) else { return nil }
        if let preferred, let item = drawings.first(where: { $0.id == preferred }), hit(item, point) { return preferred }
        return drawings.reversed().first { hit($0, point) }?.id
    }
}

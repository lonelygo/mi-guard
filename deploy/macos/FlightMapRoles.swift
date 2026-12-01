import CoreGraphics
import Foundation

enum FlightMapRole: Int, CaseIterable, Hashable, Sendable {
    case origin
    case entry
    case exit
    case target

    var title: String {
        switch self {
        case .origin: return "起点"
        case .entry: return "代理接入"
        case .exit: return "配置出口"
        case .target: return "目标"
        }
    }
}

struct FlightRolePoint: Hashable, Sendable {
    let place: FlightPlace
    let role: FlightMapRole
}

struct FlightRolePath: Identifiable, Hashable, Sendable {
    let id: String
    let points: [FlightRolePoint]
}

struct FlightRoleCluster: Identifiable, Hashable, Sendable {
    let place: FlightPlace
    let roles: [FlightMapRole]
    let routeIDs: [String]

    var id: String { place.id }
    var needsExpansion: Bool { roles.count > 1 }

    // Expanded roles stay attached to the real geographic anchor. The offsets
    // are screen-space disclosure positions, never inferred city coordinates.
    func placements(anchor: CGPoint, inside bounds: CGRect, expanded: Bool) -> [FlightMapRole: CGPoint] {
        guard expanded, needsExpansion else {
            return Dictionary(uniqueKeysWithValues: roles.map { ($0, anchor) })
        }
        let offsets: [FlightMapRole: CGPoint] = [
            .origin: CGPoint(x: -18, y: -14),
            .entry: CGPoint(x: 18, y: -14),
            .exit: CGPoint(x: 18, y: 14),
            .target: CGPoint(x: -18, y: 14),
        ]
        return Dictionary(uniqueKeysWithValues: roles.map { role in
            let offset = offsets[role] ?? .zero
            let point = CGPoint(x: anchor.x + offset.x, y: anchor.y + offset.y)
            return (role, CGPoint(x: min(max(bounds.minX + 8, point.x), bounds.maxX - 8),
                                  y: min(max(bounds.minY + 8, point.y), bounds.maxY - 8)))
        })
    }
}

struct FlightLocalRoleLink: Sendable {
    let routeID: String
    let placeID: String
    let from: FlightMapRole
    let to: FlightMapRole
}

struct FlightRippleState: Equatable, Sendable {
    private(set) var starts: [String: TimeInterval] = [:]

    var isEmpty: Bool { starts.isEmpty }

    mutating func begin(_ placeIDs: Set<String>, at now: TimeInterval) -> [(String, TimeInterval)] {
        placeIDs.sorted().compactMap { id in
            guard starts[id] == nil else { return nil }
            starts[id] = now
            return (id, now)
        }
    }

    mutating func remove(_ placeID: String, ifStartedAt start: TimeInterval) {
        guard starts[placeID] == start else { return }
        starts[placeID] = nil
    }

    mutating func cancel() {
        starts.removeAll()
    }
}

extension FlightRolePath {
    func roles(at placeID: String) -> [FlightMapRole] {
        points.filter { $0.place.id == placeID }.map(\.role)
    }
}

enum FlightRoleModel {
    static func hasLocalTopology(routes: [FlightRoute], origin: FlightPlace?, includeTarget: Bool) -> Bool {
        !localLinks(paths: paths(routes: routes, origin: origin, includeTarget: includeTarget)).isEmpty
    }

    static func paths(routes: [FlightRoute], origin: FlightPlace?, includeTarget: Bool) -> [FlightRolePath] {
        routes.map { route in
            var points: [FlightRolePoint] = []
            func append(_ place: FlightPlace?, role: FlightMapRole) {
                guard let place, place.coordinate != nil else { return }
                let point = FlightRolePoint(place: place, role: role)
                if points.last != point { points.append(point) }
            }

            let firstProxy = route.entry?.coordinate != nil ? route.entry : route.exit?.coordinate != nil ? route.exit : nil
            if firstProxy != nil {
                append(origin, role: .origin)
                append(route.entry, role: .entry)
                append(route.exit, role: .exit)
            } else if includeTarget, route.target?.coordinate != nil {
                append(origin, role: .origin)
            }
            if includeTarget { append(route.target, role: .target) }
            return FlightRolePath(id: route.id, points: points)
        }
    }

    static func clusters(paths: [FlightRolePath], origin: FlightPlace?) -> [FlightRoleCluster] {
        struct Builder {
            var place: FlightPlace
            var roles = Set<FlightMapRole>()
            var routeIDs = Set<String>()
        }
        var builders: [String: Builder] = [:]
        if let origin, origin.coordinate != nil {
            builders[origin.id] = Builder(place: origin, roles: [.origin])
        }
        for path in paths {
            for point in path.points {
                var builder = builders[point.place.id] ?? Builder(place: point.place)
                builder.roles.insert(point.role)
                builder.routeIDs.insert(path.id)
                builders[point.place.id] = builder
            }
        }
        return builders.values.map { builder in
            FlightRoleCluster(place: builder.place, roles: builder.roles.sorted { $0.rawValue < $1.rawValue },
                              routeIDs: builder.routeIDs.sorted())
        }.sorted { $0.id < $1.id }
    }

    static func localLinks(paths: [FlightRolePath]) -> [FlightLocalRoleLink] {
        paths.flatMap { path in
            zip(path.points, path.points.dropFirst()).compactMap { from, to in
                guard from.place.id == to.place.id, from.role != to.role else { return nil }
                return FlightLocalRoleLink(routeID: path.id, placeID: from.place.id, from: from.role, to: to.role)
            }
        }
    }
}

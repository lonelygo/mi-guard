import CoreGraphics
import Foundation

enum FlightLegKind: Sendable {
    case originToEntry
    case entryToExit
    case exitToTarget
}

struct FlightLeg: Sendable {
    let from: FlightPlace
    let to: FlightPlace
    let kind: FlightLegKind
}

extension FlightRoute {
    func legs(origin: FlightPlace?, includeTarget: Bool) -> [FlightLeg] {
        var result: [FlightLeg] = []
        let firstProxyPlace = entry?.coordinate != nil ? entry : exit?.coordinate != nil ? exit : nil
        if let origin, origin.coordinate != nil, let firstProxyPlace, firstProxyPlace.id != origin.id {
            result.append(FlightLeg(from: origin, to: firstProxyPlace, kind: .originToEntry))
        }
        if let entry, let exit, entry.coordinate != nil, exit.coordinate != nil, entry.id != exit.id {
            result.append(FlightLeg(from: entry, to: exit, kind: .entryToExit))
        }
        if includeTarget, let target, target.coordinate != nil {
            let lastProxyPlace = exit?.coordinate != nil ? exit : entry?.coordinate != nil ? entry : nil
            if let lastProxyPlace, lastProxyPlace.id != target.id {
                result.append(FlightLeg(from: lastProxyPlace, to: target, kind: .exitToTarget))
            } else if lastProxyPlace == nil, let origin, origin.coordinate != nil, origin.id != target.id {
                result.append(FlightLeg(from: origin, to: target, kind: .exitToTarget))
            }
        }
        return result
    }
}

enum FlightProjection {
    static let aspectRatio: CGFloat = 2
    static let centralMeridian = 150.0

    static func mapRect(in size: CGSize) -> CGRect {
        guard size.width > 0, size.height > 0 else { return .zero }
        let width = min(size.width, size.height * aspectRatio)
        let height = width / aspectRatio
        return CGRect(x: (size.width - width) / 2, y: (size.height - height) / 2,
                      width: width, height: height)
    }

    static func point(for coordinate: FlightCoordinate, in size: CGSize) -> CGPoint? {
        guard coordinate.isValid, size.width > 0, size.height > 0 else { return nil }
        let rect = mapRect(in: size)
        let relative = shortestLongitude(from: centralMeridian, to: coordinate.longitude) - centralMeridian
        return CGPoint(x: rect.minX + (relative + 180) / 360 * rect.width,
                       y: rect.minY + (90 - coordinate.latitude) / 180 * rect.height)
    }

    static func shortestLongitude(from: Double, to: Double) -> Double {
        var value = to
        while value - from > 180 { value -= 360 }
        while value - from < -180 { value += 360 }
        return value
    }

    static func arc(from: FlightCoordinate, to: FlightCoordinate, in size: CGSize) -> (start: CGPoint, control: CGPoint, end: CGPoint)? {
        guard let start = point(for: from, in: size) else { return nil }
        let rect = mapRect(in: size)
        guard to.isValid else { return nil }
        let delta = shortestLongitude(from: from.longitude, to: to.longitude) - from.longitude
        let end = CGPoint(x: start.x + delta / 360 * rect.width,
                          y: rect.minY + (90 - to.latitude) / 180 * rect.height)
        let distance = hypot(end.x - start.x, end.y - start.y)
        let direction: CGFloat = (start.y + end.y) / 2 < rect.midY ? 1 : -1
        let lift = min(rect.height * 0.23, max(12, distance * 0.19)) * direction
        let control = CGPoint(x: (start.x + end.x) / 2, y: (start.y + end.y) / 2 - lift)
        return (start, control, end)
    }

    static func shiftedArcs(from: FlightCoordinate, to: FlightCoordinate, in size: CGSize) -> [(CGPoint, CGPoint, CGPoint)] {
        guard let arc = arc(from: from, to: to, in: size) else { return [] }
        let bounds = mapRect(in: size)
        return [-bounds.width, 0, bounds.width].compactMap { shift in
            let left = min(arc.start.x, arc.end.x) + shift, right = max(arc.start.x, arc.end.x) + shift
            guard right >= bounds.minX && left <= bounds.maxX else { return nil }
            return (CGPoint(x: arc.start.x + shift, y: arc.start.y),
                    CGPoint(x: arc.control.x + shift, y: arc.control.y),
                    CGPoint(x: arc.end.x + shift, y: arc.end.y))
        }
    }

    static func visibleMidpoint(from: FlightCoordinate, to: FlightCoordinate, in size: CGSize) -> CGPoint? {
        guard let arc = arc(from: from, to: to, in: size) else { return nil }
        let bounds = mapRect(in: size)
        var point = quadraticPoint(0.5, start: arc.start, control: arc.control, end: arc.end)
        if point.x < bounds.minX { point.x += bounds.width }
        if point.x > bounds.maxX { point.x -= bounds.width }
        return point
    }

    static func quadraticPoint(_ progress: Double, start: CGPoint, control: CGPoint, end: CGPoint) -> CGPoint {
        let t = CGFloat(min(1, max(0, progress))), inverse = 1 - t
        return CGPoint(x: inverse * inverse * start.x + 2 * inverse * t * control.x + t * t * end.x,
                       y: inverse * inverse * start.y + 2 * inverse * t * control.y + t * t * end.y)
    }
}

// Natural Earth splits these rings at the conventional dateline. Translate
// each whole ring into the Pacific viewport before clipping it to the map.
extension FlightProjection {
    private static let land = makeLandPaths(FlightNaturalEarth.land, includeCoast: true)
    private static let borders: CGPath = {
        let result = CGMutablePath()
        for line in FlightNaturalEarth.boundaries {
            for (a, b) in zip(line, line.dropFirst()) {
                let x = (shortestLongitude(from: centralMeridian, to: a.longitude) - centralMeridian + 180) / 360
                let next = x + (shortestLongitude(from: a.longitude, to: b.longitude) - a.longitude) / 360
                for shift: CGFloat in [-1, 0, 1] where max(x, next) + shift >= 0 && min(x, next) + shift <= 1 {
                    result.move(to: CGPoint(x: x + shift, y: (90 - a.latitude) / 180))
                    result.addLine(to: CGPoint(x: next + shift, y: (90 - b.latitude) / 180))
                }
            }
        }
        return result
    }()

    static func landPath(in size: CGSize) -> CGPath { scaled(land.fill, in: size) }
    static func coastline(in size: CGSize) -> CGPath { scaled(land.coast, in: size) }
    static func boundaries(in size: CGSize) -> CGPath { scaled(borders, in: size) }

    private static func scaled(_ path: CGPath, in size: CGSize) -> CGPath {
        let rect = mapRect(in: size)
        var transform = CGAffineTransform(a: rect.width, b: 0, c: 0, d: rect.height, tx: rect.minX, ty: rect.minY)
        return path.copy(using: &transform) ?? CGMutablePath()
    }

    static func regionFill(_ rings: [[FlightCoordinate]]) -> CGPath {
        makeLandPaths(rings, includeCoast: false).fill
    }

    private static func makeLandPaths(_ rings: [[FlightCoordinate]], includeCoast: Bool) -> (fill: CGPath, coast: CGPath) {
        let fill = CGMutablePath(), coast = CGMutablePath()
        for ring in rings {
            let points = ring.map { CGPoint(x: ($0.longitude - centralMeridian + 180) / 360, y: (90 - $0.latitude) / 180) }
            for shift: CGFloat in [0, 1] {
                let copy = points.map { CGPoint(x: $0.x + shift, y: $0.y) }
                let clipped = clip(clip(copy, at: 0, keepRight: true), at: 1, keepRight: false)
                guard let first = clipped.first, clipped.count >= 3 else { continue }
                fill.move(to: first)
                for next in clipped.dropFirst() { fill.addLine(to: next) }
                fill.closeSubpath()

                guard includeCoast else { continue }
                // The source's artificial dateline edges close its fill rings.
                // Stroke the actual coast only. The canvas clips it at the new seam.
                for i in 1..<copy.count {
                    let old = ring[i - 1], new = ring[i]
                    if abs(old.longitude) == 180 && abs(new.longitude) == 180 { continue }
                    coast.move(to: copy[i - 1])
                    coast.addLine(to: copy[i])
                }
            }
        }
        return (fill, coast)
    }

    private static func clip(_ points: [CGPoint], at x: CGFloat, keepRight: Bool) -> [CGPoint] {
        guard var previous = points.last else { return [] }
        var polygon: [CGPoint] = []
        for next in points {
            let wasInside = keepRight ? previous.x >= x : previous.x <= x
            let inside = keepRight ? next.x >= x : next.x <= x
            if wasInside != inside {
                let fraction = (x - previous.x) / (next.x - previous.x)
                polygon.append(CGPoint(x: x, y: previous.y + (next.y - previous.y) * fraction))
            }
            if inside { polygon.append(next) }
            previous = next
        }
        return polygon
    }
}

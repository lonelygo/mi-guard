import CoreGraphics
import Foundation
import AppKit

@main
private enum FlightViewportTests {
    static func main() {
        let bounds = CGRect(x: 20, y: 40, width: 800, height: 400)
        let anchor = CGPoint(x: 630, y: 180)
        var viewport = FlightViewport.identity
        precondition(viewport.isIdentity)
        precondition(viewport.screenPoint(from: anchor, in: bounds) == anchor)

        viewport.zoom(by: 2, around: anchor, in: bounds)
        precondition(viewport.scale == 2 && !viewport.isIdentity)
        precondition(distance(viewport.screenPoint(from: anchor, in: bounds), anchor) < 0.001)
        let scenePoint = CGPoint(x: 312.5, y: 244.75)
        let screenPoint = viewport.screenPoint(from: scenePoint, in: bounds)
        precondition(distance(viewport.scenePoint(from: screenPoint, in: bounds), scenePoint) < 0.001)

        viewport.pan(by: CGSize(width: 10_000, height: -10_000), in: bounds)
        precondition(viewport.translation.width == 400 && viewport.translation.height == -200)
        viewport.zoom(by: 100, around: bounds.center, in: bounds)
        precondition(viewport.scale == FlightViewport.scaleRange.upperBound)
        precondition(abs(viewport.translation.width) <= bounds.width * 2)
        precondition(abs(viewport.translation.height) <= bounds.height * 2)

        viewport.zoom(by: 0.0001, around: bounds.center, in: bounds)
        precondition(viewport.isIdentity)
        viewport.pan(by: CGSize(width: 40, height: 40), in: bounds)
        precondition(viewport.isIdentity)
        viewport.zoom(by: .nan, around: anchor, in: bounds)
        precondition(viewport.isIdentity)
        viewport.reset()
        precondition(viewport == .identity)
        testTransformedRoutePicking()
        testObservedExitPicking()
        print("Flight viewport tests passed")
    }

    private static func distance(_ left: CGPoint, _ right: CGPoint) -> CGFloat {
        hypot(left.x - right.x, left.y - right.y)
    }

    private static func testObservedExitPicking() {
        func region(_ code: String) -> FlightPlace {
            FlightPlace(id: code, name: code, countryCode: code, latitude: nil, longitude: nil)
        }
        func trace(_ code: String) -> FlightObservedExit {
            FlightObservedExit(at: Date(), ip: "2001:db8::2", country: code, colo: "LHR")
        }
        let first = FlightRoute(id: "first", entry: region("HK"), observedExit: trace("US"))
        let second = FlightRoute(id: "second", target: region("US"), observedExit: trace("SG"))
        func scene(_ routes: [FlightRoute], targets: Bool = true) -> FlightMapScene {
            FlightMapScene(.init(routes: routes, origin: region("CN"), showTargets: targets, live: true,
                                 interval: 1, size: CGSize(width: 900, height: 580), top: 40, bottom: 50), at: 1)
        }
        let both = scene([first, second])
        precondition(both.rolePaths[0].points.map(\.role) == [.origin, .entry, .exit])
        precondition(both.rolePaths[1].points.map(\.role) == [.origin, .exit, .target])
        precondition(both.roleClusters.first { $0.id == "US" }?.roles == [.exit, .target])
        for item in both.drawings {
            precondition(item.legs.count == 2)
            let exit = item.markers.first { $0.role == .exit }!
            precondition(exit.place.id == (item.id == first.id ? "US" : "SG"))
            let anchor = both.markers[exit.place.id]!.point
            precondition(both.route(at: anchor, preferred: item.id) == item.id)
            for leg in item.legs {
                let curve = leg.curves.first!
                let point = FlightProjection.quadraticPoint(0.5, start: curve.0, control: curve.1, end: curve.2)
                precondition(both.route(at: point, preferred: nil) == item.id)
            }
        }
        let hidden = scene([second], targets: false)
        precondition(Set(hidden.markers.keys) == ["CN", "SG"])
        precondition(hidden.drawings[0].legs.map(\.kind) == [.entryToExit])
        let local = scene([FlightRoute(id: "local", entry: region("SG"), target: region("SG"), observedExit: trace("SG"))])
        precondition(local.drawings[0].legs.count == 1 && local.localRoleLinks.count == 2)
        precondition(local.rolePaths[0].roles(at: "SG") == [.entry, .exit, .target])
    }

    private static func testTransformedRoutePicking() {
        let cn = FlightPlace(id: "CN", name: "CN", countryCode: "CN", latitude: nil, longitude: nil)
        let us = FlightPlace(id: "US", name: "US", countryCode: "US", latitude: nil, longitude: nil)
        let route = FlightRoute(id: "route", chain: "Proxy", target: us, activeConnections: 1,
                                recent: FlightVolume(up: 1, down: 20))
        let size = CGSize(width: 800, height: 520)
        let scene = FlightMapScene(.init(routes: [route], origin: cn, showTargets: true, live: true,
                                         interval: 1, size: size, top: 44, bottom: 56), at: 1)
        let curve = scene.drawings[0].legs[0].curves[0]
        let point = FlightProjection.quadraticPoint(0.38, start: curve.0, control: curve.1, end: curve.2)
        let tracking = FlightMapTrackingView(frame: CGRect(origin: .zero, size: size))
        let container = NSView(frame: tracking.frame)
        container.addSubview(tracking)
        tracking.scene = scene
        precondition(tracking.route(at: point) == "route")
        var viewport = FlightViewport.identity
        viewport.zoom(by: 2.3, around: point, in: scene.rect)
        viewport.pan(by: CGSize(width: 24, height: -12), in: scene.rect)
        tracking.viewport = viewport
        let transformed = viewport.screenPoint(from: point, in: scene.rect)
        precondition(tracking.route(at: transformed) == "route")
        precondition(tracking.route(at: CGPoint(x: scene.rect.minX - 1, y: scene.rect.midY)) == nil)
        precondition(tracking.hitTest(CGPoint(x: scene.rect.midX, y: scene.rect.midY)) === tracking)
    }
}

private extension CGRect {
    var center: CGPoint { CGPoint(x: midX, y: midY) }
}

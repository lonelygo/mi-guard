import CoreGraphics
import Foundation

@main
private enum FlightMapTests {
    static func main() {
        let hk = place("HK", 22.45, 114.1)
        let sg = place("SG", 1.37, 103.82)
        let us = place("US", 39.54, -97.48)
        let cn = place("CN", 32.5, 106.34)
        let invalid = FlightPlace(id: "bad", name: "bad", countryCode: nil, latitude: 95, longitude: 1)
        precondition(invalid.coordinate == nil)
        precondition(FlightOrigins.regions.count >= 230)
        precondition(FlightOrigins.regions.filter { $0.id == "HK" }.count == 1)
        precondition(FlightOrigins.regions.contains { $0.id == "SG" && $0.coordinate != nil })
        precondition(FlightNaturalEarth.land.count > 30)
        precondition(FlightNaturalEarth.land.reduce(0) { $0 + $1.count } > 500)

        let entryOnly = FlightRoute(id: "entry", chain: "WARP", entry: hk)
        precondition(entryOnly.legs(origin: cn, includeTarget: false).count == 1)
        let targetOnly = FlightRoute(id: "direct", chain: "DIRECT", target: us)
        precondition(targetOnly.legs(origin: cn, includeTarget: false).isEmpty)
        precondition(targetOnly.legs(origin: cn, includeTarget: true).map(\.kind).count == 1)
        let full = FlightRoute(id: "full", entry: hk, exit: sg, target: us)
        precondition(full.legs(origin: cn, includeTarget: true).count == 3)
        precondition(full.legs(origin: cn, includeTarget: false).count == 2)
        testObservedExits(cn: cn, hk: hk, sg: sg, us: us)

        let size = CGSize(width: 360, height: 180)
        let west = FlightCoordinate(latitude: 35, longitude: 170)
        let east = FlightCoordinate(latitude: 40, longitude: -170)
        precondition(FlightProjection.shortestLongitude(from: west.longitude, to: east.longitude) == 190)
        let arc = FlightProjection.arc(from: west, to: east, in: size)!
        precondition(arc.start.x < arc.end.x && arc.end.x < size.width)
        precondition(FlightProjection.shiftedArcs(from: west, to: east, in: size).count == 1)
        for (from, to) in [(cn, us), (us, cn), (sg, us), (hk, us)] {
            let arcs = FlightProjection.shiftedArcs(from: from.coordinate!, to: to.coordinate!, in: size)
            precondition(arcs.count == 1)
            for point in [arcs[0].0, arcs[0].1, arcs[0].2] { precondition(CGRect(origin: .zero, size: size).contains(point)) }
        }
        let brazil = FlightCoordinate(latitude: -12, longitude: -50)
        let ireland = FlightCoordinate(latitude: 54, longitude: -8)
        precondition(FlightProjection.shiftedArcs(from: brazil, to: ireland, in: size).count == 2)
        precondition(FlightProjection.point(for: .init(latitude: 0, longitude: 150), in: size) == CGPoint(x: 180, y: 90))
        let midpoint = FlightProjection.quadraticPoint(0.5, start: arc.start, control: arc.control, end: arc.end)
        precondition(midpoint.x.isFinite && midpoint.y.isFinite)
        precondition(FlightProjection.point(for: invalidCoordinate(), in: size) == nil)
        let tall = CGSize(width: 600, height: 600)
        let tallRect = FlightProjection.mapRect(in: tall)
        precondition(tallRect == CGRect(x: 0, y: 150, width: 600, height: 300))
        let tallOrigin = FlightProjection.point(for: .init(latitude: 0, longitude: 0), in: tall)!
        let tallEast = FlightProjection.point(for: .init(latitude: 0, longitude: 1), in: tall)!
        let tallNorth = FlightProjection.point(for: .init(latitude: 1, longitude: 0), in: tall)!
        precondition(abs((tallEast.x - tallOrigin.x) - (tallOrigin.y - tallNorth.y)) < 0.0001)
        let wide = CGSize(width: 1_200, height: 400)
        precondition(FlightProjection.mapRect(in: wide) == CGRect(x: 200, y: 0, width: 800, height: 400))
        let acrossPacific = FlightCoordinate(latitude: 40, longitude: -100)
        let visible = FlightProjection.visibleMidpoint(from: west, to: acrossPacific, in: wide)!
        precondition(FlightProjection.mapRect(in: wide).contains(visible))
        let reverse = FlightProjection.visibleMidpoint(from: acrossPacific, to: west, in: wide)!
        precondition(abs(visible.x - reverse.x) < 0.001 && abs(visible.y - reverse.y) < 0.001)
        let land = FlightProjection.landPath(in: tall)
        func onLand(_ lat: Double, _ lon: Double) -> Bool {
            land.contains(FlightProjection.point(for: .init(latitude: lat, longitude: lon), in: tall)!)
        }
        precondition(onLand(36, 110) && onLand(38, -99) && onLand(-26, 134))
        precondition(onLand(-85, -10) && onLand(-85, -60))
        precondition(!onLand(0, 165) && !onLand(0, -150) && !onLand(0, -32))

        let calendar = fixedCalendar()
        let now = Date(timeIntervalSince1970: 2_000_000)
        let today = calendar.startOfDay(for: now)
        precondition(FlightHorizon.today.interval(endingAt: now, calendar: calendar)?.start == today)
        var isoCalendar = calendar; isoCalendar.firstWeekday = 2; isoCalendar.minimumDaysInFirstWeek = 4
        precondition(FlightHorizon.week.interval(endingAt: now, calendar: calendar)?.start
                     == isoCalendar.dateInterval(of: .weekOfYear, for: now)?.start)
        precondition(FlightHorizon.month.interval(endingAt: now, calendar: calendar)?.start
                     == calendar.dateInterval(of: .month, for: now)?.start)
        let recentA = FlightBucket(start: today, end: today.addingTimeInterval(60), chain: "WARP", entry: hk,
                                   exit: sg, target: us, uploadBytes: 10, downloadBytes: 30, connections: 1)
        let recentB = FlightBucket(start: today.addingTimeInterval(60), end: today.addingTimeInterval(120), chain: "WARP",
                                   entry: hk, exit: sg, target: us, uploadBytes: 4, downloadBytes: 6, connections: 2)
        let old = FlightBucket(start: today.addingTimeInterval(-900_000), end: today.addingTimeInterval(-899_000),
                               chain: "WARP", entry: hk, exit: sg, target: us,
                               uploadBytes: 1_000, downloadBytes: 1_000, connections: 20)
        let otherChain = FlightBucket(start: today, end: today.addingTimeInterval(60), chain: "DIRECT", target: us,
                                      uploadBytes: 3, downloadBytes: 7, connections: 1)
        let live = FlightRoute(id: "live", chain: "WARP", entry: hk, downloadBytes: 2, activeConnections: 1)
        let data = FlightMapData(live: [live], buckets: [recentA, recentB, old, otherChain])
        precondition(data.routes(for: .live, now: now, calendar: calendar) == [live])
        let todayRows = data.routes(for: .today, now: now, calendar: calendar)
        precondition(todayRows.count == 2)
        let warp = todayRows.first { $0.chain == "WARP" }!
        precondition(warp.uploadBytes == 14 && warp.downloadBytes == 36 && warp.activeConnections == 3)
        precondition(todayRows.first { $0.chain == "DIRECT" }?.bytes == 10)
        precondition(data.originChoices.count == FlightOrigins.regions.count)
        precondition(data.origin(selectedID: "HK")?.id == "HK")
        precondition(data.origin(selectedID: nil) == nil)

        let custom = FlightMapData(origins: [cn], preferredOriginID: "CN")
        precondition(custom.originChoices == [cn] && custom.origin(selectedID: nil) == cn)
        let saturated = FlightRoute(id: "overflow", uploadBytes: Int64.max, downloadBytes: Int64.max)
        precondition(saturated.bytes == Int64.max)
        let decoder = JSONDecoder(); decoder.dateDecodingStrategy = .secondsSince1970
        let defaults = try! decoder.decode(FlightMapData.self, from: Data("{}".utf8))
        precondition(!defaults.online && defaults.live.isEmpty && defaults.buckets.isEmpty && defaults.origins.isEmpty)
        let sparse = try! decoder.decode(FlightRoute.self, from: Data(#"{"id":"route"}"#.utf8))
        precondition(sparse.chain.isEmpty && sparse.bytes == 0 && sparse.entry == nil)
        let schema = try! FlightMapData.decodeLine(Data(#"{"generatedAt":"2026-11-24T12:00:00Z","online":true,"live":[{"id":"US-WARP-route","chain":"US-WARP","entry":{"id":"US","name":"US","countryCode":"US"},"target":{"id":"JP","name":"JP","countryCode":"JP"},"downloadBytes":2048,"activeConnections":1}],"buckets":[]}"#.utf8))
        let decoded = schema.live[0]
        precondition(decoded.entry?.coordinate == FlightOrigins.coordinate(for: "US"))
        precondition(decoded.target?.coordinate == FlightOrigins.coordinate(for: "JP"))
        precondition(decoded.entry?.displayName != "US")
        let decodedLegs = decoded.legs(origin: FlightOrigins.regions.first { $0.id == "CN" }, includeTarget: true)
        precondition(decodedLegs.count == 2)
        precondition(FlightProjection.arc(from: decodedLegs[0].from.coordinate!, to: decodedLegs[0].to.coordinate!,
                                          in: CGSize(width: 720, height: 360)) != nil)
        let hot = FlightRoute(id: "hot", chain: "组 → 节点", downloadBytes: 90, hops: ["组", "节点"],
                              recent: FlightVolume(up: 0, down: 40))
        let idle = FlightRoute(id: "idle", chain: "别的组 → 节点", downloadBytes: 90_000, hops: ["别的组", "节点"],
                               recent: FlightVolume(up: 0, down: 0))
        let detailed = FlightMapData(live: [idle, hot], buckets: [recentA])
        precondition(detailed.routes(for: .live).map(\.id) == ["hot", "idle"])
        precondition(detailed.routes(for: .live, hop: "组").map(\.id) == ["hot"])
        precondition(detailed.routes(for: .live, hop: "节").isEmpty)
        let connections = try! FlightMapData.decodeLine(Data(#"{"online":true,"activity":{"since":"2026-11-24T12:00:00Z","intervalSeconds":2,"coreMeter":true,"total":{"active":2,"recent":{"up":2,"down":8},"observed":{"up":12,"down":80}},"links":[{"name":"组","managed":true,"active":1,"recent":{"up":1,"down":7},"observed":{"up":10,"down":70}}],"connections":[{"id":"a","routeID":"hot","destination":"sample.example:443","bytes":{"up":1,"down":9},"recent":{"up":1,"down":7}},{"id":"b","routeID":"idle","destination":"[2001:db8::1]:53","bytes":{"up":30,"down":300},"recent":{"up":0,"down":0}}]}}"#.utf8))
        precondition(connections.activity?.usage(for: nil)?.active == 2)
        precondition(connections.activity?.usage(for: "组")?.observed.down == 70)
        precondition(connections.activity?.connections(on: [hot, idle]).map(\.id) == ["a", "b"])
        precondition(connections.activity?.connections(on: [idle]).map(\.id) == ["b"])
        precondition(detailed.historicalOnly().live.isEmpty && detailed.historicalOnly().buckets == [recentA])
        precondition(connections.historicalOnly().activity == nil)
        print("Flight map tests passed")
    }

    private static func testObservedExits(cn: FlightPlace, hk: FlightPlace, sg: FlightPlace, us: FlightPlace) {
        func trace(_ country: String?) -> FlightObservedExit {
            FlightObservedExit(at: Date(), ip: "2001:db8::1", country: country, colo: "LHR")
        }
        let withEntry = FlightRoute(id: "entry", entry: hk, observedExit: trace("US"))
        let entryLegs = withEntry.legs(origin: cn, includeTarget: true)
        precondition(entryLegs.map(\.to.id) == ["HK", "US"], "An entry must not hide the observed exit")
        precondition(entryLegs.map(\.kind) == [.originToEntry, .entryToExit])
        let withTarget = FlightRoute(id: "target", target: us, observedExit: trace("SG"))
        let onward = withTarget.legs(origin: cn, includeTarget: true)
        precondition(onward.map(\.from.id) == ["CN", "SG"] && onward.map(\.to.id) == ["SG", "US"])
        precondition(onward.map(\.kind) == [.entryToExit, .exitToTarget])
        precondition(withTarget.legs(origin: cn, includeTarget: false).map(\.to.id) == ["SG"])
        precondition(withTarget.legs(origin: nil, includeTarget: true).map(\.from.id) == ["SG"])
        let only = FlightRoute(id: "only", observedExit: trace("sg"))
        precondition(only.hasKnownGeography && only.legs(origin: cn, includeTarget: false).first?.to.id == "SG")

        let conflict = FlightRoute(id: "conflict", exit: hk, observedExit: trace("US"))
        precondition(conflict.exit?.id == "HK" && conflict.legs(origin: cn, includeTarget: false).first?.to.id == "US")
        for unknown in [nil, "", "ZZ", "IAD"] as [String?] {
            let fallback = FlightRoute(id: "fallback", exit: sg, observedExit: trace(unknown))
            precondition(fallback.legs(origin: cn, includeTarget: false).map(\.to.id) == ["SG"])
            let missing = FlightRoute(id: "missing", chain: "US", observedExit: trace(unknown))
            precondition(!missing.hasKnownGeography && missing.legs(origin: cn, includeTarget: true).isEmpty)
        }
    }

    private static func place(_ id: String, _ latitude: Double, _ longitude: Double) -> FlightPlace {
        FlightPlace(id: id, name: id, countryCode: id, latitude: latitude, longitude: longitude)
    }

    private static func invalidCoordinate() -> FlightCoordinate {
        FlightCoordinate(latitude: .nan, longitude: 0)
    }

    private static func fixedCalendar() -> Calendar {
        var result = Calendar(identifier: .gregorian)
        result.timeZone = TimeZone(secondsFromGMT: 0)!
        return result
    }
}

import Foundation

@main
private enum FlightPanelTests {
    @MainActor static func main() {
        testDecoder()
        testCommand()
        testController()
        testMapEmptyStates()
        testObservedExitProjection()
        testMapTrafficAndPicking()
        testHistoricalTargetHeat()
        testFocusDetails()
        print("Flight panel tests passed")
    }

    private static func testHistoricalTargetHeat() {
        func place(_ id: String) -> FlightPlace {
            FlightPlace(id: id, name: id, countryCode: id, latitude: nil, longitude: nil)
        }
        let heat = FlightTargetHeat(routes: [
            FlightRoute(id: "via-japan", entry: place("JP"), target: place("US"), uploadBytes: 12, downloadBytes: 68),
            FlightRoute(id: "direct-us", target: place("US"), downloadBytes: 20),
            FlightRoute(id: "singapore", target: place("SG"), downloadBytes: 25),
            FlightRoute(id: "unknown", exit: place("JP"), downloadBytes: 13),
        ])
        precondition(heat.regions.map(\.id) == ["US", "SG"] && heat.unknownBytes == 13)
        precondition(heat.regions[0].bytes == 100 && heat.regions[1].intensity == 0.5)
        let shapes = FlightCountryShapes.paths
        let usPoint = FlightProjection.point(for: place("US").coordinate!, in: CGSize(width: 2, height: 1))!
        let normalizedUS = CGPoint(x: usPoint.x / 2, y: usPoint.y)
        precondition(shapes.count >= 170 && shapes["US"]!.contains(normalizedUS, using: .evenOdd))
        precondition(!shapes["JP"]!.contains(normalizedUS, using: .evenOdd))
        // Tiny regions absent at this map scale retain a geographic anchor.
        precondition(FlightOrigins.coordinate(for: "SG") != nil)
        precondition(shapes["FR"] != nil && shapes["NO"] != nil && shapes["ZZ"] == nil)
    }

    private static func testDecoder() {
        var decoder = FlightStreamDecoder()
        precondition(try! decoder.append(Data(" {\"online\":true".utf8)).isEmpty)
        let lines = try! decoder.append(Data("}\n\n{\"online\":false}\r\npartial".utf8))
        precondition(lines.map { String(decoding: $0, as: UTF8.self) } == ["{\"online\":true}", "{\"online\":false}"])
        precondition(try! decoder.finish().map { String(decoding: $0, as: UTF8.self) } == ["partial"])
        var oversized = FlightStreamDecoder(maximumLineBytes: 4 * 1024 * 1024)
        do {
            _ = try oversized.append(Data(repeating: 65, count: 4 * 1024 * 1024 + 1))
            preconditionFailure("oversized line was accepted")
        } catch FlightStreamError.lineTooLong {}
        catch { preconditionFailure("unexpected decoder error: \(error)") }
        var framedOversized = FlightStreamDecoder(maximumLineBytes: 4 * 1024 * 1024)
        var frame = Data(repeating: 65, count: 4 * 1024 * 1024 + 1); frame.append(0x0A)
        do {
            _ = try framedOversized.append(frame)
            preconditionFailure("oversized newline-terminated frame was accepted")
        } catch FlightStreamError.lineTooLong {}
        catch { preconditionFailure("unexpected framed decoder error: \(error)") }
    }

    private static func testCommand() {
        precondition(FlightCommand.arguments(configURL: nil) == ["flights", "--watch", "--connections"])
        let url = URL(fileURLWithPath: "/tmp/guard config.yaml")
        precondition(FlightCommand.arguments(configURL: url) == ["flights", "--watch", "--connections", "-c", "/tmp/guard config.yaml"])
    }

    @MainActor private static func testController() {
        let launcher = FakeLauncher()
        let configA = URL(fileURLWithPath: "/tmp/a.yaml")
        var now = Date(timeIntervalSince1970: 2_000_000)
        let controller = FlightPanelController(reader: URL(fileURLWithPath: "/tmp/fixture"),
                                               configURL: configA, launcher: launcher, now: { now })
        controller.setForeground(true)
        precondition(launcher.launches == 0)
        precondition(controller.sampleState(at: now) == .inactive)
        controller.setVisible(true)
        precondition(launcher.launches == 1 && controller.connecting)
        precondition(controller.sampleState(at: now) == .connecting)

        launcher.send(#"{"generatedAt":"2026-11-24T12:00:00Z","online":false,"liveError":"offline","live":[],"buckets":[]}"#)
        drainMainQueue()
        precondition(controller.data?.online == false && controller.data?.liveError == "offline")
        precondition(!controller.connecting && controller.streamProblem == nil)
        precondition(controller.sampleState(at: now) == .offline(lastOnlineAt: nil))

        launcher.send(#"{"online":true,"live":[{"id":"r","chain":"DIRECT","recent":{"up":0,"down":0}}],"activity":{"since":"2026-11-24T12:00:00Z","intervalSeconds":0,"coreMeter":true,"total":{"active":1,"observed":{"up":0,"down":0},"recent":{"up":0,"down":0}},"links":[],"connections":[]}}"#)
        drainMainQueue()
        precondition(controller.sampleState(at: now) == .measuring(receivedAt: now))
        precondition(controller.sampleState(at: now).allowsLiveData)
        precondition(!controller.sampleState(at: now).hasRateSample)

        now = now.addingTimeInterval(1)
        let sensitive = #"{"online":true,"live":[{"id":"r","chain":"DIRECT"}],"activity":{"since":"2026-11-24T12:00:00Z","intervalSeconds":1,"coreMeter":true,"total":{"active":1,"observed":{"up":1,"down":2},"recent":{"up":1,"down":2}},"links":[],"connections":[{"id":"c","routeID":"r","destination":"private.example","bytes":{"up":1,"down":2},"recent":{"up":1,"down":2}}]}}"#
        launcher.send(sensitive)
        drainMainQueue()
        precondition(controller.data?.activity?.connections.first?.destination == "private.example")
        precondition(controller.sampleState(at: now) == .fresh(receivedAt: now, interval: 1))
        precondition(controller.sampleState(at: now).hasRateSample)
        precondition(controller.sampleState(at: now.addingTimeInterval(5)).allowsLiveData)
        guard case let .stale(receivedAt, age) = controller.sampleState(at: now.addingTimeInterval(6)) else {
            preconditionFailure("online sample did not become stale")
        }
        precondition(receivedAt == now && age == 6)

        now = now.addingTimeInterval(7)
        launcher.send(#"{"online":true,"live":[{"id":"r","chain":"DIRECT","recent":{"up":0,"down":0}}],"activity":{"since":"2026-11-24T12:00:00Z","intervalSeconds":1,"coreMeter":true,"total":{"active":1,"observed":{"up":1,"down":2},"recent":{"up":0,"down":0}},"links":[],"connections":[]}}"#)
        drainMainQueue()
        precondition(controller.sampleState(at: now).hasRateSample)
        precondition(controller.data?.activity?.total.recent.total == 0)

        launcher.send(#"{"online":false,"liveError":"offline","live":[],"buckets":[]}"#)
        drainMainQueue()
        precondition(controller.sampleState(at: now) == .offline(lastOnlineAt: now))

        controller.setForeground(false)
        precondition(launcher.processes.last?.stops == 1)
        precondition(controller.lastSuccessfulSampleAt == nil)
        precondition(controller.sampleState(at: now) == .inactive)
        launcher.send(sensitive)
        drainMainQueue()
        precondition(controller.data?.activity == nil && controller.data?.live.isEmpty == true)
        controller.setForeground(true)
        precondition(launcher.launches == 2)
        launcher.finish(0)
        drainMainQueue()
        precondition(launcher.launches == 2)
        precondition(controller.streamProblem?.contains("已结束") == true)

        controller.refresh()
        precondition(launcher.launches == 3)
        let configB = URL(fileURLWithPath: "/tmp/b.yaml")
        controller.update(configURL: configB)
        precondition(launcher.launches == 4 && controller.data == nil)
        precondition(launcher.configs.last == configB.standardizedFileURL)
        controller.setVisible(false)
        precondition(launcher.processes.last?.stops == 1)
    }

    private static func testMapEmptyStates() {
        let cn = FlightPlace(id: "CN", name: "CN", countryCode: "CN", latitude: nil, longitude: nil)
        let us = FlightPlace(id: "US", name: "US", countryCode: "US", latitude: nil, longitude: nil)
        let sameCountry = FlightRoute(id: "same", chain: "DIRECT", target: cn, activeConnections: 1)
        let foreign = FlightRoute(id: "foreign", chain: "DIRECT", target: us, activeConnections: 1)
        let unknown = FlightRoute(id: "unknown", chain: "WARP-US", activeConnections: 1)

        let single = FlightMapEmptyState.resolve(routes: [sameCountry], origin: cn, showTargets: true,
                                                 live: true, online: true, geoNotice: nil)
        precondition(single == nil) // The local origin and destination can now be expanded on the anchor.
        precondition(FlightMapEmptyState.resolve(routes: [foreign], origin: cn, showTargets: true,
                                                 live: true, online: true, geoNotice: nil) == nil)

        let hidden = FlightMapEmptyState.resolve(routes: [foreign], origin: cn, showTargets: false,
                                                 live: true, online: true, geoNotice: nil)
        precondition(hidden?.title == "目标路线已隐藏")
        let hiddenWithoutOrigin = FlightMapEmptyState.resolve(routes: [foreign], origin: nil, showTargets: false,
                                                              live: true, online: true, geoNotice: nil)
        precondition(hiddenWithoutOrigin?.title == "显示目标并选择起点")
        let knownWithoutOrigin = FlightMapEmptyState.resolve(
            routes: [FlightRoute(id: "proxy", chain: "Proxy", entry: us, activeConnections: 1)],
            origin: nil, showTargets: true, live: true, online: true, geoNotice: nil)
        precondition(knownWithoutOrigin?.title == "选择示意起点")

        let missing = FlightMapEmptyState.resolve(routes: [unknown], origin: nil, showTargets: true,
                                                  live: true, online: true, geoNotice: nil)
        precondition(missing?.title == "缺少线路地区")
        precondition(missing?.detail.contains("flight_map.country_database") == true)
        precondition(missing?.detail.contains("flight_map.route_regions") == true)
        let notice = FlightMapEmptyState.resolve(routes: [unknown], origin: nil, showTargets: true,
                                                 live: true, online: true, geoNotice: "数据库路径无效，请检查设置。")
        precondition(notice?.detail == "数据库路径无效，请检查设置。")

        let historical = FlightMapEmptyState.resolve(routes: [unknown], origin: nil, showTargets: true,
                                                     live: false, online: true, geoNotice: "当前状态不应进入历史提示")
        precondition(historical?.detail.contains("已有汇总会继续显示地区未知") == true)
        precondition(historical?.detail.contains("新观测的路线可以定位") == true)
        precondition(historical?.detail.contains("当前状态不应进入历史提示") == false)

        let empty = FlightMapEmptyState.resolve(routes: [], origin: cn, showTargets: true,
                                                live: true, online: true, geoNotice: nil)
        precondition(empty?.title == "当前没有活跃连接")
    }

    private static func testObservedExitProjection() {
        let snapshot = #"""
        {"generatedAt":"2026-12-23T08:40:00Z","online":true,"preferredOriginID":"CN",
         "live":[
           {"id":"a","entry":{"id":"HK","name":"HK"},"observedExit":{"ip":"192.0.2.1","country":"US","at":"2026-12-23T08:30:00Z"}},
           {"id":"b","target":{"id":"US","name":"US"},"observedExit":{"ip":"2001:db8::2","country":"SG","at":"2026-12-23T08:30:00Z"}}],
         "activity":{"since":"2026-12-23T08:30:00Z","intervalSeconds":1,"coreMeter":false,
           "total":{"active":2,"observed":{"up":0,"down":4},"recent":{"up":0,"down":2}},"links":[],
           "connections":[
            {"id":"1","routeID":"a","destination":"api.example:443","rule":"RuleSet","bytes":{"up":0,"down":2},"recent":{"up":0,"down":1}},
            {"id":"2","routeID":"b","destination":"192.0.2.2:7844","rule":"Match","bytes":{"up":0,"down":2},"recent":{"up":0,"down":1}}]}}
        """#
        let data = try! FlightMapData.decodeLine(Data(snapshot.utf8))
        let api = data.connectionProjection(matching: FlightConnectionSearchQuery("api.example")).frame
        let matched = data.connectionProjection(matchOnly: true).frame
        precondition(api.live.count == 1 && api.live[0].mapGeography(showTargets: true) == "代理接入 HK → 观测出口 US")
        precondition(matched.live.count == 1 && matched.live[0].mapGeography(showTargets: true) == "观测出口 SG → 目标 US")
        precondition(matched.live[0].mapGeography(showTargets: false) == "观测出口 SG")
        precondition(FlightMapEmptyState.resolve(routes: matched.live, origin: data.origin(selectedID: nil),
                                                 showTargets: false, live: true, online: true, geoNotice: nil) == nil)
        let hk = api.live[0].entry
        let configured = FlightRoute(id: "configured", exit: hk)
        precondition(configured.mapGeography(showTargets: true) == "配置出口 HK")
        precondition(data.historicalOnly().live.isEmpty)
    }

    private static func testMapTrafficAndPicking() {
        let cn = FlightPlace(id: "CN", name: "CN", countryCode: "CN", latitude: nil, longitude: nil)
        let us = FlightPlace(id: "US", name: "US", countryCode: "US", latitude: nil, longitude: nil)
        func route(_ id: String, _ up: Int64, _ down: Int64, count: Int = 1) -> FlightRoute {
            FlightRoute(id: id, target: us, downloadBytes: 1_000_000, activeConnections: count, recent: FlightVolume(up: up, down: down))
        }
        let size = CGSize(width: 800, height: 520)
        func build(_ rows: [FlightRoute], _ interval: Double, at time: Double, previous: FlightMapScene? = nil) -> FlightMapScene {
            FlightMapScene(.init(routes: rows, origin: cn, showTargets: true, live: true, interval: interval,
                                 size: size, top: 44, bottom: 56), at: time, previous: previous)
        }
        let idle = route("idle", 0, 0, count: 90)
        let a = build([route("busy", 1024, 65536), idle], 1, at: 100)
        let busy = a.drawings.first(where: { $0.id == "busy" })!
        precondition(busy.width > a.drawings[0].width && busy.download.speed > busy.upload.speed && a.hasMovingTraffic)
        let b = build([route("busy", 2048, 131072, count: 30)], 2, at: 100.5, previous: a).drawings[0]
        precondition(b.width == busy.width && b.upload.speed == busy.upload.speed)
        precondition(abs(busy.upload.position(at: 100.5) - b.upload.position(at: 100.5)) < 0.0001)
        precondition(!build([idle], 1, at: 102).hasMovingTraffic)
        precondition(!build([route("baseline", 0, 0)], 0, at: 104).hasMovingTraffic)
        let curve = busy.legs[0].curves[0]
        var near = FlightProjection.quadraticPoint(0.24, start: curve.0, control: curve.1, end: curve.2)
        near.y += 4
        precondition(a.route(at: near, preferred: nil) == "busy" && a.route(at: near, preferred: "idle") == "idle")
        precondition(a.route(at: curve.2, preferred: nil) == "busy" && a.route(at: .zero, preferred: nil) == nil)
        testMapRolesAndRipples()
    }

    private static func testMapRolesAndRipples() {
        let cn = FlightPlace(id: "CN", name: "CN", countryCode: "CN", latitude: nil, longitude: nil)
        let us = FlightPlace(id: "US", name: "US", countryCode: "US", latitude: nil, longitude: nil)
        let sameCountry = FlightRoute(id: "same", entry: cn, exit: cn, target: us,
                                      recent: FlightVolume(up: 0, down: 0))
        let size = CGSize(width: 800, height: 520)
        func build(_ rows: [FlightRoute], interval: Double?, live: Bool = true,
                   previous: FlightMapScene? = nil) -> FlightMapScene {
            FlightMapScene(.init(routes: rows, origin: cn, showTargets: true, live: live, interval: interval,
                                 size: size, top: 44, bottom: 56), at: 100, previous: previous)
        }

        let cold = build([sameCountry], interval: 1)
        precondition(FlightRoleModel.hasLocalTopology(routes: [sameCountry], origin: cn, includeTarget: true))
        let cluster = cold.roleClusters.first { $0.id == "CN" }!
        precondition(cluster.roles == [.origin, .entry, .exit] && cluster.routeIDs == ["same"])
        precondition(cold.localRoleLinks.count == 2 && cold.newlyActivePlaceIDs.isEmpty)
        let anchor = CGPoint(x: cold.rect.minX + 2, y: cold.rect.minY + 2)
        let expanded = cluster.placements(anchor: anchor, inside: cold.rect, expanded: true)
        let positions = Array(expanded.values)
        precondition(positions.count == 3 && positions.valuesArePairwiseDistinct && positions.allSatisfy(cold.rect.contains))

        let silent = build([sameCountry], interval: 1, previous: cold)
        let activeRoute = FlightRoute(id: "same", entry: cn, exit: cn, target: us,
                                      recent: FlightVolume(up: 0, down: 4_096))
        let active = build([activeRoute], interval: 1, previous: silent)
        precondition(active.newlyActivePlaceIDs == ["CN", "US"])
        let stillActive = build([activeRoute], interval: 1, previous: active)
        precondition(stillActive.newlyActivePlaceIDs.isEmpty)

        // Place-level aggregation prevents another active route in the same
        // destination from retriggering the country's one-shot transition.
        let second = FlightRoute(id: "other", target: us, recent: FlightVolume(up: 8, down: 0))
        let aggregated = build([activeRoute, second], interval: 1, previous: active)
        precondition(aggregated.newlyActivePlaceIDs.isEmpty)

        let reconnect = build([activeRoute], interval: nil, previous: silent)
        let afterReconnect = build([activeRoute], interval: 1, previous: reconnect)
        precondition(reconnect.newlyActivePlaceIDs.isEmpty && afterReconnect.newlyActivePlaceIDs.isEmpty)
        let historical = build([activeRoute], interval: 1, live: false, previous: silent)
        precondition(historical.newlyActivePlaceIDs.isEmpty)

        var ripples = FlightRippleState()
        let usStart = ripples.begin(["US"], at: 10)
        precondition(usStart.count == 1 && ripples.starts == ["US": 10])
        precondition(ripples.begin([], at: 11).isEmpty && ripples.starts == ["US": 10])
        let sgStart = ripples.begin(["SG"], at: 11)
        precondition(sgStart.count == 1 && ripples.starts == ["US": 10, "SG": 11])
        precondition(ripples.begin(["US"], at: 11.2).isEmpty)
        ripples.remove("US", ifStartedAt: 9)
        precondition(ripples.starts["US"] == 10)
        ripples.remove("US", ifStartedAt: 10)
        precondition(ripples.starts == ["SG": 11])
        ripples.cancel()
        precondition(ripples.isEmpty)
    }

    private static func testFocusDetails() {
        let json = #"""
        {"online":true,"activity":{"since":"2026-11-30T00:00:00Z","intervalSeconds":2,"coreMeter":true,
        "total":{"active":6,"observed":{"up":20,"down":50},"recent":{"up":8,"down":30}},"links":[],"connections":[
        {"id":"a","routeID":"r","destination":"video.example:443","network":"TCP","rule":"GeoSite","ruleGroup":"video","recent":{"up":1,"down":8},"bytes":{"up":1,"down":10}},
        {"id":"b","routeID":"r","destination":"VIDEO.example:8443","network":"UDP","rule":"GeoSite","ruleGroup":"video","recent":{"up":3,"down":5},"bytes":{"up":1,"down":20}},
        {"id":"c","routeID":"r","destination":"[2001:db8::1]:53","recent":{"up":12,"down":0},"bytes":{"up":50,"down":0}},
        {"id":"d","routeID":"r","destination":"docs.example:443","recent":{"up":7,"down":0},"bytes":{"up":50,"down":0}},
        {"id":"e","routeID":"r","destination":"idle.example:80","recent":{"up":0,"down":0},"bytes":{"up":999,"down":999}},
        {"id":"f","routeID":"another","destination":"other.example:80","recent":{"up":400,"down":0},"bytes":{"up":400,"down":0}}]}}
        """#
        let info = try! FlightMapData.decodeLine(Data(json.utf8)).activity!.details["r"]!
        precondition(info.rules == ["GeoSite · video"])
        precondition(info.hosts.map(\.id) == ["video.example", "2001:db8::1", "docs.example"])
        let first = info.hosts[0]
        precondition(first.count == 2 && first.recent.up == 4 && first.recent.down == 13 && first.busiest.network == "TCP")
    }

    private static func drainMainQueue() {
        RunLoop.main.run(until: Date().addingTimeInterval(0.02))
    }
}

private extension Array where Element == CGPoint {
    var valuesArePairwiseDistinct: Bool {
        for left in indices {
            for right in indices where right > left {
                if abs(self[left].x - self[right].x) < 0.001 && abs(self[left].y - self[right].y) < 0.001 {
                    return false
                }
            }
        }
        return true
    }
}

private final class FakeProcess: FlightPanelProcess {
    private(set) var stops = 0
    func stop() { stops += 1 }
}

private final class FakeLauncher: FlightPanelLaunching {
    private(set) var launches = 0
    private(set) var configs: [URL?] = []
    private(set) var processes: [FakeProcess] = []
    private var receive: ((Data) -> Void)?
    private var finishHandler: ((Int32) -> Void)?

    func launch(reader: URL, configURL: URL?, receive: @escaping (Data) -> Void,
                failure: @escaping (Error) -> Void, finish: @escaping (Int32) -> Void) throws -> FlightPanelProcess {
        launches += 1
        configs.append(configURL)
        self.receive = receive
        finishHandler = finish
        let process = FakeProcess()
        processes.append(process)
        return process
    }

    func send(_ line: String) { receive?(Data(line.utf8)) }
    func finish(_ status: Int32) { finishHandler?(status) }
}

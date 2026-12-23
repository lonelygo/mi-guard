import Foundation

@MainActor
func testExitMap(in directory: URL, preferences: UserDefaults) throws {
    let now = Date(timeIntervalSince1970: 1_789_000_000)
    let old = now.addingTimeInterval(-2 * 86_400)
    let ip = "203.0.113.7"
    let v6 = "2001:db8:1234:5678:1234:1234:1234:1234"
    func node(_ name: String, _ address: String?, _ cf: String, _ google: String?, chain: String? = nil) -> ExitMapReport.Node {
        let trace = address.map {
            ExitReading(at: now, node: name, source: "survey", ip: $0, cf: cf, google: google, colo: "TPE",
                        reason: nil, traceAt: name == "A" ? old : now, entryIP: name == "A" ? "198.51.100.10" : nil,
                        entryCountry: name == "A" ? "HK" : nil)
        }
        return ExitMapReport.Node(name: name, chain: chain, groups: ["direct", "alias"], selected: ["direct"], trace: trace,
                                  lastAttempt: nil, measurement: .init(at: old, kind: "sweep", streams: 1, bytes: 4096,
                                                                      mbps: 14.5, delayMs: 175,
                                                                      entries: name == "A" ? [ProxyEntry(ip: "198.51.100.20", country: "JP", streams: 1)] : nil), changedAt: now)
    }
    let report = ExitMapReport(generatedAt: now, online: true, groups: nil,
        nodes: [node("A", ip, "US", "US"), node("B", ip, "US", "CN"), node("C", v6, "SG", nil),
                node("D", nil, "JP", nil), node("A", ip, "US", "IR", chain: "Tunnel")],
        changes: [], warnings: nil, probeBytes: 1024, remainingBytes: 1023, allowOverBudget: false)
    let all = ExitMapIndex(report: report, filter: ExitMapFilter())
    precondition(all.independent == 2 && all.observed == 3 && all.total == 4 && all.differences == 1)
    precondition(all.regions.map(\.id) == ["SG", "US"] && all.regions.last?.count == 1)
    precondition(all.addresses.last?.missing == true)
    precondition(!report.canSurvey(.init(name: "direct", current: "A", nodes: ["A"], chain: nil, expected: nil, surveyCount: 1)))
    let matches = ExitMapIndex(report: report, filter: ExitMapFilter(search: "b", mismatchesOnly: true))
    precondition(matches.selection?.nodes.map(\.name) == ["A", "B"])
    precondition(matches.selection?.entryCount == 1) // Pre-change measurement is visible but cannot explain the current exit.
    for term in ["198.51.100.10", "198.51.100.20", "HK", "JP"] {
        let found = ExitMapIndex(report: report, filter: ExitMapFilter(search: term))
        precondition(found.selection?.nodes.map(\.name) == ["A", "B"])
        precondition(found.selection?.nodes.first?.sameEntry == false)
    }
    precondition(matches.selection?.nodes.first?.stale(at: now) == true && matches.selection?.nodes.first?.beforeChange == true)
    let other = ExitMapIndex(report: report, filter: ExitMapFilter(group: "alias", country: "SG"))
    precondition(other.selection?.id == v6 && other.selection?.hasSelection == false && other.selection?.mismatch == false)
    let final = ExitMapIndex(report: report, filter: ExitMapFilter(final: true))
    precondition(final.total == 1 && final.selection?.google == "IR")
    testExitUSLocations()
    let east = ExitUSCity(name: "Reston", state: "VA", coordinate: .init(latitude: 39, longitude: -77.4))
    let midwest = ExitUSCity(name: "Chicago", state: "IL", coordinate: .init(latitude: 41.9, longitude: -87.6))
    let us = (1...4).map { node("v4-\($0)", ip, "US", "US") } + (1...4).map { node("v6-\($0)", v6, "US", "US") }
    let asia = ["TW", "SG", "HK", "JP"].enumerated().map { i, code in
        node("other-\(code)", "192.0.2.\(i)", code, "CN")
    }
    func map(_ nodes: [ExitMapReport.Node], _ scope: ExitMapFilter = .init()) -> ExitMapIndex {
        let fixture = ExitMapReport(generatedAt: now, online: false, groups: nil, nodes: nodes,
            changes: [], warnings: nil, probeBytes: 1024, remainingBytes: nil, allowOverBudget: false)
        return ExitMapIndex(report: fixture, filter: scope) { value in
            precondition(!value.hasPrefix("192.0.2."), "non-US IP was looked up")
            switch value {
            case ip, "203.0.113.8": return midwest
            case v6: return east
            default: return nil
            }
        }
    }
    let world = map(us + asia)
    precondition(!world.usDetail && world.independent == 6 && world.differences == 4)
    precondition(world.regions.map(\.id) == ["HK", "JP", "SG", "TW", "US/IL/Chicago", "US/VA/Reston"])
    precondition(world.regions.allSatisfy { $0.count == 1 })
    let chicago = world.regions.first { $0.city == midwest }!
    let virginia = world.regions.first { $0.city == east }!
    var scope = ExitMapFilter()
    scope.select(chicago)
    let focused = map(us + asia, scope)
    precondition(focused.usDetail && focused.independent == 2 && focused.observed == 8 && focused.total == 8)
    precondition(focused.differences == 0 && focused.selection?.id == ip && focused.selection?.nodes.count == 4)
    precondition(focused.regions.count == 2 && focused.selection?.colos == "TPE")
    scope.select(virginia)
    precondition(map(us + asia, scope).selection?.id == v6)
    scope.country = nil
    precondition(map(us + asia, scope).selection?.city == east && !map(us + asia, scope).usDetail)
    scope.select(focused.selection!)
    precondition(scope.country == "US" && scope.selectedIP == ip)
    for term in ["reston", "弗吉尼亚", "Reston, VA"] {
        let result = map(us + asia, .init(search: term))
        precondition(result.regions.count == 1 && result.selection?.city == east && result.total == 4)
    }
    let shared = map(us + [node("another", "203.0.113.8", "US", "CN")])
    let combined = shared.regions.first { $0.city == midwest }!
    precondition(combined.count == 2 && combined.mismatch && shared.independent == 3)
    let partial = map(us + [node("unknown", "203.0.113.9", "US", "US")])
    precondition(partial.missingCities == 1 && partial.independent == 3 && partial.regions.count == 2)
    let conflict = map(us + [node("conflict", ip, "SG", "SG")])
    precondition(conflict.regions.count == 1 && conflict.regions.first?.city == east)
    let chain = map(us + [node("different", "203.0.113.8", "US", "IR", chain: "final")], .init(final: true))
    precondition(chain.regions.count == 1 && chain.selection?.id == "203.0.113.8" && chain.differences == 1)
    for size in [CGSize(width: 610, height: 129), CGSize(width: 610, height: 155),
                 CGSize(width: 880, height: 312), CGSize(width: 1220, height: 625)] {
        let wide = ExitRegionLayout(regions: world.regions, size: size)
        let local = ExitRegionLayout(regions: focused.regions, size: size)
        precondition(!wide.usDetail && local.usDetail && local.world.width > wide.world.width)
        for layout in [wide, local] {
            let labels = layout.markers.compactMap(\.labelRect)
            precondition(labels.count == layout.markers.count, "missing label at \(size)")
            let west = layout.markers.first { $0.region.city == midwest }!.point
            let eastPoint = layout.markers.first { $0.region.city == east }!.point
            precondition(west.x < eastPoint.x && west.y < eastPoint.y)
            for (i, rect) in labels.enumerated() {
                precondition(CGRect(origin: .zero, size: size).contains(rect))
                precondition(!labels.prefix(i).contains(where: rect.intersects))
                precondition(!layout.markers.contains { rect.contains($0.point) })
            }
        }
    }
    var filter = ExitMapFilter()
    filter.locate(.init(id: "old", before: ip, after: "203.0.113.", at: old, chain: nil, members: []))
    precondition(ExitMapIndex(report: report, filter: filter).selection == nil)
    let regions = ["SG", "JP", "TW", "US", "KR", "HK"].map { ExitMapIndex.Region(id: $0, count: 2, mismatch: false) }
    for size in [CGSize(width: 610, height: 155), CGSize(width: 880, height: 312), CGSize(width: 1220, height: 625)] {
        let layout = ExitRegionLayout(regions: regions, size: size)
        let labels = layout.markers.compactMap(\.caption).map { CGRect(x: $0.x - 36, y: $0.y - 12.5, width: 72, height: 25) }
        precondition(labels.count == regions.count)
        for (i, rect) in labels.enumerated() {
            precondition(CGRect(origin: .zero, size: size).contains(rect))
            precondition(!labels.prefix(i).contains(where: rect.intersects))
            precondition(!layout.markers.contains { rect.contains($0.point) })
        }
    }
    let inbox = NotificationInboxStore(fileURL: directory.appendingPathComponent("exit-inbox.json"))
    let controller = DashboardController(reader: URL(fileURLWithPath: "/usr/bin/false"),
                                         preferences: preferences, notificationInbox: inbox)
    let record = NotificationRecord(id: "alert", kind: "exit", title: "IP", body: "Changed", decisionID: "ip-123")
    try inbox.upsert(record)
    controller.focusNotification("alert")
    precondition(controller.showExitMap && controller.section == .flights && controller.requestedExitID == "ip-123")
    precondition(controller.requestedDecisionID == nil && controller.selectedNotificationID == record.id)
    controller.section = .overview
    controller.requestedExitID = nil
    controller.focusNotification(record)
    precondition(controller.section == .flights && controller.requestedExitID == "ip-123")
    let json = #"""
        {"running":true,"jobs":[
        {"kind":"heartbeat","group":"US","state":"ok","at":"2026-12-20T10:12:39Z"},
        {"kind":"google","group":"US","state":"budget","shortfall":7702,"overdue":true},
        {"kind":"google","group":"front","chain":"US-WARP","country":"CN","expected":"US","state":"mismatch"}]}
        """#
    let monitor = try DashboardSnapshot.decoder.decode(DashboardMonitor.self, from: Data(json.utf8))
    precondition(monitor.summary.contains("心跳 1/1") && monitor.summary.contains("额度不足") &&
                 monitor.summary.contains("逾期") && monitor.summary.contains("1 条地区异常"))
    precondition(monitor.jobs[1].shortfall == 7702 && monitor.jobs[2].title == "Google 链尾")
    print("Exit map grouping, unknown addresses, exact notification links, marker layout and monitor states passed")
}

private func testExitUSLocations() {
    // Known boundaries in the bundled December 2026 data, queried offline.
    precondition(ExitUSState.all.count == 51 && ExitUSState.all["IL"]?.rings.isEmpty == false)
    let v4 = ExitUSCity.lookup("1.32.233.0")
    precondition(v4?.title == "Ashburn, VA" && v4?.coordinate.isValid == true)
    precondition(ExitUSCity.lookup("::ffff:1.32.233.255") == v4)
    let v6 = ExitUSCity.lookup("2600:1:1::")
    precondition(v6?.title == "Overland Park, KS")
    precondition(ExitUSCity.lookup("2600:1:1:ffff:ffff:ffff:ffff:ffff") == v6)
    precondition(ExitUSCity.lookup("2600:1:2::")?.state == "OH")
    // The December source labels 54.135.9.0 Wisconsin, but places it in London.
    // It must remain a gap, never inherited from an adjacent range.
    for address in ["54.135.9.0", "1.32.232.255", "1.32.234.0", "invalid", "1.32.233.0\0evil", "::1", "2001:db8::1", "192.0.2.3"] {
        precondition(ExitUSCity.lookup(address) == nil, address)
    }
    precondition(ExitUSIndex(Data()) == nil && ExitUSIndex(Data("USC1xxxxxxxx".utf8)) == nil)
    print("Offline US IP lookup, geographic scope, city grouping, marker selection and compact layouts passed")
}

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
                        reason: nil, traceAt: name == "A" ? old : now)
        }
        return ExitMapReport.Node(name: name, chain: chain, groups: ["direct", "alias"], selected: ["direct"], trace: trace,
                                  lastAttempt: nil, measurement: .init(at: old, kind: "sweep", streams: 1, bytes: 4096,
                                                                      mbps: 14.5, delayMs: 175), changedAt: now)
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
    precondition(matches.selection?.nodes.first?.stale(at: now) == true && matches.selection?.nodes.first?.beforeChange == true)
    let other = ExitMapIndex(report: report, filter: ExitMapFilter(group: "alias", country: "SG"))
    precondition(other.selection?.id == v6 && other.selection?.hasSelection == false && other.selection?.mismatch == false)
    let final = ExitMapIndex(report: report, filter: ExitMapFilter(final: true))
    precondition(final.total == 1 && final.selection?.google == "IR")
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

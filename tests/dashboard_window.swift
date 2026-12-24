import AppKit
import SwiftUI
import UserNotifications

@main
@MainActor
private struct DashboardWindowTests {
    static func main() async throws {
        let args = CommandLine.arguments
        precondition(args.count == 2 || args.count == 3, "usage: dashboard-window-tests READER [PREVIEW_DIRECTORY]")
        let temp = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: temp, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: temp) }
        let suite = "com.lonelygo.mi-guard.test.\(UUID().uuidString)"
        let preferences = UserDefaults(suiteName: suite)!
        defer { preferences.removePersistentDomain(forName: suite) }
        try testExitMap(in: temp, preferences: preferences)
        try await testExitInspectorController()
        try await testStabilityNavigation(in: temp, preferences: preferences)
        precondition(FlightAppearanceChoice.stored(in: preferences) == .automatic)
        precondition(FlightAppearanceChoice.automatic.usesDracula(colorScheme: .dark))
        precondition(!FlightAppearanceChoice.automatic.usesDracula(colorScheme: .light))
        precondition(FlightAppearanceChoice.dracula.usesDracula(colorScheme: .light))
        precondition(!FlightAppearanceChoice.native.usesDracula(colorScheme: .dark))
        try testDecisionEvidencePresentation()
        let config = try writeExample(in: temp)
        try testTransientNotificationFocus(in: temp, reader: URL(fileURLWithPath: args[1]),
                                           preferences: preferences)
        let empty = temp.appendingPathComponent("second config.yaml")
        try "history: {file: empty.json}\ngroups: []\n".write(to: empty, atomically: true, encoding: .utf8)
        let inbox = NotificationInboxStore(fileURL: temp.appendingPathComponent("notifications.json"))
        try inbox.upsert(NotificationRecord(
            id: "fixture-switch-notification", kind: "switch", title: "美西优选 已切换",
            body: "链路故障恢复：洛杉矶 · LA 02 → 洛杉矶 · LA 01",
            deliveredAt: Date(), configPath: config.path, decisionID: "fixture-switch"
        ))
        let egressLoader = ExitProbeLoaderFixture()
        let controller = DashboardController(reader: URL(fileURLWithPath: args[1]), preferences: preferences,
                                             notificationInbox: inbox,
                                             exitInspector: ExitInspectorController(loader: egressLoader))
        defer { controller.stop() }
        precondition(controller.notificationRecords.map(\.id) == ["fixture-switch-notification"])
        controller.focusNotification("fixture-switch-notification")
        precondition(controller.section == .notifications
                     && controller.selectedNotificationID == "fixture-switch-notification")
        precondition(!controller.loading && controller.snapshot == nil)
        controller.section = .overview
        controller.useConfig(config, remember: true)
        try await waitForRead(controller)
        let first = try requireSnapshot(controller)
        precondition(first.samples.count > 30 && first.groups.count == 4 && first.pendingBytes == 16_777_216)
        precondition(first.groups[1].memberGoogle?.observedCountry == "US" && first.groups[1].finalGoogle?.observedCountry == "CN")
        precondition(first.groups[2].expectedCountry == "SG" && first.groups[2].memberGoogle?.observedCountry == "SG")
        precondition(Set(first.samples.map(\.streams)) == [1, 4])
        precondition(first.samples.contains { !$0.successful })
        // The App talks to the bundled CLI. This offline test uses a temporary
        // configuration with a space in its path and no reachable controller.
        let source = ExitProbeSource(readerURL: controller.readerURL, configURL: config)
        for mode in ["pause", "resume"] {
            let row = first.groups[0]
            var completed = false
            controller.exitInspector.setControl(row, source: source, mode: mode) { completed = true }
            for _ in 0..<250 {
                if completed { break }
                try await Task.sleep(nanoseconds: 20_000_000)
            }
            precondition(completed && controller.exitInspector.controlError == nil)
            controller.refresh()
            try await waitForRead(controller)
            let updated = try requireSnapshot(controller)
            precondition(updated.groups[0].control?.mode == (mode == "pause" ? "pause" : nil))
            precondition(updated.groups[1].control == nil && updated.samples.count == first.samples.count)
        }
        let history = DashboardHistory(first.samples)
        let allTime = Date.distantPast...Date.distantFuture
        let four = history.preferred.first { $0.profile.streams == 4 }!
        let known = DashboardComparison(history: history, focus: four, domain: allTime)
        precondition(known.comparable && known.rows.count == 2 && known.rows.allSatisfy { $0.series.profile == four.profile })
        precondition(!history.routes.contains { $0.name == "香港 · HK 03" })

        // Keep the last good view on a read error, clear it immediately when changing sources.
        let ledger = temp.appendingPathComponent("history.json")
        let good = try Data(contentsOf: ledger)
        try Data("broken json".utf8).write(to: ledger, options: .atomic)
        controller.refresh()
        try await waitForRead(controller)
        precondition(controller.problem != nil && controller.snapshot?.samples.count == first.samples.count)
        try good.write(to: ledger, options: .atomic)
        controller.refresh()
        controller.useConfig(empty, remember: false)
        precondition(controller.snapshot == nil)
        try await waitForRead(controller)
        let blank = try requireSnapshot(controller)
        precondition(blank.samples.isEmpty && blank.usedBytes == 0)
        precondition(!FileManager.default.fileExists(atPath: temp.appendingPathComponent("empty.json").path))
        precondition(controller.appearanceChoice == .automatic)
        controller.setAppearance(.dracula)
        precondition(preferences.string(forKey: FlightAppearanceChoice.preferenceKey) == FlightAppearanceChoice.dracula.rawValue)
        let resumed = DashboardController(reader: URL(fileURLWithPath: args[1]), preferences: preferences,
                                          notificationInbox: inbox)
        precondition(resumed.configURL == config.standardizedFileURL)
        precondition(resumed.appearanceChoice == .dracula)
        controller.setAppearance(.automatic)
        if args.count == 3 {
            let directory = URL(fileURLWithPath: args[2], isDirectory: true)
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
            try await render(controller, config: config, inbox: inbox, egressLoader: egressLoader, into: directory)
        }
        print("Dashboard source, refresh and offline history tests passed")
    }

    private static func testStabilityNavigation(in directory: URL, preferences: UserDefaults) async throws {
        let reader = directory.appendingPathComponent("round-reader")
        let fixture = """
        #!/bin/sh
        case "$1" in
        scoreboard)
          cat <<'BOARD'
        {"from":"2026-12-23T00:00:00Z","until":"2026-12-24T00:00:00Z","groups":[
          {"name":"General","path":"direct","current":"","chain":"","target":"","live":true,"canSurvey":false,
           "recentIPs":0,"matchingIPs":0,"switches":0,"same":0,"changed":0,"unverified":0,"drifts":0,"nodes":[],"addresses":[]},
          {"name":"Stable","path":"direct","current":"n","chain":"","target":"","live":true,"canSurvey":false,
           "recentIPs":0,"matchingIPs":0,"switches":0,"same":0,"changed":0,"unverified":0,"drifts":0,"addresses":[],
           "nodes":[{"name":"n","status":"unknown","present":true,"probeOnly":true,"matched":0,"mismatched":0,
             "unknown":0,"unpaired":0,"compared":0,"different":0,"changes":0,"cfChanges":0,"streak":0,"days":0,
             "related":[],"pulses":0,"pulseFailures":0,"pulseMs":0,"sweeps":0,"sweepFailures":0,"mbps":0,"delayMs":0,
             "review":{"routeID":"idle-verify","state":"recovered","lastAt":"2026-12-23T10:03:00Z","streak":3}}]}
        ]}
        BOARD
          ;;
        stability)
          [ "$2 $3 $4 $5 $6 $7" = "--probe --report -g Stable --ping-interval 0s" ] || exit 8
          echo "notification delivered" >&2
          echo '{"readings":[{"at":"2026-12-23T10:01:00Z","kind":"idle","group":"Stable","node":"n","roundID":"manual","target":"example.test","outcome":"ok","idleMs":75550,"requestedMs":75000}]}'
          ;;
        *) exit 9;;
        esac
        """
        try fixture.write(to: reader, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: reader.path)
        let inbox = NotificationInboxStore(fileURL: directory.appendingPathComponent("idle-inbox.json"))
        let controller = DashboardController(reader: reader, preferences: preferences, notificationInbox: inbox)
        let scores = controller.scores
        func waitForScores() async throws {
            for _ in 0..<250 {
                if !scores.loading, scores.board != nil, scores.errorText == nil { return }
                try await Task.sleep(nanoseconds: 20_000_000)
            }
            throw HelperError(scores.errorText ?? "missing scoreboard")
        }
        scores.open(ExitProbeSource(readerURL: reader, configURL: nil))
        try await waitForScores()
        let general = scores.board!.groups[0]
        let stable = scores.board!.groups[1]
        scores.selectGroup(stable.id)
        scores.testStability(stable, ping: 0)
        try await waitForScores()
        precondition(scores.tab == .stability && scores.manualRound?.id == "manual" && scores.scope == .latest)
        precondition(!scores.testing && !scores.surveying && scores.report == nil)
        scores.selectGroup(general.id)
        precondition(scores.manualRound == nil && scores.groupID == general.id)
        controller.focusNotification(NotificationRecord(kind: "stability", title: "ready", body: "review", decisionID: "idle-verify"))
        try await waitForScores()
        precondition(controller.section == .scores && scores.groupID == stable.id && scores.focusedRouteID == "idle-verify")
        scores.changeWindow(1)
        try await waitForScores()
        precondition(scores.tab == .stability && scores.scope == .period && scores.groupID == stable.id)
        scores.reset()
        precondition(scores.tab == .nodes && scores.focusedRouteID == nil && scores.manualRound == nil)
    }

    private static func testDecisionEvidencePresentation() throws {
        let legacyJSON = #"""
        {
          "id":"legacy-recovery","at":"2026-11-20T08:00:00Z","source":"daemon",
          "group":"warp","before":"a","after":"g","action":"switched","trigger":"hardFailure",
          "candidates":[
            {"node":"a","kind":"recovery","mbps":18,"rank":1},
            {"node":"g","kind":"recovery","mbps":12,"rank":7,"selected":true}
          ]
        }
        """#.data(using: .utf8)!
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .iso8601
        let legacy = try decoder.decode(DecisionRecord.self, from: legacyJSON)
        precondition(DecisionEvidencePresentation.legacyRecoverySummary(legacy) ==
                     "采用排序 #7。此旧记录未保存逐候选在线验证结果，无法还原排序 #1–#6 的具体失败阶段。")
        precondition(legacy.evidence.allSatisfy {
            DecisionEvidencePresentation.validationLabel($0, recovery: true) == "在线验证结果未记录（旧记录）"
        })
        precondition(DecisionEvidencePresentation.displayOrder(legacy.evidence).map(\.rank) == [1, 7])

        let orderedJSON = #"""
        {
          "id":"ordered-recovery","at":"2026-11-25T08:00:00Z","source":"daemon",
          "group":"warp","before":"a","after":"a","action":"switched","trigger":"hardFailure",
          "candidates":[
            {"node":"a","rank":1,"validationOrder":3,"validation":"fallbackRegionMismatch","selected":true},
            {"node":"b","rank":2,"validationOrder":1,"validation":"regionMismatch"},
            {"node":"c","rank":3,"validationOrder":2,"validation":"regionProbeFailed"},
            {"node":"d","rank":4,"validation":"notReached"}
          ]
        }
        """#.data(using: .utf8)!
        let ordered = try decoder.decode(DecisionRecord.self, from: orderedJSON)
        precondition(DecisionEvidencePresentation.displayOrder(ordered.evidence).map(\.node) == ["b", "c", "a", "d"])
        let recoveryReliability = DecisionEvidencePresentation.strategyReliability(failures: 2, attempts: 9, recovery: true)
        precondition(recoveryReliability == "排序可靠性失败 2/9（截至参考样本）" && !recoveryReliability.contains("本轮"))
        precondition(DecisionEvidencePresentation.strategyReliability(failures: 1, attempts: 4, recovery: false).contains("本轮"))

        let latencyJSON = #"{"id":"latency","at":"2026-11-25T08:00:00Z","source":"manual","group":"warp","action":"kept","latencyFactor":1.5,"candidates":[{"node":"slow","latencyMS":975,"validation":"latencyAboveLimit"},{"node":"unknown","validation":"latencyUnknown"}]}"#.data(using: .utf8)!
        let latency = try decoder.decode(DecisionRecord.self, from: latencyJSON)
        precondition(latency.latencyFactor == 1.5 && latency.latencyThresholdMS == nil)
        precondition(DecisionEvidencePresentation.validationLabel(latency.evidence[0], recovery: false)?.contains("抖动阈值") == true)
        precondition(DecisionEvidencePresentation.validationLabel(latency.evidence[1], recovery: false)?.contains("缺少有效") == true)

        let countryJSON = #"""
        {
          "id":"region","at":"2026-12-15T10:00:00Z","source":"daemon",
          "group":"direct","action":"switched","trigger":"countryRecovery","expectedCountry":"SG",
          "currentGoogle":{"at":"2026-12-15T09:59:59Z","country":"CN","status":"observed"},
          "candidates":[
            {"node":"a","validation":"countryMismatch","google":{"at":"2026-12-15T10:00:01Z","status":"observed","country":"IR"}},
            {"node":"b","validation":"countryUnknown","google":{"at":"2026-12-15T10:00:02Z","status":"unknown","reason":"timeout"}},
            {"node":"c","validation":"passed","google":{"at":"2026-12-15T10:00:03Z","status":"observed","country":"SG"}}
          ]
        }
        """#.data(using: .utf8)!
        let country = try decoder.decode(DecisionRecord.self, from: countryJSON)
        precondition(country.expectedCountry == "SG" && country.currentGoogle?.observedCountry == "CN")
        let labels = country.evidence.compactMap { DecisionEvidencePresentation.validationLabel($0, recovery: false) }
        precondition(labels == ["Google IR · 地区不符，已跳过", "Google 无法确认 · 请求超时", "Google SG · 在线验证通过"])
    }

    private static func testExitInspectorController() async throws {
        let loader = ExitProbeLoaderFixture()
        let controller = ExitInspectorController(loader: loader)
        let source = ExitProbeSource(readerURL: URL(fileURLWithPath: "/private/tmp/mi guard"),
                                     configURL: URL(fileURLWithPath: "/private/tmp/guard config.yaml"))
        precondition(ExitProbeCommand.inventoryArguments(source: source) ==
                     ["egress", "-c", "/private/tmp/guard config.yaml", "--list"])
        let direct = ExitProbeRequest(source: source, group: "美国节点", chain: "", node: "US2")
        precondition(ExitProbeCommand.observationArguments(request: direct) ==
                     ["egress", "-c", "/private/tmp/guard config.yaml", "-g", "美国节点", "--node", "US2"])
        let chained = ExitProbeRequest(source: source, group: "WARP-US", chain: "US-WARP", node: nil)
        precondition(ExitProbeCommand.observationArguments(request: chained) ==
                     ["egress", "-c", "/private/tmp/guard config.yaml", "-g", "WARP-US"])
        let currentChain = ExitProbeRequest(source: source, group: "WARP-US", chain: "US-WARP", node: nil,
                                            includeGoogleCountry: true)
        let currentDirect = ExitProbeRequest(source: source, group: "美国节点", chain: "", node: nil,
                                             includeGoogleCountry: true)
        precondition(ExitProbeCommand.observationArguments(request: currentChain) ==
                     ["egress", "-c", "/private/tmp/guard config.yaml", "-g", "WARP-US", "--google-country"])
        precondition(ExitProbeCommand.observationArguments(request: currentDirect) ==
                     ["egress", "-c", "/private/tmp/guard config.yaml", "-g", "美国节点", "--google-country"])
        var pinned = direct
        pinned.includeGoogleCountry = true
        precondition(ExitProbeCommand.observationArguments(request: pinned) ==
                     ExitProbeCommand.observationArguments(request: direct))
        let inventoryWire = #"{"groups":[{"name":"WARP-SG","chain":"SG-WARP","node":"SG3","nodes":[],"issue":"fixed-listener-required"},{"name":"美国节点","chain":"","node":"US1","nodes":["US1"]}]}"#
        let decodedInventory = try DashboardSnapshot.decoder.decode(ExitProbeInventory.self, from: Data(inventoryWire.utf8))
        precondition(decodedInventory.groups[0].issue == "fixed-listener-required")
        precondition(decodedInventory.groups[1].issue == nil)
        precondition(ExitProbeIssuePresentation.message(issue: "fixed-listener-required", chain: "SG-WARP") ==
                     "要查询这条链，请在 Mihomo 的 listeners 中添加本机 mixed 监听，并将 proxy 设为『SG-WARP』。")
        precondition(ExitProbeIssuePresentation.message(issue: "route-unavailable", chain: "SG-WARP")?.contains("当前路径") == true)
        precondition(ExitProbeIssuePresentation.canProbe(issue: nil))
        precondition(!ExitProbeIssuePresentation.canProbe(issue: "fixed-listener-required"))

        controller.loadInventory(source)
        precondition(controller.inventoryLoading && loader.inventorySources == [source])
        loader.completeInventory(.success(ExitProbeInventory(groups: [
            ExitProbeGroup(name: "美国节点", chain: "", node: "US1", nodes: ["US1", "US2"]),
            ExitProbeGroup(name: "WARP-US", chain: "US-WARP", node: "US1", nodes: [])
        ])))
        try await Task.sleep(nanoseconds: 20_000_000)
        precondition(controller.inventory?.groups.count == 2 && !controller.inventoryLoading)

        controller.observe(direct)
        loader.completeObservation(.success(ExitObservation(
            at: Date(timeIntervalSince1970: 10), group: "美国节点", chain: nil, node: "US2",
            ip: "198.51.100.2", country: "US", colo: "LAX", warp: "off"
        )))
        try await Task.sleep(nanoseconds: 20_000_000)
        precondition(controller.observation(for: direct)?.ip == "198.51.100.2")

        controller.observe(chained)
        loader.completeObservation(.success(ExitObservation(
            at: Date(timeIntervalSince1970: 20), group: "WARP-US", chain: "US-WARP", node: "other",
            ip: "203.0.113.2", country: "US", colo: nil, warp: "on"
        )))
        try await Task.sleep(nanoseconds: 20_000_000)
        precondition(controller.observation(for: chained)?.ip == "203.0.113.2")
        let historyTime = Date(timeIntervalSince1970: 30)
        let switched = LedgerGroup(name: "WARP-US", chain: "US-WARP", configured: true, node: "US1",
                                   since: historyTime, lastSeen: historyTime, guardSelected: true,
                                   longestNode: "US1", longestSeconds: 1)
        let stale = ExitObservation(at: Date(timeIntervalSince1970: 20), group: "WARP-US", chain: "US-WARP",
                                    node: "other", ip: "203.0.113.2", country: "US", colo: nil, warp: "on")
        let fresh = ExitObservation(at: Date(timeIntervalSince1970: 40), group: "WARP-US", chain: "US-WARP",
                                    node: "other", ip: "203.0.113.3", country: "US", colo: nil, warp: "on")
        precondition(ExitObservationPresentation.active(stale, for: switched) == nil)
        precondition(ExitObservationPresentation.active(fresh, for: switched)?.ip == "203.0.113.3")
        precondition(ExitObservationPresentation.nodeLabel(chain: "US-WARP") == "观测时前置")
        precondition(ExitObservationPresentation.nodeLabel(chain: "") == "实测节点")

        let stored = ExitObservation(at: Date(timeIntervalSince1970: 35), group: "WARP-US", chain: "US-WARP",
                                     node: "US1", ip: "203.0.113.35", country: "US", colo: nil, warp: "on")
        let olderManual = ExitObservation(at: Date(timeIntervalSince1970: 34), group: "WARP-US", chain: "US-WARP",
                                          node: "US1", ip: "203.0.113.34", country: "US", colo: nil, warp: "on")
        let newerManual = ExitObservation(at: Date(timeIntervalSince1970: 36), group: "WARP-US", chain: "US-WARP",
                                          node: "US1", ip: "203.0.113.36", country: "US", colo: nil, warp: "on")
        precondition(ExitObservationPresentation.detail(active: olderManual, stored: stored, for: switched)?.ip == "203.0.113.35")
        precondition(ExitObservationPresentation.detail(active: newerManual, stored: stored, for: switched)?.ip == "203.0.113.36")
        precondition(ExitObservationPresentation.compact(active: olderManual, stored: stored, for: switched)?.ip == "203.0.113.35")
        precondition(ExitObservationPresentation.compact(active: newerManual, stored: stored, for: switched)?.ip == "203.0.113.36")
        precondition(ExitObservationPresentation.compact(active: fresh, stored: stored, for: switched)?.ip == "203.0.113.35")
        precondition(ExitObservationPresentation.detail(active: fresh, stored: stored, for: switched)?.ip == "203.0.113.3")
        precondition(ExitObservationPresentation.compact(active: fresh, stored: nil, for: switched) == nil)

        var checked = stored
        checked.google = GoogleRegionObservation(at: stored.at, country: "CN", status: "observed")
        precondition(ExitObservationPresentation.googleCountryLabel(stored) == "尚未查询")
        precondition(ExitObservationPresentation.googleCountryLabel(checked) == "CN")
        precondition(ExitObservationPresentation.countriesDisagree(checked))
        precondition(!ExitObservationPresentation.countriesDisagree(stored))
        precondition(ExitObservationPresentation.detail(active: newerManual, stored: checked, for: switched)?.google == nil)
        let newNodeSameIP = ExitObservation(at: fresh.at, group: checked.group, chain: checked.chain,
                                            node: fresh.node, ip: checked.ip, country: "US", colo: "LAX", warp: "on")
        precondition(ExitObservationPresentation.detail(active: newNodeSameIP, stored: checked, for: switched)?.google == nil)

        var unknownCountry = checked
        unknownCountry.google = GoogleRegionObservation(at: newerManual.at, country: nil, status: "unknown")
        precondition(ExitObservationPresentation.googleCountryLabel(unknownCountry) == "无法确认")
        precondition(!ExitObservationPresentation.countriesDisagree(unknownCountry))
        unknownCountry.google?.reason = "rate_limited"
        precondition(ExitObservationPresentation.googleCountryLabel(unknownCountry) == "无法确认 · Google 限流")
        let refreshedTrace = ExitObservation(at: newerManual.at, group: checked.group, chain: checked.chain,
                                             node: checked.node, ip: checked.ip, country: "US", colo: "LAX", warp: "on")
        let latestTrace = ExitObservationPresentation.detail(active: checked, stored: refreshedTrace, for: switched)
        precondition(latestTrace == refreshedTrace && latestTrace?.google == nil)
        precondition(ExitObservationPresentation.detail(active: checked, stored: stored, for: switched) == stored)

        controller.observe(currentChain)
        loader.completeObservation(.success(checked))
        try await Task.sleep(nanoseconds: 20_000_000)
        precondition(controller.observation(for: currentChain)?.google == checked.google)
        precondition(controller.observation(for: chained)?.google == nil)

        controller.observe(direct)
        loader.completeObservation(.success(ExitObservation(
            at: Date(), group: "美国节点", chain: nil, node: "US3",
            ip: "192.0.2.3", country: "US", colo: nil, warp: nil
        )))
        try await Task.sleep(nanoseconds: 20_000_000)
        precondition(controller.observation(for: direct) == nil)
        precondition(controller.error(for: direct)?.contains("其他线路或节点") == true)

        controller.observe(chained)
        let pending = loader.observationTokens.last!
        controller.reset()
        precondition(pending.cancelled && controller.inventory == nil && controller.loadingRequest == nil)
        loader.completeObservation(.success(ExitObservation(
            at: Date(), group: "WARP-US", chain: "US-WARP", node: "US1",
            ip: "192.0.2.4", country: "US", colo: nil, warp: "on"
        )))
        try await Task.sleep(nanoseconds: 20_000_000)
        precondition(controller.observation(for: chained) == nil)
    }

    private static func testTransientNotificationFocus(in directory: URL, reader: URL,
                                                       preferences: UserDefaults) throws {
        let fullStore = NotificationInboxStore(fileURL: directory.appendingPathComponent("full-notifications.json"))
        for index in 0..<NotificationInboxStore.retentionLimit {
            try fullStore.upsert(NotificationRecord(
                id: "recent-\(index)", kind: "summary", title: "扫描", body: "\(index)",
                deliveredAt: Date(timeIntervalSince1970: TimeInterval(10_000 + index))
            ))
        }
        let controller = DashboardController(reader: reader, preferences: preferences, notificationInbox: fullStore)
        let oldClick = NotificationRecord(id: "old-click", kind: "switch", title: "旧横幅", body: "仍应显示",
                                          deliveredAt: Date(timeIntervalSince1970: 1), decisionID: "old-decision")
        controller.observeNotification(oldClick, select: true)
        precondition(controller.notificationRecords.count == NotificationInboxStore.retentionLimit)
        precondition(controller.notificationRecords.contains { $0.id == "old-click" })
        precondition(controller.selectedNotificationID == "old-click" && controller.section == .notifications)

        let blockedParent = directory.appendingPathComponent("notification-storage-blocker")
        try Data("block".utf8).write(to: blockedParent)
        let blockedStore = NotificationInboxStore(fileURL: blockedParent.appendingPathComponent("notifications.json"))
        let fallback = DashboardController(reader: reader, preferences: preferences, notificationInbox: blockedStore)
        fallback.observeNotification(oldClick, select: true)
        precondition(fallback.notificationProblem != nil)
        precondition(fallback.notificationRecords == [oldClick] && fallback.selectedNotificationID == oldClick.id)
    }

    private static func waitForRead(_ controller: DashboardController) async throws {
        for _ in 0..<250 {
            if !controller.loading { return }
            try await Task.sleep(nanoseconds: 20_000_000)
        }
        throw HelperError("dashboard history reader timed out")
    }

    private static func requireSnapshot(_ controller: DashboardController) throws -> DashboardSnapshot {
        guard let snapshot = controller.snapshot, controller.problem == nil else {
            throw HelperError(controller.problem ?? "dashboard snapshot is missing")
        }
        return snapshot
    }

    private static func writeExample(in directory: URL) throws -> URL {
        let config = directory.appendingPathComponent("example config.yaml")
        try """
        mihomo: {controller: "http://127.0.0.1:1", config_path: missing.yaml, test_group: bench}
        history: {file: history.json}
        selection:
          google_country: {美西优选: US, 亚洲直出: SG, 美国直出: US}
        groups:
          - {name: 亚太优选, mode: selector}
          - {name: 美西优选, chain: 美西出口}
          - {name: 亚洲直出, mode: selector}
          - {name: 美国直出, mode: selector}
        """.write(to: config, atomically: true, encoding: .utf8)
        let now = Date()
        let fmt = ISO8601DateFormatter()
        fmt.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        fmt.timeZone = .current // the on-disk billing day starts at local midnight
        func ago(_ hours: Double) -> String { fmt.string(from: now.addingTimeInterval(-3600 * hours)) }
        let start = Calendar.current.dateInterval(of: .month, for: now)!.start
        let nodes = ["东京 · Tokyo 01", "新加坡 · SG 02", "洛杉矶 · LA 01", "香港 · HK 03"]
        let profile = String(repeating: "a", count: 64)
        var samples: [[String: Any]] = []
        for i in 0..<21 {
            for (n, node) in nodes.enumerated() {
                let speed = 78.0 + 15 * sin(Double(i) * 0.78 + Double(n)) + Double(n * 8 + i)
                let failed = i == 11 && n == 0
                let legacy = n == 3
                let single = n == 1
                let total = single || legacy ? 4_194_304 : 16_777_216
                samples.append([
                    "time": ago(Double(20 - i) * 4.4 + Double(n) * 0.15 + 0.2),
                    "node": node, "provider": n < 2 ? "订阅 A" : "订阅 B",
                    "kind": single ? "sweep" : "bench",
                    "scope": legacy ? "front" : "download/v1/\(single ? 1 : 4)/\(total)/\(profile)/front",
                    "download_mbps": failed ? 0 : speed, "bytes": failed ? 0 : total, "elapsed_ms": 1200,
                    "probe_latency_ms": failed ? 0 : 42 + n * 23 + i % 7, "probe_attempts": failed ? 1 : 2,
                    "probe_failures": failed ? 1 : 0, "error": failed ? "204 probe: HTTP 504" : ""
                ])
            }
        }
        let ledger: [String: Any] = ["version": 1, "cycle_start": fmt.string(from: start), "used_bytes": 2_031_616_000,
                                     "reservations": ["sample": ["bytes": 16_777_216, "created_at": ago(0.02)]],
                                     "samples": samples, "last_sweep": ago(2.7)]
        func selection(_ node: String, hours: Double, longest: Int64) -> [String: Any] {
            ["node": node, "since": ago(hours), "last_seen": ago(0.15), "guard_selected": true,
             "longest_observed_ns": [node: longest * 1_000_000_000]]
        }
        let selections = ["亚太优选": selection(nodes[0], hours: 31, longest: 200_000),
                          "美西优选": selection(nodes[2], hours: 12, longest: 80_000),
                          "亚洲直出": selection(nodes[1], hours: 8, longest: 70_000),
                          "美国直出": selection(nodes[2], hours: 12, longest: 80_000)]
        for (name, object) in [("history.json", ledger), ("history.json.selections.json", selections as [String: Any])] {
            try JSONSerialization.data(withJSONObject: object).write(to: directory.appendingPathComponent(name), options: .atomic)
        }
        func watch(_ node: String, _ expected: String, _ actual: String) -> [String: Any] {
            ["node": node, "expected": expected, "google": ["at": ago(0.25), "status": "observed", "country": actual]]
        }
        let regions = ["watches": ["美西优选\0": watch(nodes[2], "US", "US"),
                                    "美西优选\0美西出口": watch(nodes[2], "US", "CN"),
                                    "亚洲直出\0": watch(nodes[1], "SG", "SG")]]
        try JSONSerialization.data(withJSONObject: regions).write(to: directory.appendingPathComponent("history.json.regions.json"))
        try writeDecisionHistory(in: directory, at: now)
        return config
    }

    private static func writeDecisionHistory(in directory: URL, at: Date) throws {
        let sampleAt = ISO8601DateFormatter().string(from: at.addingTimeInterval(-3600))
        let decision: [String: Any] = [
            "id": "fixture-switch", "at": ISO8601DateFormatter().string(from: at), "source": "manual",
            "group": "美西优选", "chain": "美西出口", "before": "洛杉矶 · LA 02", "after": "洛杉矶 · LA 01",
            "action": "switched", "trigger": "manualBench", "nearBestPct": 20, "thresholdMbps": 92.8, "minMbps": 40, "expectedCountry": "US",
            "latencyMeanMS": 140.0, "latencySamples": 40, "latencyFactor": 1.5, "latencyThresholdMS": 210.0,
            "candidates": [
                ["node": "洛杉矶 · LA 01", "kind": "bench", "observedAt": sampleAt,
                 "mbps": 97.0, "latencyMS": 168, "attempts": 2,
                 "streams": 4, "requestedBytes": 16_777_216, "bytes": 16_777_216, "rank": 1, "preferredBand": true,
                 "strategyAttempts": 42, "strategyFailures": 0, "historyAttempts": 40, "historyFailures": 0,
                 "historySamples": 3, "historyP25Mbps": 90.0, "validationOrder": 1,
                 "validation": "passed", "selected": true, "google": ["at": sampleAt, "status": "observed", "country": "US"]],
                ["node": "洛杉矶 · LA 02", "kind": "bench", "mbps": 116.0, "latencyMS": 182, "attempts": 2,
                 "streams": 4, "requestedBytes": 16_777_216, "bytes": 16_777_216, "rank": 2, "preferredBand": true,
                 "strategyAttempts": 42, "strategyFailures": 8, "historyAttempts": 40, "historyFailures": 8,
                 "historySamples": 3, "historyP25Mbps": 70.0],
                ["node": "洛杉矶 · LA 03", "kind": "bench", "attempts": 1, "failures": 1,
                 "streams": 4, "requestedBytes": 16_777_216, "stage": "probe", "status": "HTTP 504"]
            ],
            "followers": [["group": "美国节点", "before": "洛杉矶 · LA 02", "after": "洛杉矶 · LA 01", "action": "switched"]]
        ]
        let document = try JSONSerialization.data(withJSONObject: decision)
        let hex = document.map { String(format: "%02x", $0) }.joined()
        let nanos = Int64(at.timeIntervalSince1970 * 1_000_000_000)
        let sql = "CREATE TABLE decisions (id TEXT PRIMARY KEY NOT NULL, at_ns INTEGER NOT NULL, document BLOB NOT NULL);" +
                  "CREATE INDEX decisions_at ON decisions(at_ns DESC);PRAGMA user_version = 1;" +
                  "INSERT INTO decisions VALUES('fixture-switch',\(nanos),X'\(hex)');"
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/sqlite3")
        process.arguments = [directory.appendingPathComponent("history.json.analytics.sqlite3").path, sql]
        let diagnostics = Pipe()
        process.standardError = diagnostics
        try process.run()
        process.waitUntilExit()
        guard process.terminationStatus == 0 else {
            let detail = String(decoding: diagnostics.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
            throw HelperError("cannot create decision fixture: \(detail)")
        }
    }

    private static func render(_ controller: DashboardController, config: URL, inbox: NotificationInboxStore,
                               egressLoader: ExitProbeLoaderFixture, into directory: URL) async throws {
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        app.finishLaunching()
        let view = DashboardWindow(controller: controller, restoreFrame: false)
        defer { view.window.orderOut(nil) }
        let switchClick = DashboardDestination(action: UNNotificationDefaultActionIdentifier, thread: "mi-guard.switch",
                                               userInfo: ["guardConfigPath": config.path, "decisionID": "fixture-switch",
                                                          "notificationID": "fixture-switch-notification"])!
        let previousConfig = controller.configURL
        view.present(switchClick)
        try await waitForRead(controller)
        precondition(view.window.isVisible && controller.section == .notifications
                     && controller.configURL == previousConfig)
        precondition(controller.selectedNotificationID == "fixture-switch-notification")
        view.window.appearance = NSAppearance(named: .darkAqua)
        try await capture(view.window, at: directory.appendingPathComponent("switch-notification.png"))
        let switchRecord = controller.notificationRecords.first { $0.id == "fixture-switch-notification" }!
        controller.openNotificationDestination(switchRecord)
        try await waitForRead(controller)
        precondition(controller.section == .selections && controller.requestedDecisionID == "fixture-switch")
        precondition(controller.snapshot?.selectedDecision?.id == "fixture-switch")
        precondition(controller.snapshot?.selectedDecision?.evidence.first?.validation == "passed")
        precondition(controller.snapshot?.selectedDecision?.evidence.first?.observedAt != nil)
        controller.focusDecision("expired-decision-id")
        try await waitForRead(controller)
        precondition(controller.snapshot?.decisionWarning?.contains("已过期") == true)
        let windowNumber = view.window.windowNumber
        try inbox.upsert(NotificationRecord(id: "fixture-summary-notification", kind: "summary", title: "完整扫描",
                                            body: "2 个组完成扫描", deliveredAt: Date()))
        let summaryClick = DashboardDestination(action: UNNotificationDefaultActionIdentifier, thread: "mi-guard.summary",
                                                userInfo: ["notificationID": "fixture-summary-notification"])!
        view.present(summaryClick)
        precondition(view.window.windowNumber == windowNumber && controller.section == .notifications)
        precondition(controller.selectedNotificationID == "fixture-summary-notification")
        precondition(controller.notificationRecords.contains { $0.id == "fixture-summary-notification" })
        view.window.appearance = NSAppearance(named: .darkAqua)
        try await capture(view.window, at: directory.appendingPathComponent("notifications-dark.png"))
        let legacySummaryClick = DashboardDestination(action: UNNotificationDefaultActionIdentifier,
                                                      thread: "mi-guard.summary", userInfo: [:])!
        view.present(legacySummaryClick)
        precondition(controller.section == .overview && controller.requestedDecisionID == nil)
        try await waitForRead(controller)
        try await verifyInteractions(view, controller: controller, config: config, inbox: inbox,
                                     egressLoader: egressLoader, previewDirectory: directory)
        view.showSettings(nil)
        if let settings = view.settingsWindow {
            settings.appearance = NSAppearance(named: .darkAqua)
            try await capture(settings, at: directory.appendingPathComponent("settings.png"))
            settings.orderOut(nil)
        }
        controller.clearDecisionFocus()
        try await waitForRead(controller)
        for (section, appearance, name) in [
            (DashboardSection.overview, NSAppearance.Name.darkAqua, "overview-dark"),
            (.overview, .aqua, "overview-light"), (.nodes, .darkAqua, "nodes-dark"), (.selections, .aqua, "selections-light")
        ] {
            controller.section = section
            view.window.appearance = NSAppearance(named: appearance)
            try await capture(view.window, at: directory.appendingPathComponent(name + ".png"))
        }
        controller.section = .overview
        controller.setAppearance(.native)
        view.window.appearance = NSAppearance(named: .darkAqua)
        try await capture(view.window, at: directory.appendingPathComponent("overview-native-dark.png"))
        controller.setAppearance(.automatic)
        view.window.setContentSize(view.window.contentMinSize)
        view.window.appearance = NSAppearance(named: .darkAqua)
        try await capture(view.window, at: directory.appendingPathComponent("selections-compact.png"))
        // A v0.1.3 installation can have only unlabelled downloads and no selection sidecar.
        let fixture = config.deletingLastPathComponent()
        var old = try JSONSerialization.jsonObject(with: Data(contentsOf: fixture.appendingPathComponent("history.json"))) as! [String: Any]
        old["samples"] = (old["samples"] as! [[String: Any]]).map { row in
            var legacy = row
            legacy["scope"] = "front"
            return legacy
        }
        try JSONSerialization.data(withJSONObject: old).write(to: fixture.appendingPathComponent("legacy.json"))
        let oldConfig = fixture.appendingPathComponent("legacy.yaml")
        try "history: {file: legacy.json}\ngroups: [{name: 亚太优选, mode: selector}]\n".write(to: oldConfig, atomically: true, encoding: .utf8)
        controller.useConfig(oldConfig, remember: false)
        controller.section = .overview
        try await waitForRead(controller)
        let loaded = try requireSnapshot(controller)
        precondition(loaded.samples.isEmpty && loaded.groups.first?.lastSeen == nil)
        precondition(loaded.usedBytes == 2_031_616_000 && loaded.pendingBytes == 16_777_216)
        view.window.appearance = NSAppearance(named: .darkAqua)
        try await capture(view.window, at: directory.appendingPathComponent("overview-legacy.png"))
        view.window.setContentSize(view.window.contentMinSize)
        try await capture(view.window, at: directory.appendingPathComponent("overview-compact.png"))
        print("Dashboard notification destinations, window reuse, compact layout and previews passed")
    }

    private static func verifyInteractions(_ dashboard: DashboardWindow, controller: DashboardController,
                                           config: URL, inbox: NotificationInboxStore,
                                           egressLoader: ExitProbeLoaderFixture,
                                           previewDirectory: URL) async throws {
        dashboard.installMenus()
        try await verifyDisclosurePointerArea()
        controller.useConfig(config, remember: true)
        controller.section = .overview
        try await waitForRead(controller)
        try await settle(dashboard.window)
        try await verifySidebarFocus(dashboard.window, controller: controller)

        let nodeMenu = try requirePopUp(named: "节点与路径", in: dashboard.window)
        let methodMenu = try requirePopUp(named: "测量方式", in: dashboard.window)
        for menu in [nodeMenu, methodMenu] {
            guard menu.bounds.height >= 38 && menu.bounds.width > 180 else {
                throw HelperError("popup hit area too small: \(menu.accessibilityLabel() ?? "unknown") \(menu.bounds)")
            }
            for point in [CGPoint(x: 4, y: 4), CGPoint(x: menu.bounds.midX, y: menu.bounds.midY),
                          CGPoint(x: menu.bounds.maxX - 4, y: menu.bounds.maxY - 4)] {
                guard menu.hitTest(point) === menu else {
                    throw HelperError("popup did not accept pointer at \(point): \(menu.bounds)")
                }
            }
        }
        precondition(nodeMenu.numberOfItems >= 2)
        let beforeSelection = renderedData(dashboard.window)
        let formerNode = nodeMenu.titleOfSelectedItem
        let nextNode = (nodeMenu.indexOfSelectedItem + 1) % nodeMenu.numberOfItems
        nodeMenu.selectItem(at: nextNode)
        nodeMenu.sendAction(nodeMenu.action, to: nodeMenu.target)
        try await settle(dashboard.window)
        let changedNode = try requirePopUp(named: "节点与路径", in: dashboard.window)
        precondition(changedNode.titleOfSelectedItem != formerNode && changedNode.indexOfSelectedItem == nextNode)
        let afterSelection = renderedData(dashboard.window)
        precondition(beforeSelection != nil && afterSelection != nil && beforeSelection != afterSelection)

        controller.clearDecisionFocus()
        controller.section = .selections
        try await settle(dashboard.window)
        precondition(controller.snapshot?.groups.map(\.name) == ["亚太优选", "美西优选", "亚洲直出", "美国直出"])
        precondition(controller.snapshot?.groups[1].memberGoogle?.observedCountry == "US")
        precondition(controller.snapshot?.groups[1].finalGoogle?.observedCountry == "CN")
        precondition(controller.snapshot?.groups[2].memberGoogle?.observedCountry == "SG")
        try await capture(dashboard.window, at: previewDirectory.appendingPathComponent("selections-base.png"))
        try pointerClick(CGPoint(x: 620, y: 535), in: dashboard.window)
        try await settle(dashboard.window)
        try await capture(dashboard.window, at: previewDirectory.appendingPathComponent("selections-expanded.png"))
        let requestedExit = ExitProbeRequest(
            source: ExitProbeSource(readerURL: controller.readerURL, configURL: controller.configURL),
            group: "美西优选", chain: "美西出口", node: nil, includeGoogleCountry: true
        )
        controller.exitInspector.observe(requestedExit, completion: controller.refresh)
        let launchedExit = try require(egressLoader.observationRequests.last, "missing current-exit request")
        precondition(launchedExit == requestedExit)
        precondition(requestedExit.group == "美西优选" && requestedExit.chain == "美西出口" && requestedExit.node == nil)
        egressLoader.completeObservation(.success(ExitObservation(
            at: Date(), group: "美西优选", chain: "美西出口", node: "洛杉矶 · LA 02",
            ip: "2001:db8:85a3::8a2e:370:7334", country: "US", colo: "LAX", warp: "on",
            google: GoogleRegionObservation(at: Date(), country: "CN", status: "observed")
        )))
        try await settle(dashboard.window)
        precondition(controller.exitInspector.observation(for: requestedExit)?.ip == "2001:db8:85a3::8a2e:370:7334")
        try await capture(dashboard.window, at: previewDirectory.appendingPathComponent("selections-egress.png"))

        try pointerClick(CGPoint(x: 620, y: 535), in: dashboard.window)
        try await settle(dashboard.window)
        // The three Google status lines in this fixture put the inspector
        // below the four selector rows, 414 pt from the top of the content.
        let inspectorY = dashboard.window.contentView!.bounds.height - 414
        try pointerClick(CGPoint(x: 620, y: inspectorY), in: dashboard.window)
        try await Task.sleep(nanoseconds: 30_000_000)
        precondition(egressLoader.inventorySources.last == requestedExit.source)
        egressLoader.completeInventory(.success(ExitProbeInventory(groups: [
            ExitProbeGroup(name: "WARP-SG", chain: "SG-WARP", node: "新加坡 · SG 03", nodes: [],
                           issue: "fixed-listener-required"),
            ExitProbeGroup(name: "美西优选", chain: "美西出口", node: "洛杉矶 · LA 02", nodes: []),
            ExitProbeGroup(name: "美国直出", chain: "", node: "洛杉矶 · LA 01",
                           nodes: ["洛杉矶 · LA 01", "洛杉矶 · LA 02"]),
            ExitProbeGroup(name: "临时组", chain: "", node: "边缘节点", nodes: ["边缘节点"])
        ])))
        try await settle(dashboard.window)
        precondition(controller.exitInspector.inventory?.groups.map(\.name) == ["WARP-SG", "美西优选", "美国直出", "临时组"])
        try await capture(dashboard.window, at: previewDirectory.appendingPathComponent("selections-inspector.png"))
        controller.focusDecision("fixture-switch")
        try await waitForRead(controller)
        try await settle(dashboard.window)
        precondition(controller.snapshot?.selectedDecision?.id == "fixture-switch")

        // Exercise both settings entry points. The menu test uses the real Command-comma key equivalent.
        dashboard.settingsWindow?.orderOut(nil)
        let commandComma = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: .command,
                                             timestamp: ProcessInfo.processInfo.systemUptime,
                                             windowNumber: dashboard.window.windowNumber, context: nil,
                                             characters: ",", charactersIgnoringModifiers: ",",
                                             isARepeat: false, keyCode: 43)!
        precondition(NSApp.mainMenu?.performKeyEquivalent(with: commandComma) == true)
        try await settle(dashboard.settingsWindow!)
        precondition(dashboard.settingsWindow?.isVisible == true)
        dashboard.settingsWindow?.close()
        dashboard.window.makeKeyAndOrderFront(nil)
        try await settle(dashboard.window)
        try requireCompactSidebarFocus(in: dashboard.window)
        // DashboardSidebar is 176 pt wide and its settings action occupies the bottom row.
        try pointerClick(CGPoint(x: 88, y: 22), in: dashboard.window)
        try await settle(dashboard.settingsWindow!)
        precondition(dashboard.settingsWindow?.isVisible == true)
        dashboard.settingsWindow?.close()
        dashboard.window.makeKeyAndOrderFront(nil)
        try await settle(dashboard.window)
        try requireCompactSidebarFocus(in: dashboard.window)

        // Appearance changes persist and update both live native windows without
        // touching the process-wide user defaults used by an installed app.
        dashboard.controller.setAppearance(.dracula)
        precondition(dashboard.window.appearance?.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua)
        dashboard.showSettings(nil)
        try await settle(dashboard.settingsWindow!)
        precondition(dashboard.settingsWindow?.appearance?.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua)
        try verifyDraculaBackdrop(dashboard.window, withSidebar: true)
        try verifyDraculaBackdrop(dashboard.settingsWindow!, withSidebar: false)
        dashboard.controller.setAppearance(.native)
        try await settle(dashboard.window)
        precondition(dashboard.window.appearance == nil && dashboard.settingsWindow?.appearance == nil)
        precondition(!dashboard.window.titlebarAppearsTransparent && !dashboard.settingsWindow!.titlebarAppearsTransparent)
        dashboard.controller.setAppearance(.automatic)
        precondition(dashboard.window.appearance == nil && dashboard.settingsWindow?.appearance == nil)
        dashboard.settingsWindow?.orderOut(nil)

        // Verify the settings default action without reading the operator's default config.
        let settingsSuite = "com.lonelygo.mi-guard.settings-test.\(UUID().uuidString)"
        let settingsPreferences = UserDefaults(suiteName: settingsSuite)!
        defer { settingsPreferences.removePersistentDomain(forName: settingsSuite) }
        let settingsController = DashboardController(reader: URL(fileURLWithPath: "/usr/bin/false"),
                                                     preferences: settingsPreferences, notificationInbox: inbox)
        settingsController.useConfig(config, remember: true)
        precondition(settingsPreferences.string(forKey: "dashboard.guardConfigPath") == config.path)
        let settingsWindow = NSWindow(contentViewController: NSHostingController(rootView: DashboardSettingsView(controller: settingsController)))
        settingsWindow.makeKeyAndOrderFront(nil)
        defer { settingsWindow.orderOut(nil); settingsController.stop() }
        try await settle(settingsWindow)
        settingsController.useConfig(nil, remember: true)
        try await settle(settingsWindow)
        precondition(settingsController.configURL == nil)
        precondition(settingsPreferences.string(forKey: "dashboard.guardConfigPath") == nil)
        let restored = DashboardController(reader: URL(fileURLWithPath: "/usr/bin/false"),
                                           preferences: settingsPreferences, notificationInbox: inbox)
        precondition(restored.configURL == nil)
        restored.stop()
        settingsWindow.orderOut(nil)
        try await verifyMapFindShortcut(dashboard)
        print("Dashboard full-row pointer, picker action, disclosure and settings interaction tests passed")
    }

    private static func verifySidebarFocus(_ window: NSWindow, controller: DashboardController) async throws {
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        window.makeFirstResponder(nil)
        var sidebarTargets: [NSRect] = []
        for _ in 0..<12 {
            window.selectNextKeyView(nil)
            try await settle(window)
            guard let view = window.firstResponder as? NSView else { continue }
            let frame = view.convert(view.bounds, to: nil)
            guard frame.minX >= -0.5, frame.maxX < window.contentLayoutRect.width / 2,
                  frame.width > 0, frame.height > 0 else { continue }
            guard frame.height < window.contentLayoutRect.height / 2 else {
                throw HelperError("Sidebar focus target spans the navigation column: \(frame)")
            }
            if !sidebarTargets.contains(frame) { sidebarTargets.append(frame) }
        }
        guard sidebarTargets.count == DashboardSection.allCases.count + 1 else {
            throw HelperError("Expected one focus target per navigation row plus Settings, found \(sidebarTargets)")
        }
        sidebarTargets.sort { $0.maxY > $1.maxY }
        let rows = Array(sidebarTargets.prefix(DashboardSection.allCases.count))

        controller.section = .overview
        window.makeFirstResponder(nil)
        var focusedFirstRow = false
        for _ in 0..<12 {
            window.selectNextKeyView(nil)
            try await settle(window)
            guard let view = window.firstResponder as? NSView else { continue }
            if view.convert(view.bounds, to: nil) == rows[0] {
                focusedFirstRow = true
                break
            }
        }
        guard focusedFirstRow else { throw HelperError("Cannot focus the first sidebar row through the key-view loop") }
        sendKey(125, characters: "\u{f701}", to: window)
        try await settle(window)
        guard controller.section == .nodes, focusedFrame(in: window) == rows[1] else {
            throw HelperError("Down did not move selection and focus to the next sidebar row")
        }
        sendKey(125, characters: "\u{f701}", to: window)
        try await settle(window)
        guard controller.section == .selections, focusedFrame(in: window) == rows[2] else {
            throw HelperError("Second Down did not move selection and focus to the next sidebar row")
        }
        sendKey(126, characters: "\u{f700}", to: window)
        try await settle(window)
        guard controller.section == .nodes, focusedFrame(in: window) == rows[1] else {
            throw HelperError("Up did not return selection and focus to the previous sidebar row")
        }

        try pointerClick(CGPoint(x: rows[3].midX, y: rows[3].midY), in: window)
        try await settle(window)
        precondition(controller.section == .scores)
        for _ in 0..<100 where controller.scores.loading {
            try await Task.sleep(nanoseconds: 40_000_000)
        }
        let board = try require(controller.scores.board, "scoreboard failed to open")
        let front = board.groups.first { $0.name == "美西优选" && $0.path == "front" }
        let final = board.groups.first { $0.name == "美西优选" && $0.path == "final" }
        precondition(front?.nodes.first { $0.name == "洛杉矶 · LA 01" }?.matched == 2)
        precondition(final?.addresses.isEmpty == true && final?.nodes.first?.mismatched == 1)
        precondition(final?.nodes.first?.latest?.google == "CN" && final?.nodes.first?.matched == 0)
        try pointerClick(CGPoint(x: rows[4].midX, y: rows[4].midY), in: window)
        try await settle(window)
        precondition(controller.section == .notifications)
        try pointerClick(CGPoint(x: rows[0].midX, y: rows[0].midY), in: window)
        try await settle(window)
        precondition(controller.section == .overview)
    }

    private static func focusedFrame(in window: NSWindow) -> NSRect? {
        guard let view = window.firstResponder as? NSView else { return nil }
        return view.convert(view.bounds, to: nil)
    }

    private static func requireCompactSidebarFocus(in window: NSWindow) throws {
        guard let view = window.firstResponder as? NSView else { return }
        let frame = view.convert(view.bounds, to: nil)
        if frame.minX >= -0.5, frame.maxX < window.contentLayoutRect.width / 2,
           frame.height >= window.contentLayoutRect.height / 2 {
            throw HelperError("Returning from Settings focused the navigation column: \(frame)")
        }
    }

    private static func sendKey(_ keyCode: UInt16, characters: String, to window: NSWindow) {
        window.sendEvent(NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [],
            timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
            context: nil, characters: characters, charactersIgnoringModifiers: characters,
            isARepeat: false, keyCode: keyCode)!)
    }

    private static func verifyMapFindShortcut(_ dashboard: DashboardWindow) async throws {
        let window = dashboard.window
        let previous = window.contentViewController
        defer { window.contentViewController = previous }
        window.contentViewController = NSHostingController(rootView: FlightMapView(data: FlightMapData()))
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        try await settle(window)
        guard let field = FlightConnectionFindField.visible(in: window.contentView),
              let event = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: .command,
                  timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
                  context: nil, characters: "f", charactersIgnoringModifiers: "f", isARepeat: false, keyCode: 3)
        else { throw HelperError("Live connection search field is missing") }
        window.makeFirstResponder(nil)
        guard NSApp.mainMenu?.performKeyEquivalent(with: event) == true else {
            throw HelperError("Edit menu did not dispatch Command-F (key window: \(window.isKeyWindow), sheet: \(window.attachedSheet != nil))")
        }
        try await settle(window)
        guard let editor = field.currentEditor(), window.firstResponder === editor else {
            throw HelperError("Find action did not make the search field the first responder (\(String(describing: window.firstResponder)))")
        }
    }

    private static func verifyDraculaBackdrop(_ window: NSWindow, withSidebar: Bool) throws {
        func isBackground(_ color: NSColor?) -> Bool {
            guard let rgb = color?.usingColorSpace(.sRGB) else { return false }
            return [rgb.redComponent, rgb.greenComponent, rgb.blueComponent].map { Int(($0 * 255).rounded()) } == [40, 42, 54]
        }
        guard window.titlebarAppearsTransparent, isBackground(window.backgroundColor), let view = window.contentView
        else { throw HelperError("Window chrome does not use the Dracula background") }
        let bitmap = try view.sRGBSnapshot()
        // Empty sidebar below the navigation rows, plus the page and settings margins.
        let pixels = withSidebar ? [(0.06, 0.70), (0.85, 0.015)] : [(0.015, 0.45)]
        for (x, y) in pixels {
            guard bitmap.isDraculaBackground(x: Int(x * Double(bitmap.pixelsWide)), y: Int(y * Double(bitmap.pixelsHigh)))
            else { throw HelperError("Unexpected Dracula background at \(x), \(y)") }
        }
    }

    @MainActor
    private final class DisclosureProbe: ObservableObject {
        @Published var expanded = false
    }

    private struct DisclosureProbeView: View {
        @ObservedObject var probe: DisclosureProbe

        var body: some View {
            DashboardDisclosureButton(isExpanded: $probe.expanded) {
                VStack(alignment: .leading) {
                    Text("完整行")
                    Text("副标题").font(.caption)
                }
            }
            .frame(width: 520, height: 54)
            .padding(20)
        }
    }

    private static func verifyDisclosurePointerArea() async throws {
        let probe = DisclosureProbe()
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 560, height: 94),
                              styleMask: [.borderless], backing: .buffered, defer: false)
        window.contentView = NSHostingView(rootView: DisclosureProbeView(probe: probe))
        window.makeKeyAndOrderFront(nil)
        defer { window.orderOut(nil) }
        try await settle(window)
        try pointerClick(CGPoint(x: 28, y: 47), in: window)
        try await settle(window)
        precondition(probe.expanded)
        try pointerClick(CGPoint(x: 530, y: 47), in: window)
        try await settle(window)
        precondition(!probe.expanded)
    }

    private static func settle(_ window: NSWindow) async throws {
        window.contentView?.layoutSubtreeIfNeeded()
        window.contentView?.displayIfNeeded()
        try await Task.sleep(nanoseconds: 120_000_000)
    }

    private static func pointerClick(_ point: CGPoint, in window: NSWindow) throws {
        for type in [NSEvent.EventType.leftMouseDown, .leftMouseUp] {
            guard let event = NSEvent.mouseEvent(with: type, location: point, modifierFlags: [],
                                                  timestamp: ProcessInfo.processInfo.systemUptime,
                                                  windowNumber: window.windowNumber, context: nil,
                                                  eventNumber: 0, clickCount: 1, pressure: 1) else {
                throw HelperError("cannot create pointer event")
            }
            window.sendEvent(event)
        }
    }

    private static func requirePopUp(named name: String, in window: NSWindow) throws -> NSPopUpButton {
        guard let value = popUp(named: name, in: window) else { throw HelperError("missing popup \(name)") }
        return value
    }

    private static func require<T>(_ value: T?, _ message: String) throws -> T {
        guard let value else { throw HelperError(message) }
        return value
    }

    private static func popUp(named name: String, in window: NSWindow) -> NSPopUpButton? {
        allSubviews(window.contentView).compactMap { $0 as? NSPopUpButton }.first { $0.accessibilityLabel() == name }
    }

    private static func allSubviews(_ root: NSView?) -> [NSView] {
        guard let root else { return [] }
        return [root] + root.subviews.flatMap(allSubviews)
    }

    private static func renderedData(_ window: NSWindow) -> Data? {
        guard let view = window.contentView,
              let image = view.bitmapImageRepForCachingDisplay(in: view.bounds) else { return nil }
        view.cacheDisplay(in: view.bounds, to: image)
        return image.representation(using: .png, properties: [:])
    }

    private static func capture(_ window: NSWindow, at url: URL) async throws {
        try await Task.sleep(nanoseconds: 250_000_000)
        guard let surface = window.contentView else { throw HelperError("missing dashboard content view") }
        surface.layoutSubtreeIfNeeded()
        surface.displayIfNeeded()
        let image = try surface.sRGBSnapshot()
        guard let png = image.representation(using: .png, properties: [:]) else { throw HelperError("cannot encode dashboard image") }
        try png.write(to: url, options: .atomic)
    }
}

private final class ExitProbeTokenFixture: ExitProbeCancellable {
    private(set) var cancelled = false
    func cancel() { cancelled = true }
}

private final class ExitProbeLoaderFixture: ExitProbeLoading {
    private(set) var inventorySources: [ExitProbeSource] = []
    private(set) var observationRequests: [ExitProbeRequest] = []
    private(set) var inventoryTokens: [ExitProbeTokenFixture] = []
    private(set) var observationTokens: [ExitProbeTokenFixture] = []
    private var inventoryCompletion: ((Result<ExitProbeInventory, Error>) -> Void)?
    private var observationCompletion: ((Result<ExitObservation, Error>) -> Void)?

    func loadInventory(source: ExitProbeSource,
                       completion: @escaping (Result<ExitProbeInventory, Error>) -> Void) throws
        -> ExitProbeCancellable {
        inventorySources.append(source)
        inventoryCompletion = completion
        let token = ExitProbeTokenFixture()
        inventoryTokens.append(token)
        return token
    }

    func loadObservation(request: ExitProbeRequest,
                         completion: @escaping (Result<ExitObservation, Error>) -> Void) throws
        -> ExitProbeCancellable {
        observationRequests.append(request)
        observationCompletion = completion
        let token = ExitProbeTokenFixture()
        observationTokens.append(token)
        return token
    }

    func completeInventory(_ result: Result<ExitProbeInventory, Error>) {
        inventoryCompletion?(result)
        inventoryCompletion = nil
    }

    func completeObservation(_ result: Result<ExitObservation, Error>) {
        observationCompletion?(result)
        observationCompletion = nil
    }
}

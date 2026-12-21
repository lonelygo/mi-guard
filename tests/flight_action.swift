import Foundation

@main
private enum FlightActionTests {
    @MainActor static func main() throws {
        let source = FlightEvidenceSource(readerURL: URL(fileURLWithPath: "/tmp/mihomo-guard"), configURL: nil)
        let planRequest = FlightActionRequest(source: source, group: "WARP-US", operation: .plan, node: nil, token: nil)
        precondition(FlightActionCommand.arguments(for: planRequest) == ["map-action", "-g", "WARP-US", "--op", "plan"])
        let selectRequest = FlightActionRequest(
            source: FlightEvidenceSource(readerURL: source.readerURL, configURL: URL(fileURLWithPath: "/tmp/guard config.yaml")),
            group: "WARP-US", operation: .select, node: "node-b", token: "preview-token"
        )
        precondition(FlightActionCommand.arguments(for: selectRequest) == [
            "map-action", "-c", "/tmp/guard config.yaml", "-g", "WARP-US", "--op", "select",
            "--node", "node-b", "--token", "preview-token",
        ])
        let quickRequest = FlightActionRequest(source: source, group: "WARP-US", operation: .quick,
                                               node: "node-a", token: "preview-token")
        precondition(FlightActionCommand.arguments(for: quickRequest) == [
            "map-action", "-g", "WARP-US", "--op", "quick", "--node", "node-a", "--token", "preview-token",
        ])

        let plan = try JSONDecoder().decode(FlightActionPlan.self, from: Data(planJSON.utf8))
        precondition(plan.schema == "map-action/v1" && plan.group == "WARP-US")
        precondition(plan.current == "node-a" && plan.selectableNodes == ["node-a", "node-b"])
        precondition(plan.follower?.group == "美国节点" && plan.remainingBytes == 5_000_000)
        precondition(plan.googleCountry == nil && plan.canAffordSelection)
        let protectedJSON = planJSON.replacingOccurrences(of: #""remainingBytes":5000000"#,
            with: #""remainingBytes":1048576,"countryReserve":1048577,"googleCountry":"US""#)
        let protectedPlan = try JSONDecoder().decode(FlightActionPlan.self, from: Data(protectedJSON.utf8))
        precondition(protectedPlan.googleCountry == "US" && !protectedPlan.canAffordSelection)
        precondition(!protectedPlan.allowOverBudget && !protectedPlan.canAfford(protectedPlan.groupBytes))
        let permissive = protectedJSON.replacingOccurrences(of: #""remainingBytes":1048576"#,
            with: #""remainingBytes":0,"allowOverBudget":true"#)
        let over = try JSONDecoder().decode(FlightActionPlan.self, from: Data(permissive.utf8))
        precondition(over.remainingBytes == 0 && over.canAffordSelection)
        precondition(over.canAfford(over.quickBytes) && over.canAfford(over.groupBytes))
        let missingLedger = permissive.replacingOccurrences(of: #""remainingBytes":0,"#, with: "")
        let unavailable = try JSONDecoder().decode(FlightActionPlan.self, from: Data(missingLedger.utf8))
        precondition(!unavailable.canAffordSelection && !unavailable.canAfford(unavailable.quickBytes))
        precondition(plan.isManualSelector)
        let failedPlan = try JSONDecoder().decode(FlightActionPlan.self, from: Data(planErrorJSON.utf8))
        precondition(failedPlan.token.isEmpty && failedPlan.error?.code == "group-not-found")
        precondition(failedPlan.error?.displayMessage.contains("找不到") == true)
        let limitedPlan = try JSONDecoder().decode(FlightActionPlan.self, from: Data(limitedPlanJSON.utf8))
        precondition(limitedPlan.measurementNotice == "测速接线不可用")
        precondition(limitedPlan.selectionNotice == nil && limitedPlan.selectableNodes == ["node-a"])
        if case let .progress(progress) = try FlightActionMessage.decode(Data(progressJSON.utf8)) {
            precondition(progress.completed == 1 && progress.total == 2 && progress.phase == "download")
        } else { preconditionFailure("progress decoded as result") }
        if case let .result(result) = try FlightActionMessage.decode(Data(partialJSON.utf8)) {
            precondition(result.status == "partial" && result.samples.count == 2)
            precondition(result.samples[1].error?.code == "probe-timeout")
            precondition(result.selections.first?.group == "WARP-US")
        } else { preconditionFailure("result decoded as progress") }

        let context = try FlightEvidenceContext.decode(Data(contextJSON.utf8))
        let liveData = try FlightMapData.decodeLine(Data(liveDataJSON.utf8))
        precondition(FlightActionAvailability.isAvailable(horizon: .live, interval: 1, fullActivity: liveData.activity))
        precondition(!FlightActionAvailability.isAvailable(horizon: .week, interval: 1, fullActivity: liveData.activity))
        precondition(!FlightActionAvailability.isAvailable(horizon: .live, interval: 0, fullActivity: liveData.activity))
        precondition(!FlightActionAvailability.isAvailable(horizon: .live, interval: 1, fullActivity: nil))
        precondition(FlightActionBudget.shortfall(cost: 4_194_304, remaining: 5_000_000) == 0)
        precondition(FlightActionBudget.shortfall(cost: 33_554_432, remaining: 5_000_000) == 28_554_432)
        precondition(!unavailable.canAfford(1) && !over.canAfford(0))
        let route = FlightRoute(id: "route", hops: ["AI", "US-WARP", "node-a"])
        precondition(FlightActionAttribution.candidates(route: route, context: context) == ["AI", "WARP-US"])
        precondition(FlightActionAttribution.candidates(route: FlightRoute(id: "none", hops: ["node-a"]),
                                                        context: context).isEmpty)
        var selection = FlightActionSelectionState()
        selection.reset(to: "node-a")
        selection.lock(current: "node-a")
        precondition(selection.lockedNode == nil)
        selection.select("node-b")
        selection.lock(current: "node-a")
        precondition(selection.lockedNode == "node-b")
        selection.select("node-a")
        precondition(selection.lockedNode == nil) // changing the picker invalidates the confirmation preview

        let launcher = FakeActionLauncher()
        let controller = FlightActionController(launcher: launcher)
        controller.loadPlan(source: source, group: "WARP-US")
        precondition(launcher.requests == [planRequest] && controller.running == .plan)
        launcher.sessions[0].emit(planJSON)
        launcher.sessions[0].finish(0)
        drainMainQueue()
        precondition(controller.plan == plan && controller.running == nil)

        controller.execute(.bench, source: source)
        precondition(launcher.requests.last?.operation == .bench && launcher.requests.last?.token == "preview-token")
        launcher.sessions[1].emit(progressJSON)
        drainMainQueue()
        precondition(controller.progress?.node == "node-a")
        launcher.sessions[1].emit(partialJSON)
        launcher.sessions[1].finish(0)
        drainMainQueue()
        precondition(controller.result?.status == "partial" && controller.running == nil)

        let presentation = FlightActionPresentation(source: source, group: "WARP-US", routeID: "route")
        precondition(presentation.canStart(currentSource: source, horizon: .live, sampleFresh: true,
                                           liveRouteIDs: ["route"]))

        controller.execute(.bench, source: source)
        let cancellation = launcher.sessions[2]
        controller.requestCancellation()
        precondition(controller.cancelling && cancellation.interrupted)
        cancellation.emit(cancelledJSON)
        cancellation.finish(130)
        drainMainQueue()
        precondition(controller.result?.status == "cancelled")
        precondition(controller.result?.samples.count == 1 && controller.problem == nil)

        controller.execute(.select, node: "node-b", source: source)
        let disappearingRoute = launcher.sessions[3]
        precondition(!presentation.canStart(currentSource: source, horizon: .live, sampleFresh: true,
                                            liveRouteIDs: []))
        disappearingRoute.emit(#"{"schema":"map-action/v1","event":"result","op":"select","group":"WARP-US","status":"completed","samples":[],"selections":[{"group":"WARP-US","before":"node-a","after":"node-b","action":"switched"}]}"#)
        disappearingRoute.finish(0)
        drainMainQueue()
        precondition(controller.result?.selections.first?.after == "node-b") // terminal result survives route removal

        controller.loadPlan(source: source, group: "WARP-US")
        let stale = launcher.sessions[4]
        controller.stop()
        precondition(stale.stopped)
        stale.emit(planJSON)
        stale.finish(0)
        drainMainQueue()
        precondition(controller.running == nil) // closed sheet ignores stale completions
        try testSubprocessActions()
        print("Flight action tests passed")
    }

    private static func drainMainQueue() {
        RunLoop.main.run(until: Date().addingTimeInterval(0.03))
    }

    @MainActor private static func testSubprocessActions() throws {
        let directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("mi-guard-flight-action-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: directory) }
        let helper = directory.appendingPathComponent("mihomo-guard")
        let calls = directory.appendingPathComponent("calls")
        let compactPlan = planJSON.replacingOccurrences(of: "\n", with: "")
        let script = """
        #!/bin/sh
        printf '%s\\n' "$*" >> '\(calls.path)'
        op=''
        while [ "$#" -gt 0 ]; do
          case "$1" in
            --op) op="$2"; shift 2 ;;
            *) shift ;;
          esac
        done
        case "$op" in
          plan)
            printf '%s\\n' '\(compactPlan)'
            ;;
          select)
            printf '%s\\n' '{"schema":"map-action/v1","event":"progress","op":"select","completed":0,"total":1,"phase":"select"}'
            printf '%s\\n' '{"schema":"map-action/v1","event":"result","op":"select","group":"WARP-US","status":"completed","samples":[],"selections":[{"group":"WARP-US","before":"node-a","after":"node-b","action":"switched"}]}'
            ;;
          bench)
            cancelled='{"schema":"map-action/v1","event":"result","op":"bench","group":"WARP-US","status":"cancelled","samples":[{"node":"node-a","mbps":12,"latencyMS":220,"bytes":1048576}],"selections":[],"error":{"code":"cancelled","message":"cancelled with partial sample","retryable":true}}'
            trap 'printf "%s\\n" "$cancelled"; exit 130' INT
            printf '%s\\n' '{"schema":"map-action/v1","event":"progress","op":"bench","completed":1,"total":2,"node":"node-a","phase":"download"}'
            while :; do sleep 0.05; done
            ;;
        esac
        """
        try Data(script.utf8).write(to: helper)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: helper.path)
        let source = FlightEvidenceSource(readerURL: helper, configURL: nil)
        let controller = FlightActionController()
        controller.loadPlan(source: source, group: "WARP-US")
        waitUntil("plan") { (controller.plan != nil && controller.running == nil) || controller.problem != nil }
        precondition(controller.plan?.token == "preview-token", controller.problem ?? "plan missing")

        controller.execute(.select, node: "node-b", source: source)
        waitUntil("select") { controller.result?.status == "completed" }
        precondition(controller.result?.selections.first?.after == "node-b")

        controller.execute(.bench, source: source)
        waitUntil("bench progress") { controller.progress?.completed == 1 }
        controller.requestCancellation()
        waitUntil("bench cancellation") { controller.result?.status == "cancelled" || controller.problem != nil }
        precondition(controller.result?.status == "cancelled", controller.problem ?? "missing cancelled result")
        precondition(controller.result?.samples.first?.bytes == 1_048_576)
        let log = try String(contentsOf: calls, encoding: .utf8)
        precondition(log.contains("--op select") && log.contains("--node node-b") && log.contains("--token preview-token"))
        controller.stop()
    }

    @MainActor private static func waitUntil(_ stage: String, timeout: TimeInterval = 2, _ predicate: () -> Bool) {
        let deadline = Date().addingTimeInterval(timeout)
        while !predicate(), Date() < deadline {
            RunLoop.main.run(until: Date().addingTimeInterval(0.02))
        }
        precondition(predicate(), "timed out waiting for action helper: \(stage)")
    }

    private static let planJSON = #"""
    {"schema":"map-action/v1","op":"plan","query":"WARP-US","group":"WARP-US","chain":"US-WARP",
     "type":"Selector","current":"node-a","nodes":["node-a","node-b"],
     "selectableNodes":["node-a","node-b"],
     "follower":{"group":"美国节点","type":"select","current":"node-a","selectable":true},
     "quickBytes":4194304,"benchStreams":4,"bytesPerStream":4194304,"groupBytes":33554432,
     "remainingBytes":5000000,"token":"preview-token"}
    """#

    private static let progressJSON = #"""
    {"schema":"map-action/v1","event":"progress","op":"bench","completed":1,"total":2,
     "node":"node-a","phase":"download"}
    """#

    private static let limitedPlanJSON = #"""
    {"schema":"map-action/v1","op":"plan","query":"ordinary","group":"ordinary","type":"Selector",
     "current":"node-a","nodes":[],"selectableNodes":["node-a"],"quickBytes":4194304,"benchStreams":4,
     "bytesPerStream":4194304,"groupBytes":0,"remainingBytes":67108864,"token":"limited-token",
     "measurementNotice":"测速接线不可用"}
    """#

    private static let planErrorJSON = #"""
    {"schema":"map-action/v1","op":"plan","query":"missing","group":"missing",
     "nodes":[],"selectableNodes":[],"quickBytes":0,"benchStreams":0,"bytesPerStream":0,"groupBytes":0,
     "error":{"code":"group-not-found","message":"group not found","retryable":false}}
    """#

    private static let partialJSON = #"""
    {"schema":"map-action/v1","event":"result","op":"bench","group":"WARP-US","status":"partial",
     "samples":[
       {"node":"node-a","mbps":68.5,"latencyMS":221,"bytes":4194304},
       {"node":"node-b","bytes":0,"error":{"code":"probe-timeout","message":"probe timed out","retryable":true}}
     ],
     "selections":[{"group":"WARP-US","before":"node-a","after":"node-a","action":"kept","reason":"manual bench only"}]}
    """#

    private static let cancelledJSON = #"""
    {"schema":"map-action/v1","event":"result","op":"bench","group":"WARP-US","status":"cancelled",
     "samples":[{"node":"node-a","mbps":20,"latencyMS":250,"bytes":1048576}],"selections":[],
     "error":{"code":"cancelled","message":"cancelled after current sample","retryable":true}}
    """#

    private static let contextJSON = #"""
    {"range":"live","routing":{"destinations":[
       {"id":"AI","name":"AI","kind":"group","groupType":"select","selectable":true},
       {"id":"DIRECT","name":"DIRECT","kind":"direct","selectable":false}]},
     "managedRoutes":[{"group":"WARP-US","chain":"US-WARP","mode":"chain",
       "current":{"node":"node-a","provider":"provider-a","scope":"front","verified":true}}],
     "decisions":{"presentationCount":0,"retainedCount":0,"retainedAutomaticSwitchCount":0,"truncated":false,"items":[]},
     "missing":[]}
    """#

    private static let liveDataJSON = #"""
    {"online":true,"live":[],"buckets":[],
     "activity":{"since":"2026-12-01T05:59:00Z","intervalSeconds":1,"coreMeter":true,
       "total":{"active":0,"recent":{"up":0,"down":0},"observed":{"up":0,"down":0}},
       "links":[],"connections":[]}}
    """#
}

private final class FakeActionProcess: FlightActionProcess {
    let receive: (Data) -> Void
    let failure: (Error) -> Void
    let finished: (Int32) -> Void
    private(set) var interrupted = false
    private(set) var stopped = false

    init(receive: @escaping (Data) -> Void, failure: @escaping (Error) -> Void,
         finished: @escaping (Int32) -> Void) {
        self.receive = receive
        self.failure = failure
        self.finished = finished
    }

    func requestCancellation() { interrupted = true }
    func stop() { stopped = true }
    func emit(_ line: String) { receive(Data(line.utf8)) }
    func finish(_ status: Int32) { finished(status) }
}

private final class FakeActionLauncher: FlightActionLaunching {
    private(set) var requests: [FlightActionRequest] = []
    private(set) var sessions: [FakeActionProcess] = []

    func launch(_ request: FlightActionRequest, receive: @escaping (Data) -> Void,
                failure: @escaping (Error) -> Void, finish: @escaping (Int32) -> Void) throws -> FlightActionProcess {
        requests.append(request)
        let process = FakeActionProcess(receive: receive, failure: failure, finished: finish)
        sessions.append(process)
        return process
    }
}

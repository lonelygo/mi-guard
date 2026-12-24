import Foundation

@main
private enum FlightEvidenceTests {
    @MainActor static func main() throws {
        let source = FlightEvidenceSource(readerURL: URL(fileURLWithPath: "/tmp/mihomo-guard"), configURL: nil)
        let live = FlightEvidenceRequest(source: source, horizon: .live, group: nil)
        precondition(FlightEvidenceCommand.arguments(for: live) == ["map-context", "--range", "live"])
        let configured = FlightEvidenceRequest(
            source: FlightEvidenceSource(readerURL: source.readerURL,
                                         configURL: URL(fileURLWithPath: "/tmp/guard config.yaml")),
            horizon: .today, group: "🔞 WARP-US"
        )
        precondition(FlightEvidenceCommand.arguments(for: configured) == [
            "map-context", "-c", "/tmp/guard config.yaml", "--range", "day", "--group", "🔞 WARP-US",
        ])

        let context = try FlightEvidenceContext.decode(Data(fixture.utf8))
        try checkMatchDetails(source)
        precondition(context.range == "live" && context.routing.destinations.count == 3)
        precondition(context.managedRoutes.first?.mode == "chain")
        precondition(context.managedRoutes.first?.current?.scope == "front")
        precondition(context.managedRoutes.first?.current?.verified == true)
        precondition(context.managedRoutes.first?.benchmark?.medianMbps == 68.5)
        precondition(context.decisions.retainedCount == 4 && context.decisions.truncated)
        precondition(context.decisions.items.first?.trigger == "bandwidth-threshold")
        let decisions = Array(repeating: context.decisions.items[0], count: 5)
        precondition(FlightDecisionPresentation.visible(decisions, expanded: false).count == 3)
        precondition(FlightDecisionPresentation.visible(decisions, expanded: true).count == 5)
        precondition(context.missing.first?.code == "history-retention")

        let exact = FlightRoute(id: "route", hops: ["🔞 WARP-US", "node-a"])
        precondition(FlightEvidenceAttribution.exactGroups(for: exact, horizon: .live, context: context) == ["🔞 WARP-US"])
        precondition(FlightEvidenceAttribution.exactGroups(for: exact, horizon: .week, context: context).isEmpty)
        precondition(FlightEvidenceAttribution.isExactCurrentPath(exact, horizon: .live, group: "🔞 WARP-US",
                                                                  managed: context.managedRoutes[0]))
        let groupOnly = FlightRoute(id: "warp", hops: ["🔞 WARP-US", "US-WARP"])
        precondition(!FlightEvidenceAttribution.isExactCurrentPath(groupOnly, horizon: .live, group: "🔞 WARP-US",
                                                                   managed: context.managedRoutes[0]))
        let alias = FlightRoute(id: "alias", hops: ["AI", "US-WARP", "node-a"])
        precondition(FlightEvidenceAttribution.exactGroups(for: alias, horizon: .live, context: context) == ["🔞 WARP-US"])
        precondition(FlightEvidenceAttribution.options(in: context) == ["🔞 WARP-US"])
        precondition(FlightEvidenceAttribution.prompt(horizon: .live, exactGroupCount: 0).contains("当前实时路径没有"))
        precondition(!FlightEvidenceAttribution.prompt(horizon: .live, exactGroupCount: 0).contains("历史航线"))
        precondition(FlightEvidenceAttribution.prompt(horizon: .month, exactGroupCount: 0).contains("历史航线"))

        let loader = FakeEvidenceLoader()
        let controller = FlightEvidenceController(loader: loader)
        controller.load(live)
        controller.load(live)
        precondition(loader.requests == [live] && controller.loadingRequest == live)
        loader.complete(.success(context))
        RunLoop.main.run(until: Date().addingTimeInterval(0.03))
        precondition(controller.context(for: live) == context && controller.revision == 1)
        controller.load(live)
        precondition(loader.requests == [live]) // cached request does not launch again
        controller.invalidate([live])
        precondition(controller.context(for: live) == nil)
        controller.load(live)
        precondition(loader.requests == [live, live])
        loader.complete(.success(context))
        RunLoop.main.run(until: Date().addingTimeInterval(0.03))
        precondition(controller.context(for: live) == context)

        let scoped = FlightEvidenceRequest(source: source, horizon: .live, group: "🔞 WARP-US")
        controller.load(scoped)
        precondition(loader.requests.last == scoped)
        controller.cancel()
        precondition(loader.tasks.last?.cancelled == true && controller.loadingRequest == nil)
        print("Flight evidence tests passed")
    }

    private static func checkMatchDetails(_ source: FlightEvidenceSource) throws {
        let key = String(repeating: "a", count: 32)
        let request = FlightEvidenceRequest(source: source, horizon: .today, group: nil, matchKey: key, matchPage: 1)
        precondition(FlightEvidenceCommand.arguments(for: request) == [
            "map-context", "--range", "day", "--match-route", key, "--match-page", "1",
        ])
        let rows = #"""
        {"range":"day","matchHistory":{"enabled":true,"total":5,"pageSize":4,"connections":16,
          "downloadBytes":320,"uploadBytes":80,"items":[
           {"destination":"[2606:4700:4700::1111]:443","process":"Preview","network":"TCP","connections":2,
            "first":"2026-12-24T01:12:00Z","last":"2026-12-24T02:20:00Z","downloadBytes":30,"uploadBytes":9},
           {"destination":"","connections":0,"downloadBytes":3,"uploadBytes":2,
            "first":"2026-12-24T02:16:00Z","last":"2026-12-24T02:16:00Z"}]}}
        """#
        let history = try FlightEvidenceContext.decode(Data(rows.utf8)).matchHistory!
        precondition(history.bytes == 400 && history.total == 5 && history.connections == 16)
        precondition(history.items?[0].source == "Preview · TCP" && history.items?[0].bytes == 39)
        precondition(history.items?[1].owner == "进程未知" && history.items?[1].target == "目标未知")
        let frame = #"""
        {"online":false,"buckets":[
        {"start":"2026-12-24T00:00:00Z","end":"2026-12-24T01:00:00Z","chain":"fallback","target":{"id":"NL","name":"NL"},"matchKey":"nl","downloadBytes":4},
        {"start":"2026-12-24T01:00:00Z","end":"2026-12-24T02:00:00Z","chain":"fallback","target":{"id":"NL","name":"NL"},"matchKey":"nl","downloadBytes":5},
        {"start":"2026-12-24T00:00:00Z","end":"2026-12-24T02:00:00Z","chain":"fallback","target":{"id":"DE","name":"DE"},"matchKey":"de","downloadBytes":6},
        {"start":"2026-12-24T00:00:00Z","end":"2026-12-24T02:00:00Z","chain":"legacy"}]}
        """#
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        let data = try FlightMapData.decodeLine(Data(frame.utf8))
        let routes = data.routes(for: .today, now: history.items![0].last, calendar: calendar)
        precondition(routes.count == 3 && routes[0].matchKey == "nl" && routes[0].bytes == 9)
        precondition(routes[1].matchKey == "de" && routes[2].matchKey == nil)
    }

    private static let fixture = #"""
    {
      "generatedAt":"2026-12-01T06:00:00Z",
      "range":"live",
      "period":{"start":"2026-12-01T05:00:00Z","end":"2026-12-01T06:00:00Z"},
      "routing":{"destinations":[
        {"id":"🔞 WARP-US","name":"WARP-US","kind":"group","groupType":"select","selectable":true},
        {"id":"AI","name":"AI","kind":"group","groupType":"select","selectable":true},
        {"id":"DIRECT","name":"DIRECT","kind":"direct","selectable":false}
      ]},
      "managedRoutes":[{
        "group":"🔞 WARP-US","chain":"US-WARP","mode":"chain",
        "current":{"node":"node-a","provider":"provider-a","scope":"front","verified":true},
        "benchmark":{"profile":"cloudflare|8s|4MiB","streams":1,"medianMbps":68.5,
                     "sampleCount":7,"httpDelayMs":221,"measuredAt":"2026-12-01T05:55:00Z"}
      }],
      "decisions":{"presentationCount":1,"retainedCount":4,"retainedAutomaticSwitchCount":2,"truncated":true,
        "items":[{"timestamp":"2026-12-01T05:50:00Z","group":"🔞 WARP-US","source":"daemon",
                  "action":"switched","before":"node-b","after":"node-a",
                  "trigger":"bandwidth-threshold","reason":"candidate passed"}]},
      "missing":[{"scope":"decisions","group":"🔞 WARP-US","code":"history-retention",
                  "message":"older decisions were pruned"}]
    }
    """#
}

private final class FakeEvidenceTask: FlightEvidenceCancellable {
    private(set) var cancelled = false
    func cancel() { cancelled = true }
}

private final class FakeEvidenceLoader: FlightEvidenceLoading {
    private(set) var requests: [FlightEvidenceRequest] = []
    private(set) var tasks: [FakeEvidenceTask] = []
    private var completion: ((Result<FlightEvidenceContext, Error>) -> Void)?

    func load(_ request: FlightEvidenceRequest,
              completion: @escaping (Result<FlightEvidenceContext, Error>) -> Void) throws -> FlightEvidenceCancellable {
        requests.append(request)
        self.completion = completion
        let task = FakeEvidenceTask()
        tasks.append(task)
        return task
    }

    func complete(_ result: Result<FlightEvidenceContext, Error>) {
        completion?(result)
    }
}

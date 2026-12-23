import Foundation

@main
private enum FlightAuditTests {
    static func main() async throws {
        try appRoutes()
        let source = try FlightMapData.decodeLine(Data(fixture.utf8))
        let connections = Dictionary(uniqueKeysWithValues: (source.activity?.connections ?? []).map { ($0.id, $0) })
        precondition(connections["match"]?.isBusinessMatch == true)
        precondition(connections["final"]?.isBusinessMatch == true)
        precondition(connections["lower"]?.isBusinessMatch == true)
        precondition(connections["inner"]?.isBusinessMatch == false)
        precondition(connections["spaced"]?.isBusinessMatch == false)
        let audit = source.matchAuditProjection()
        precondition(audit.generatedAt == source.generatedAt && audit.online == source.online)
        precondition(audit.liveError == source.liveError && audit.historyError == source.historyError)
        precondition(audit.geoNotice == source.geoNotice && audit.origins == source.origins)
        precondition(audit.preferredOriginID == source.preferredOriginID && audit.buckets == source.buckets)

        precondition(audit.activity?.coreMeter == false)
        precondition(audit.activity?.connections.map(\.id) == ["match", "final", "lower"])
        precondition(audit.activity?.total.active == 3)
        precondition(audit.activity?.total.recent == FlightVolume(up: 4, down: 40))
        precondition(audit.activity?.total.observed == FlightVolume(up: 17, down: 170))
        precondition(audit.activity?.links.map(\.name) == ["Front Alpha", "Leaf Omega", "C"])
        precondition(audit.activity?.usage(for: "Front Alpha")?.observed == FlightVolume(up: 15, down: 150))
        precondition(audit.activity?.usage(for: "Leaf Omega")?.observed == FlightVolume(up: 17, down: 170))
        precondition(audit.activity?.usage(for: "C")?.observed == FlightVolume(up: 0, down: 0))
        precondition(audit.activity?.usage(for: "C")?.managed == true)
        precondition(audit.activity?.details["r1"]?.hosts.map(\.id) == ["b.example", "a.example"])

        let r1 = audit.live.first { $0.id == "r1" }!
        precondition(r1.uploadBytes == 15 && r1.downloadBytes == 150 && r1.activeConnections == 2)
        precondition(r1.recent == FlightVolume(up: 3, down: 30) && r1.hops == ["Front Alpha", "Leaf Omega"])
        precondition(r1.configuredFront == "Front Configured")
        precondition(r1.entry == source.live[0].entry && r1.target == source.live[0].target)
        let r2 = audit.live.first { $0.id == "r2" }!
        precondition(r2.uploadBytes == 2 && r2.downloadBytes == 20 && r2.activeConnections == 1)
        precondition(audit.live.map(\.id) == ["r1", "r2"])

        testConnectionSearch(source)
        await testCancellation(source)
        try testPartialAndFirstSampleSearch()
        print("Flight audit tests passed")
    }

    private static func testConnectionSearch(_ source: FlightMapData) {
        func ids(_ text: String, regex: Bool = false, matchOnly: Bool = false) -> [String] {
            let query = FlightConnectionSearchQuery(text, regularExpression: regex)
            precondition(query.isValid)
            return source.connectionProjection(matching: query, matchOnly: matchOnly)
                .frame.activity?.connections.map(\.id) ?? []
        }

        precondition(ids("A.EXAMPLE:443") == ["match"])
        precondition(ids("2001:DB8::1") == ["ip"])
        precondition(ids("resolver") == ["ip"])
        precondition(ids("udp") == ["ip"])
        precondition(ids("Tun | tcp") == ["match"])
        precondition(ids("dns-in | udp") == ["ip"])
        precondition(ids("RuleSet: cn_ip") == ["ip"])
        precondition(ids("leaf omega") == ["match", "final", "lower", "other", "inner", "spaced", "ip"])
        precondition(ids("front configured") == ["match", "final", "other", "inner", "spaced"])
        precondition(ids("front alpha → leaf omega") == ["match", "final", "other", "inner", "spaced"])
        precondition(ids(#"^B\.EXAMPLE:[0-9]+$"#, regex: true) == ["final"])
        precondition(ids(#"^$"#, regex: true).isEmpty)
        precondition(ids(#".*"#, regex: true) == ["match", "final", "lower", "other", "inner", "spaced", "ip"])
        precondition(ids("INNER.EXAMPLE", matchOnly: false) == ["inner"])
        precondition(ids("INNER.EXAMPLE", matchOnly: true).isEmpty)

        let composed = source.connectionProjection(matching: FlightConnectionSearchQuery("a.example:443"), matchOnly: true).frame
        precondition(composed.activity?.connections.map(\.id) == ["match"])
        precondition(composed.activity?.total.active == 1)
        precondition(composed.activity?.total.recent == FlightVolume(up: 1, down: 10))
        precondition(composed.activity?.total.observed == FlightVolume(up: 10, down: 100))
        precondition(composed.live.map(\.id) == ["r1"] && composed.live[0].activeConnections == 1)
        precondition(composed.live[0].configuredFront == "Front Configured")
        precondition(composed.activity?.usage(for: "Front Alpha")?.active == 1)
        precondition(composed.activity?.details["r1"]?.hosts.map(\.id) == ["a.example"])

        let all = source.connectionProjection(matching: FlightConnectionSearchQuery("")).frame
        precondition(all == source)
        precondition(all.activity?.coreMeter == true)

        let none = source.connectionProjection(matching: FlightConnectionSearchQuery("not present")).frame
        precondition(none.generatedAt == source.generatedAt && none.buckets == source.buckets)
        precondition(none.live.isEmpty && none.activity?.connections.isEmpty == true)
        precondition(none.activity?.total.active == 0)
        precondition(none.activity?.total.recent == FlightVolume(up: 0, down: 0))
        precondition(none.activity?.links.allSatisfy { $0.active == 0 && $0.recent.total == 0 && $0.observed.total == 0 } == true)
        precondition(none.activity?.details.isEmpty == true)

        let invalid = FlightConnectionSearchQuery("[", regularExpression: true)
        precondition(!invalid.isValid && invalid.errorDescription != nil)
        let invalidResult = source.connectionProjection(matching: invalid)
        precondition(invalidResult.frame.live.isEmpty && invalidResult.error == invalid.errorDescription)
        let excessive = FlightConnectionSearchQuery(String(repeating: "a", count: 257), regularExpression: true)
        precondition(!excessive.isValid)

        testRegexTimeout()
    }

    private static func testCancellation(_ source: FlightMapData) async {
        let query = FlightConnectionSearchQuery("example")
        let task = Task {
            while !Task<Never, Never>.isCancelled { await Task.yield() }
            return source.connectionProjection(matching: query)
        }
        task.cancel()
        let result = await task.value
        precondition(result.error != nil)
        precondition(result.frame.live.isEmpty && result.frame.activity?.connections.isEmpty == true)
    }

    private static func testRegexTimeout() {
        let destination = String(repeating: "a", count: 20_000) + "!"
        let longHop = String(repeating: "b", count: 2_000) + " tail-marker"
        let frame = #"{"online":true,"live":[{"id":"slow","chain":"\#(longHop)","hops":["\#(longHop)"]}],"buckets":[],"activity":{"since":"2026-12-01T01:02:03Z","intervalSeconds":1,"coreMeter":false,"total":{"active":1,"recent":{"up":0,"down":0},"observed":{"up":1,"down":1}},"links":[],"connections":[{"id":"slow","routeID":"slow","destination":"\#(destination)","bytes":{"up":1,"down":1},"recent":{"up":0,"down":0}}]}}"#
        let source = try! FlightMapData.decodeLine(Data(frame.utf8))
        let literal = source.connectionProjection(matching: FlightConnectionSearchQuery("tail-marker")).frame
        precondition(literal.activity?.connections.map(\.id) == ["slow"])
        let query = FlightConnectionSearchQuery("(a+)+$", regularExpression: true)
        let started = ProcessInfo.processInfo.systemUptime
        let result = source.connectionProjection(matching: query)
        let elapsed = ProcessInfo.processInfo.systemUptime - started
        precondition(result.frame.live.isEmpty && result.frame.activity?.connections.isEmpty == true)
        precondition(result.error != nil && query.errorDescription == nil)
        precondition(elapsed < 1.0, "regex timeout took \(elapsed) seconds")
    }

    private static func testPartialAndFirstSampleSearch() throws {
        let source = try FlightMapData.decodeLine(Data(partialFixture.utf8))
        let query = FlightConnectionSearchQuery("partial.example")
        let projected = source.connectionProjection(matching: query).frame
        precondition(projected.live.map(\.id) == ["known"])
        precondition(projected.live[0].activeConnections == 1)
        precondition(projected.live[0].uploadBytes == 7 && projected.live[0].downloadBytes == 9)
        precondition(projected.live[0].recent == FlightVolume(up: 0, down: 0))
        precondition(projected.activity?.intervalSeconds == 0)
        precondition(projected.activity?.total.active == 2)
        precondition(projected.activity?.total.observed == FlightVolume(up: 12, down: 15))
        precondition(projected.activity?.connections.map(\.id) == ["known", "orphan"])
        precondition(projected.activity?.details["missing"]?.hosts.map(\.id) == ["partial.example"])
    }

    private static let fixture = #"""
    {"generatedAt":"2026-12-01T01:02:03Z","online":true,"liveError":"live","historyError":"history","geoNotice":"geo",
     "origins":[{"id":"CN","name":"China","countryCode":"CN"}],"preferredOriginID":"CN",
     "live":[
       {"id":"r1","chain":"Front Alpha → Leaf Omega","entry":{"id":"HK","name":"Hong Kong","countryCode":"HK"},"exit":{"id":"JP","name":"Japan via","countryCode":"JP"},"target":{"id":"US","name":"USA","countryCode":"US"},"uploadBytes":999,"downloadBytes":9999,"activeConnections":9,"hops":["Front Alpha","Leaf Omega"],"configuredFront":"Front Configured","recent":{"up":99,"down":999}},
       {"id":"r2","chain":"链二","target":{"id":"SG","name":"Singapore","countryCode":"SG"},"hops":["Leaf Omega"]},
       {"id":"zero","chain":"保留零值","target":{"id":"JP","name":"Japan","countryCode":"JP"},"hops":["C"]}
     ],
     "buckets":[{"start":"2026-12-01T00:00:00Z","end":"2026-12-01T01:00:00Z","chain":"历史","uploadBytes":7,"downloadBytes":8,"connections":1}],
     "activity":{"since":"2026-12-01T01:00:00Z","intervalSeconds":2,"coreMeter":true,
       "total":{"active":7,"recent":{"up":90,"down":900},"observed":{"up":900,"down":9000}},
       "links":[
         {"name":"Front Alpha","managed":true,"active":5,"recent":{"up":50,"down":500},"observed":{"up":500,"down":5000}},
         {"name":"Leaf Omega","managed":false,"active":5,"recent":{"up":50,"down":500},"observed":{"up":500,"down":5000}},
         {"name":"C","managed":true,"active":1,"recent":{"up":1,"down":1},"observed":{"up":1,"down":1}}
       ],
       "connections":[
         {"id":"match","routeID":"r1","destination":"a.example:443","network":"tcp","rule":"MATCH","inbound":"TUN","bytes":{"up":10,"down":100},"recent":{"up":1,"down":10}},
         {"id":"final","routeID":"r1","destination":"b.example:443","rule":"FINAL","bytes":{"up":5,"down":50},"recent":{"up":2,"down":20}},
         {"id":"lower","routeID":"r2","destination":"c.example:443","rule":"match","bytes":{"up":2,"down":20},"recent":{"up":1,"down":10}},
         {"id":"other","routeID":"r1","destination":"other.example:443","rule":"GeoSite","bytes":{"up":30,"down":300},"recent":{"up":3,"down":30}},
         {"id":"inner","routeID":"r1","destination":"inner.example:443","rule":"MATCH","inbound":"inner","bytes":{"up":40,"down":400},"recent":{"up":4,"down":40}},
         {"id":"spaced","routeID":"r1","destination":"space.example:443","rule":" MATCH","bytes":{"up":50,"down":500},"recent":{"up":5,"down":50}},
         {"id":"ip","routeID":"r2","destination":"dns.example:53","resolvedDestination":"[2001:db8::1]:53","network":"UDP","process":"Resolver","rule":"RuleSet","ruleGroup":"cn_ip","inbound":"dns-in","bytes":{"up":3,"down":30},"recent":{"up":4,"down":40}}
       ]}}
    """#

    private static func appRoutes() throws {
        let fixture = #"""
        {"generatedAt":"2026-12-01T01:02:03Z","online":true,
         "live":[
           {"id":"r1","chain":"AI → Stable → A","hops":["AI","Stable","A"],"entryIP":"198.51.100.41","entry":{"id":"HK","name":"HK"},"observedExit":{"ip":"192.0.2.10","at":"2026-12-01T01:02:00Z"}},
           {"id":"r2","chain":"Google → Stable → B","hops":["Google","Stable","B"],"observedExit":{"ip":"192.0.2.10","at":"2026-12-01T01:01:00Z"}},
           {"id":"r3","chain":"Media → C","hops":["Media","C"],"observedExit":{"ip":"2001:db8::1","at":"2026-12-01T01:01:00Z"}},
           {"id":"r4","chain":"Other → D","hops":["Other","D"]},
           {"id":"r5","chain":"DIRECT","hops":["DIRECT"]}
         ],"buckets":[],
         "activity":{"since":"2026-12-01T01:02:03Z","intervalSeconds":1,"coreMeter":true,
           "total":{"active":9,"recent":{"up":9,"down":9},"observed":{"up":9,"down":9}},"links":[],
           "connections":[
           {"id":"1","routeID":"r1","destination":"api.example:443","application":"Editor","process":"agent","rule":"RuleSet","ruleGroup":"ai","bytes":{"up":7,"down":9},"recent":{"up":2,"down":7}},
           {"id":"2","routeID":"r1","destination":"api.example:443","application":"Editor","process":"agent","rule":"RuleSet","ruleGroup":"ai","bytes":{"up":3,"down":5},"recent":{"up":3,"down":4}},
           {"id":"3","routeID":"r2","destination":"login.example:443","application":"Editor","process":"Helper","bytes":{"up":0,"down":0},"recent":{"up":0,"down":0}},
           {"id":"4","routeID":"r3","destination":"cdn.example:443","process":"Editor","rule":"Match","bytes":{"up":0,"down":0},"recent":{"up":0,"down":0}},
           {"id":"5","routeID":"r4","destination":"dev.example:443","process":"Editor","bytes":{"up":1,"down":2},"recent":{"up":0,"down":0}},
           {"id":"6","routeID":"r5","destination":"local.example:443","process":"Shell","bytes":{"up":0,"down":0},"recent":{"up":0,"down":0}},
           {"id":"7","routeID":"r1","destination":"other.example:443","process":"Shell","bytes":{"up":0,"down":0},"recent":{"up":0,"down":0}},
           {"id":"8","routeID":"r1","destination":"private.example:443","inbound":"Inner","process":"Internal","bytes":{"up":0,"down":0},"recent":{"up":0,"down":0}},
           {"id":"9","routeID":"r2","destination":"unknown.example:443","bytes":{"up":0,"down":0},"recent":{"up":0,"down":0}}
         ]}}
        """#
        let data = try FlightMapData.decodeLine(Data(fixture.utf8))
        func apps(_ text: String = "", regex: Bool = false, matchOnly: Bool = false) -> [FlightAppRoutes] {
            let result = data.connectionProjection(matching: FlightConnectionSearchQuery(text, regularExpression: regex),
                                                   matchOnly: matchOnly)
            precondition(result.error == nil)
            let routes = Dictionary(uniqueKeysWithValues: result.frame.live.map { ($0.id, $0) })
            return FlightAppRoutes.group(result.frame.activity?.connections ?? [], routes: routes)
        }
        let rows = apps()
        precondition(rows.map(\.id) == ["Editor", "Shell"])
        precondition(rows[0].nodes.count == 4 && rows[0].addresses.count == 2 && rows[0].hasGaps)
        precondition(rows[1].summary == "直连与代理并用" && rows[1].crossesRoutes)
        let shared = apps("192.0.2.10")[0]
        precondition(shared.summary == "多节点 · 同一观测 IP" && shared.nodes == ["A", "B"])
        let byEntry = apps("198.51.100.41")
        precondition(byEntry[0].count == 2 && byEntry[0].paths.first?.id.entryIP == "198.51.100.41")
        precondition(apps("^HK$", regex: true)[0].entryIPs == ["198.51.100.41"])
        let twins = fixture.replacingOccurrences(of: "Google → Stable → B", with: "AI → Stable → A")
            .replacingOccurrences(of: #"["Google","Stable","B"]"#,
                                  with: #"["AI","Stable","A"],"entryIP":"198.51.100.42","entry":{"id":"HK","name":"HK"}"#)
        let twinFrame = try FlightMapData.decodeLine(Data(twins.utf8))
        let twinRoutes = Dictionary(uniqueKeysWithValues: twinFrame.live.map { ($0.id, $0) })
        let pair = FlightAppRoutes.group(twinFrame.activity!.connections.filter { ["r1","r2"].contains($0.routeID) },
                                         routes: twinRoutes).first { $0.id == "Editor" }!
        precondition(pair.crossesRoutes && pair.paths.count == 2 && pair.addresses.count == 1)
        precondition(pair.summary == "2 个接入 IP · 同一观测出口")
        precondition(pair.paths.map(\.id.entryIP) == ["198.51.100.41", "198.51.100.42"])
        precondition(shared.count == 3 && shared.paths[0].requests.count == 1)
        let request = shared.paths[0].requests[0]
        precondition(request.id.rule == "RuleSet · ai" && request.count == 2 && request.id.route == "r1")
        precondition(request.recent == FlightVolume(up: 5, down: 11))
        precondition(apps(#"^(dev|api)\."#, regex: true)[0].summary == "多节点 · 出口待确认")
        precondition(apps("editor")[0].count == 5 && apps("2001:db8::1")[0].nodes == ["C"])
        precondition(apps(matchOnly: true)[0].count == 1 && !apps(matchOnly: true)[0].crossesRoutes)
        precondition(data.historicalOnly().activity == nil && data.historicalOnly().live.isEmpty)
    }

    private static let partialFixture = #"""
    {"generatedAt":"2026-12-01T01:02:03Z","online":true,
     "live":[{"id":"known","chain":"Front → Leaf","hops":["Front","Leaf"]}],"buckets":[],
     "activity":{"since":"2026-12-01T01:02:03Z","intervalSeconds":0,"coreMeter":true,
       "total":{"active":9,"recent":{"up":99,"down":99},"observed":{"up":99,"down":99}},"links":[],
       "connections":[
         {"id":"known","routeID":"known","destination":"partial.example:443","bytes":{"up":7,"down":9},"recent":{"up":0,"down":0}},
         {"id":"orphan","routeID":"missing","destination":"partial.example:8443","bytes":{"up":5,"down":6},"recent":{"up":0,"down":0}}
       ]}}
    """#
}

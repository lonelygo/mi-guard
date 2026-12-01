import Foundation

@main
private enum FlightAuditTests {
    static func main() throws {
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
        precondition(audit.activity?.links.map(\.name) == ["A", "B", "C"])
        precondition(audit.activity?.usage(for: "A")?.observed == FlightVolume(up: 15, down: 150))
        precondition(audit.activity?.usage(for: "B")?.observed == FlightVolume(up: 17, down: 170))
        precondition(audit.activity?.usage(for: "C")?.observed == FlightVolume(up: 0, down: 0))
        precondition(audit.activity?.usage(for: "C")?.managed == true)
        precondition(audit.activity?.details["r1"]?.hosts.map(\.id) == ["b.example", "a.example"])

        let r1 = audit.live.first { $0.id == "r1" }!
        precondition(r1.uploadBytes == 15 && r1.downloadBytes == 150 && r1.activeConnections == 2)
        precondition(r1.recent == FlightVolume(up: 3, down: 30) && r1.hops == ["A", "B"])
        precondition(r1.entry == source.live[0].entry && r1.target == source.live[0].target)
        let r2 = audit.live.first { $0.id == "r2" }!
        precondition(r2.uploadBytes == 2 && r2.downloadBytes == 20 && r2.activeConnections == 1)
        precondition(audit.live.map(\.id) == ["r1", "r2"])
        print("Flight audit tests passed")
    }

    private static let fixture = #"""
    {"generatedAt":"2026-12-01T01:02:03Z","online":true,"liveError":"live","historyError":"history","geoNotice":"geo",
     "origins":[{"id":"CN","name":"China","countryCode":"CN"}],"preferredOriginID":"CN",
     "live":[
       {"id":"r1","chain":"链一","entry":{"id":"HK","name":"Hong Kong","countryCode":"HK"},"target":{"id":"US","name":"USA","countryCode":"US"},"uploadBytes":999,"downloadBytes":9999,"activeConnections":9,"hops":["A","B"],"recent":{"up":99,"down":999}},
       {"id":"r2","chain":"链二","target":{"id":"SG","name":"Singapore","countryCode":"SG"},"hops":["B"]},
       {"id":"zero","chain":"保留零值","target":{"id":"JP","name":"Japan","countryCode":"JP"},"hops":["C"]}
     ],
     "buckets":[{"start":"2026-12-01T00:00:00Z","end":"2026-12-01T01:00:00Z","chain":"历史","uploadBytes":7,"downloadBytes":8,"connections":1}],
     "activity":{"since":"2026-12-01T01:00:00Z","intervalSeconds":2,"coreMeter":true,
       "total":{"active":7,"recent":{"up":90,"down":900},"observed":{"up":900,"down":9000}},
       "links":[
         {"name":"A","managed":true,"active":5,"recent":{"up":50,"down":500},"observed":{"up":500,"down":5000}},
         {"name":"B","managed":false,"active":5,"recent":{"up":50,"down":500},"observed":{"up":500,"down":5000}},
         {"name":"C","managed":true,"active":1,"recent":{"up":1,"down":1},"observed":{"up":1,"down":1}}
       ],
       "connections":[
         {"id":"match","routeID":"r1","destination":"a.example:443","rule":"MATCH","inbound":"TUN","bytes":{"up":10,"down":100},"recent":{"up":1,"down":10}},
         {"id":"final","routeID":"r1","destination":"b.example:443","rule":"FINAL","bytes":{"up":5,"down":50},"recent":{"up":2,"down":20}},
         {"id":"lower","routeID":"r2","destination":"c.example:443","rule":"match","bytes":{"up":2,"down":20},"recent":{"up":1,"down":10}},
         {"id":"other","routeID":"r1","destination":"other.example:443","rule":"GeoSite","bytes":{"up":30,"down":300},"recent":{"up":3,"down":30}},
         {"id":"inner","routeID":"r1","destination":"inner.example:443","rule":"MATCH","inbound":"inner","bytes":{"up":40,"down":400},"recent":{"up":4,"down":40}},
         {"id":"spaced","routeID":"r1","destination":"space.example:443","rule":" MATCH","bytes":{"up":50,"down":500},"recent":{"up":5,"down":50}}
       ]}}
    """#
}

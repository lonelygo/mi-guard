import Foundation

/// All grouping is local to one filtered snapshot. A live leaf is known from
/// the core. Its last observed public IP is a separate, weaker signal.
struct FlightAppRoutes: Identifiable {
    struct Path: Identifiable {
        struct Key: Hashable {
            let hops: [String]
            let chain: String
            let front: String?
            let ip: String?
            let entryIP: String?
            let entry: FlightPlace?
        }

        struct Request: Identifiable {
            struct Key: Hashable {
                let route: String
                let destination: String
                let rule: String?
                let network: String?
                let process: String?
            }

            let id: Key
            let count: Int
            let recent: FlightVolume
        }

        let id: Key
        let observedExit: FlightObservedExit?
        let hasProxy: Bool
        let requests: [Request]
        var node: String? { id.hops.last.flatMap { $0.isEmpty ? nil : $0 } }
        var isDirect: Bool { node?.uppercased() == "DIRECT" }

        init(id: Key, connections: [FlightConnection], routes: [String: FlightRoute]) {
            self.id = id
            hasProxy = connections.contains { routes[$0.routeID]?.hasProxy == true }
            observedExit = connections.compactMap { routes[$0.routeID]?.observedExit }.max { $0.at < $1.at }
            let byRequest = Dictionary(grouping: connections) { connection in
                Request.Key(route: connection.routeID, destination: connection.destination, rule: connection.matchedRule,
                            network: connection.network, process: connection.process)
            }
            requests = byRequest.map { key, rows in
                Request(id: key, count: rows.count, recent: rows.reduce(FlightVolume(up: 0, down: 0)) { total, row in
                    FlightVolume(up: FlightMapData.addBytes(total.up, row.recent.up),
                                 down: FlightMapData.addBytes(total.down, row.recent.down))
                })
            }.sorted {
                let a = $0.id, b = $1.id
                return (a.destination, a.rule ?? "", a.process ?? "", a.network ?? "", a.route) <
                    (b.destination, b.rule ?? "", b.process ?? "", b.network ?? "", b.route)
            }
        }
    }

    let id: String
    let count: Int
    let paths: [Path]
    let nodes: Set<String>
    let addresses: Set<String>
    let entryIPs: Set<String>
    var crossesRoutes: Bool { nodes.count > 1 || addresses.count > 1 || entryIPs.count > 1 }
    var hasGaps: Bool { paths.contains { $0.observedExit == nil } }

    var summary: String {
        if addresses.count > 1 { return "\(addresses.count) 个观测 IP" + (hasGaps ? " · 部分未知" : "") }
        if entryIPs.count > 1 && !paths.contains(where: \.isDirect) {
            return "\(entryIPs.count) 个接入 IP · " + (hasGaps ? "出口待确认" : "同一观测出口")
        }
        if nodes.count > 1 {
            if paths.contains(where: \.isDirect) { return "直连与代理并用" }
            return hasGaps ? "多节点 · 出口待确认" : "多节点 · 同一观测 IP"
        }
        if paths.allSatisfy(\.isDirect) { return "直连" }
        if hasGaps { return "出口待确认" }
        return "1 个观测 IP"
    }

    static func group(_ connections: [FlightConnection], routes: [String: FlightRoute]) -> [Self] {
        var byApp = [String: [FlightConnection]]()
        for item in connections {
            guard item.inbound?.uppercased() != "INNER", routes[item.routeID] != nil,
                  let name = item.application ?? item.process, !name.isEmpty else { continue }
            byApp[name, default: []].append(item)
        }
        return byApp.map { name, rows in
            let groups = Dictionary(grouping: rows) { row in
                let route = routes[row.routeID]
                return Path.Key(hops: route?.hops ?? [], chain: route?.chain ?? "",
                                front: route?.configuredFront, ip: route?.observedExit?.ip,
                                entryIP: route?.entryIP, entry: route?.entry)
            }
            let paths = groups.map { Path(id: $0.key, connections: $0.value, routes: routes) }.sorted {
                ($0.id.chain, $0.id.ip ?? "", $0.id.entryIP ?? "") < ($1.id.chain, $1.id.ip ?? "", $1.id.entryIP ?? "")
            }
            return Self(id: name, count: rows.count, paths: paths, nodes: Set(paths.compactMap(\.node)),
                        addresses: Set(paths.compactMap { $0.observedExit?.ip }),
                        entryIPs: Set(paths.compactMap { $0.id.entryIP }))
        }.sorted {
            let left = $0.addresses.count > 1 ? 0 : $0.crossesRoutes ? 1 : 2
            let right = $1.addresses.count > 1 ? 0 : $1.crossesRoutes ? 1 : 2
            return (left, $0.id) < (right, $1.id)
        }
    }
}

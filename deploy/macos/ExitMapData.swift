import Foundation

struct ExitMapReport: Decodable, Sendable {
    let generatedAt: Date
    let online: Bool
    let groups: [Group]?
    let nodes: [Node]
    let changes: [Change]
    let warnings: [String]?
    let probeBytes: Int64
    let remainingBytes: Int64?
    let allowOverBudget: Bool

    struct Group: Decodable, Sendable, Identifiable {
        let name, current: String
        let nodes: [String]
        let chain, expected: String?
        let surveyCount: Int
        var id: String { name }
    }

    struct Node: Decodable, Sendable, Identifiable {
        let name: String
        let chain: String?
        let groups: [String]
        var selected: [String]?
        let trace, lastAttempt: ExitReading?
        let measurement: Measurement?
        let changedAt: Date?
        var id: String { (chain ?? "") + "\0" + name }
        var downloadEntries: [ProxyEntry] { measurement?.entries ?? [] }
        var sameEntry: Bool {
            downloadEntries.count == 1 && downloadEntries.first?.ip == trace?.entryIP
        }
        func matches(_ term: String) -> Bool {
            let fields = [name, chain, trace?.cf, trace?.colo, trace?.google, trace?.entryIP, trace?.entryCountry]
            return fields.compactMap { $0 }.contains { $0.localizedCaseInsensitiveContains(term) }
                || downloadEntries.contains { $0.label.localizedCaseInsensitiveContains(term) }
        }
        var mismatch: Bool {
            guard let cf = trace?.cf, let google = trace?.google else { return false }
            return cf != google
        }
        var beforeChange: Bool {
            guard let changedAt, let test = measurement else { return false }
            return test.at < changedAt
        }
        func stale(at date: Date) -> Bool {
            guard let at = trace?.traceAt else { return false }
            return date.timeIntervalSince(at) > 86_400
        }
    }

    struct Measurement: Decodable, Sendable {
        let at: Date
        let kind: String
        let streams: Int
        let bytes: Int64
        let mbps: Double?
        let delayMs: Int?
        var entries: [ProxyEntry]? = nil
        var method: String {
            switch kind {
            case "quick": return "快筛"
            case "confirm": return "复测"
            case "sweep": return "完整扫描"
            default: return "手动测速"
            }
        }
    }

    struct Change: Decodable, Identifiable, Sendable {
        let id, before, after: String
        let at: Date
        let chain: String?
        let members: [Member]
        struct Member: Decodable, Sendable {
            let previous, current: ExitObservation
            let source: String
        }
    }

    func canSurvey(_ group: Group) -> Bool {
        guard online, let remainingBytes, group.surveyCount > 0, group.chain == nil else { return false }
        return allowOverBudget || remainingBytes >= probeBytes
    }
}

/// Address identity never comes from an alias, a protocol prefix, the colo or
/// the Google result. A missing IP is a separate list, never an extra exit.
struct ExitMapAddress: Identifiable {
    let id: String
    let nodes: [ExitMapReport.Node]
    let city: ExitUSCity?

    init(id: String, nodes: [ExitMapReport.Node], locate: (String) -> ExitUSCity? = ExitUSCity.lookup) {
        self.id = id
        self.nodes = nodes
        // Only enrich unambiguous CF US observations. Never use a group
        // name, the CF serving data center or a different IP as a proxy.
        city = !id.isEmpty && Set(nodes.compactMap { $0.trace?.cf }) == ["US"] ? locate(id) : nil
    }

    var missing: Bool { id.isEmpty }
    var entryCount: Int {
        // Count peer addresses once, irrespective of stream count. Do not
        // associate pre-change measurements with the newly observed exit.
        var ips = Set(nodes.compactMap { $0.trace?.entryIP })
        for node in nodes where !node.beforeChange {
            ips.formUnion(node.downloadEntries.map(\.ip))
        }
        return ips.count
    }
    var countries: [String] { Array(Set(nodes.compactMap { $0.trace?.cf })).sorted() }
    var location: String? { countries.count == 1 ? countries.first : nil }
    var markerID: String? { city.map { "US/\($0.state)/\($0.name)" } ?? location }
    var mismatch: Bool { nodes.contains(where: \.mismatch) }
    var hasSelection: Bool { nodes.contains { $0.selected?.isEmpty == false } }
    var google: String {
        let names = Set(nodes.map { $0.trace?.google ?? "未确认" })
        return names.sorted().joined(separator: " / ")
    }
    var colos: String { Set(nodes.compactMap { $0.trace?.colo }).sorted().joined(separator: " / ") }
}

struct ExitMapFilter: Equatable {
    var final = false
    var group = ""
    var search = ""
    var mismatchesOnly = false
    var country: String?
    var selectedIP: String?
    var exactIP: String?

    mutating func select(_ region: ExitMapIndex.Region) {
        if country == region.country && region.city == nil {
            country = nil
            selectedIP = nil
        } else {
            country = region.country
            selectedIP = region.firstIP
        }
    }

    mutating func select(_ row: ExitMapAddress) {
        if row.city != nil { country = "US" }
        selectedIP = row.id
    }

    mutating func locate(_ change: ExitMapReport.Change) {
        // A historical address may have disappeared. Never fall through to
        // the first unrelated address when following a notification.
        self = ExitMapFilter(final: change.chain != nil, search: change.after, selectedIP: change.after, exactIP: change.after)
    }
}

struct ExitMapIndex {
    let addresses: [ExitMapAddress]
    let visible: [ExitMapAddress]
    let selection: ExitMapAddress?
    let observed, total: Int
    var independent: Int { visible.filter { !$0.missing }.count }
    var differences: Int { visible.filter(\.mismatch).count }
    var hasCities: Bool { addresses.contains { $0.city != nil } }
    var usDetail: Bool {
        hasCities && visible.contains { $0.city != nil } && visible.allSatisfy { $0.location == nil || $0.location == "US" }
    }
    var missingCities: Int { visible.filter { $0.location == "US" && $0.city == nil }.count }

    init(report: ExitMapReport, filter: ExitMapFilter, locate: (String) -> ExitUSCity? = ExitUSCity.lookup) {
        let candidates = report.nodes.compactMap { node -> ExitMapReport.Node? in
            guard (node.chain != nil) == filter.final else { return nil }
            if filter.group.isEmpty { return node }
            guard node.groups.contains(filter.group) else { return nil }
            var scoped = node
            scoped.selected = node.selected?.filter { $0 == filter.group }
            return scoped
        }
        let term = filter.search.trimmingCharacters(in: .whitespacesAndNewlines)
        // A search finds the complete IP cluster so its siblings remain visible.
        let measuredCountries = Set(candidates.compactMap { $0.measurement != nil ? $0.trace?.cf : nil })
        let matches = Dictionary(grouping: candidates, by: { $0.trace?.ip ?? "" }).compactMap { ip, nodes -> ExitMapAddress? in
            let row = ExitMapAddress(id: ip, nodes: nodes, locate: locate)
            if filter.mismatchesOnly && !row.mismatch { return nil }
            if term == filter.exactIP { return ip == term ? row : nil }
            if term.isEmpty || ip.localizedCaseInsensitiveContains(term) { return row }
            if let city = row.city, city.title.localizedCaseInsensitiveContains(term)
                || city.stateName.localizedCaseInsensitiveContains(term) { return row }
            return nodes.contains { $0.matches(term) } ? row : nil
        }.sorted { a, b in
            if a.missing != b.missing { return !a.missing }
            let aMeasured = measuredCountries.contains(a.location ?? "")
            let bMeasured = measuredCountries.contains(b.location ?? "")
            if aMeasured != bMeasured { return aMeasured }
            if a.location != b.location { return (a.location ?? "") < (b.location ?? "") }
            if a.hasSelection != b.hasSelection { return a.hasSelection }
            return a.id.localizedStandardCompare(b.id) == .orderedAscending
        }
        addresses = matches
        visible = matches.filter { filter.country == nil || $0.location == filter.country }
        total = visible.reduce(0) { $0 + $1.nodes.count }
        observed = total - (visible.first(where: \.missing)?.nodes.count ?? 0)
        selection = visible.first { $0.id == filter.selectedIP } ?? visible.first
    }

    struct Region: Identifiable {
        let id: String
        let count: Int
        let mismatch: Bool
        var city: ExitUSCity?
        var firstIP: String?
        var country: String { city == nil ? id : "US" }
        var coordinate: FlightCoordinate? { city?.coordinate ?? FlightOrigins.coordinate(for: country) }
    }

    var regions: [Region] {
        // In a city view an unresolved US address stays in the list. A
        // country centroid among city pins would look like a third city.
        let cityView = usDetail, known = hasCities
        let pins = addresses.filter { row in
            if cityView { return row.city != nil }
            return !row.missing && row.markerID != nil && !(known && row.markerID == "US")
        }
        return Dictionary(grouping: pins, by: { $0.markerID ?? "" })
            .map { key, rows in
                Region(id: key, count: rows.count, mismatch: rows.contains(where: \.mismatch),
                       city: rows.first?.city, firstIP: rows.first?.id)
            }
            .sorted { $0.id < $1.id }
    }
}

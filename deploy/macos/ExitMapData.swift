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
    var missing: Bool { id.isEmpty }
    var countries: [String] { Array(Set(nodes.compactMap { $0.trace?.cf })).sorted() }
    var location: String? { countries.count == 1 ? countries.first : nil }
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
    var independent: Int { addresses.filter { !$0.missing }.count }
    var differences: Int { addresses.filter(\.mismatch).count }

    init(report: ExitMapReport, filter: ExitMapFilter) {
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
            let row = ExitMapAddress(id: ip, nodes: nodes)
            if filter.mismatchesOnly && !row.mismatch { return nil }
            if term == filter.exactIP { return ip == term ? row : nil }
            if term.isEmpty || ip.localizedCaseInsensitiveContains(term) { return row }
            return nodes.contains { node in
                [node.name, node.chain, node.trace?.cf, node.trace?.colo, node.trace?.google].compactMap { $0 }
                    .contains { $0.localizedCaseInsensitiveContains(term) }
            } ? row : nil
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
        total = matches.reduce(0) { $0 + $1.nodes.count }
        observed = total - (matches.first(where: \.missing)?.nodes.count ?? 0)
        visible = matches.filter { filter.country == nil || $0.location == filter.country }
        selection = visible.first { $0.id == filter.selectedIP } ?? visible.first
    }

    struct Region: Identifiable {
        let id: String
        let count: Int
        let mismatch: Bool
    }

    var regions: [Region] {
        Dictionary(grouping: addresses.filter { !$0.missing && $0.location != nil }, by: { $0.location ?? "" })
            .map { Region(id: $0.key, count: $0.value.count, mismatch: $0.value.contains(where: \.mismatch)) }
            .sorted { $0.id < $1.id }
    }
}

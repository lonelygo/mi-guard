import Foundation

struct DashboardSnapshot: Decodable, Sendable {
    let budgetBytes: Int64
    /// Includes pending reservations. Settled traffic is usedBytes - pendingBytes.
    let usedBytes: Int64
    let pendingBytes: Int64
    let cycleStart: Date
    let cycleEnd: Date
    let lastSweep: Date?
    let samples: [LedgerSample]
    let groups: [LedgerGroup]
    /// Optional for dashboards reading a v0.1.x helper.
    let decisions: [DecisionRecord]?
    let selectedDecision: DecisionRecord?
    let decisionWarning: String?
    var egressWarning: String? = nil
    // Older helpers always enforced the configured cap.
    var allowOverBudget: Bool? = nil

    var budgetPolicyLabel: String {
        if allowOverBudget == true { return "允许超额" }
        return usedBytes >= budgetBytes ? "已达上限" : "到额即停"
    }

    var overageBytes: Int64 { max(0, usedBytes - max(0, budgetBytes)) }

    var decisionHistory: [DecisionRecord] { decisions ?? [] }

    static var decoder: JSONDecoder {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .custom { decoder in
            let container = try decoder.singleValueContainer()
            let text = try container.decode(String.self)
            let format = Date.ISO8601FormatStyle(includingFractionalSeconds: text.contains("."))
            guard let date = try? format.parse(text) else {
                throw DecodingError.dataCorruptedError(in: container, debugDescription: "Expected an RFC 3339 timestamp")
            }
            return date
        }
        return decoder
    }

    static func decode(_ data: Data) throws -> DashboardSnapshot { try decoder.decode(Self.self, from: data) }
}

struct DecisionRecord: Decodable, Hashable, Identifiable, Sendable {
    let id: String
    let at: Date
    let source: String
    let group: String
    let chain: String?
    let before: String?
    let after: String?
    let action: String
    let reason: String?
    let trigger: String?
    let nearBestPct: Double?
    let thresholdMbps: Double?
    let minMbps: Double?
    let latencyMeanMS: Double?
    let latencySamples: Int?
    let latencyFactor: Double?
    let latencyThresholdMS: Double?
    let candidates: [DecisionCandidate]?
    let followers: [DecisionFollower]?
    var expectedCountry: String? = nil
    var currentGoogle: GoogleRegionObservation? = nil

    var evidence: [DecisionCandidate] { candidates ?? [] }
    var followResults: [DecisionFollower] { followers ?? [] }
}

struct DecisionCandidate: Decodable, Hashable, Sendable {
    let node: String
    let provider: String?
    let kind: String?
    let observedAt: Date?
    let target: String?
    let mbps: Double?
    let latencyMS: Int?
    let attempts: Int?
    let failures: Int?
    let streams: Int?
    let requestedBytes: Int64?
    let bytes: Int64?
    let stage: String?
    let status: String?
    let rank: Int?
    let preferredBand: Bool?
    let strategyAttempts: Int?
    let strategyFailures: Int?
    let historyAttempts: Int?
    let historyFailures: Int?
    let historySamples: Int?
    let historyP25Mbps: Double?
    let validationOrder: Int?
    let validation: String?
    let selected: Bool?
    var google: GoogleRegionObservation? = nil
}

struct DecisionFollower: Decodable, Hashable, Identifiable, Sendable {
    var id: String { group }
    let group: String
    let before: String?
    let after: String?
    let action: String
    let reason: String?
}

struct LedgerSample: Decodable, Hashable, Sendable {
    let time: Date
    let node: String
    let provider: String
    let scope: String
    let kind: String
    let mbps: Double
    let latencyMS: Int
    let bytes: Int64
    let attempts: Int
    let failures: Int
    let error: String
    /// Zero for samples recorded without a download profile.
    let streams: Int
    let requestedBytes: Int64
    let target: String

    var successful: Bool {
        error.isEmpty && failures == 0 && mbps.isFinite && mbps > 0
    }
}

struct LedgerGroup: Decodable, Hashable, Sendable {
    let name: String
    let chain: String
    let configured: Bool
    /// The selection recorded at lastSeen.
    let node: String
    let since: Date?
    let lastSeen: Date?
    let guardSelected: Bool
    let longestNode: String
    let longestSeconds: Double
    var role: LedgerGroupRole? = nil
    var egress: ExitObservation? = nil
    var longestEgress: ExitObservation? = nil
    var expectedCountry: String? = nil
    var memberGoogle: GoogleRegionObservation? = nil
    var finalGoogle: GoogleRegionObservation? = nil

    var effectiveRole: LedgerGroupRole { role ?? (configured ? .managed : .observed) }
    var canProbeExit: Bool { effectiveRole == .managed || effectiveRole == .follower }
    var managedRouteLabel: String {
        if !chain.isEmpty { return "前置组 · " + chain }
        return expectedCountry == nil ? "手动策略组" : "独立直出组"
    }
}

enum LedgerGroupRole: String, Decodable, Hashable, Sendable {
    case managed, follower, observed
}

struct ExitObservation: Decodable, Hashable, Sendable {
    let at: Date
    let group: String
    let chain: String?
    let node: String
    let ip: String
    let country: String?
    let colo: String?
    let warp: String?
    var google: GoogleRegionObservation? = nil

    var chainName: String { chain ?? "" }
}

struct GoogleRegionObservation: Decodable, Hashable, Sendable {
    let at: Date
    let country: String?
    let status: String
    var reason: String? = nil

    var observedCountry: String? {
        guard status == "observed", let country, !country.isEmpty else { return nil }
        return country
    }
}

struct ExitProbeInventory: Decodable, Hashable, Sendable {
    let groups: [ExitProbeGroup]
}

struct ExitProbeGroup: Decodable, Hashable, Identifiable, Sendable {
    var id: String { name + "\u{0}" + chain }
    let name: String
    let chain: String
    let node: String
    let nodes: [String]
    var issue: String? = nil
}

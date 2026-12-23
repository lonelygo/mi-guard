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
    var monitor: DashboardMonitor? = nil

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

struct ProxyEntry: Decodable, Hashable, Sendable, Identifiable {
    let ip: String
    let country: String?
    let streams: Int
    var id: String { ip }
    var label: String { "\(country ?? "地区未知")  \(ip)" + (streams > 1 ? "  ×\(streams)" : "") }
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
    var entries: [ProxyEntry]? = nil

    var successful: Bool {
        error.isEmpty && failures == 0 && mbps.isFinite && mbps > 0
    }
}

struct SelectorControl: Decodable, Hashable, Sendable {
    let manualNode, mode, node: String?
    let until: Date?
    let allowHardFailure: Bool?

    func isPinned(_ current: String, at now: Date) -> Bool {
        mode == "pin" && node == current && (until ?? .distantPast) > now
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

    var control: SelectorControl? = nil
    var followGroup: String? = nil
    var ipAffinity: String? = nil
    var ipAffinityMaxAgeSeconds: Double? = nil
    var excludeRegex: String? = nil
    var probeOnly: Bool? = nil
    var manualBandwidthPct: Double? = nil
    var manualLatencyPct: Double? = nil

    var effectiveRole: LedgerGroupRole { role ?? (configured ? .managed : .observed) }
    var canProbeExit: Bool { effectiveRole == .managed || effectiveRole == .follower }
    var managedRouteLabel: String {
        if !chain.isEmpty { return "前置组 · " + chain }
        return followGroup.map { "主组 → " + $0 } ?? "独立直出组"
    }
}

enum LedgerGroupRole: String, Decodable, Hashable, Sendable {
    case managed, follower, observed
}

struct DashboardMonitor: Decodable, Sendable {
    let running, readError: Bool?
    let jobs: [Job]

    struct Job: Decodable, Sendable, Identifiable {
        let kind, group, state: String
        let chain, country, expected: String?
        let at, next, lastValid: Date?
        let count, total: Int?
        let shortfall: Int64?
        let overdue: Bool?

        var id: String { [kind, group, chain ?? ""].joined(separator: "\0") }
        var title: String {
            switch kind {
            case "heartbeat": return "心跳"
            case "quick": return "快筛"
            case "sweep": return "完整扫描"
            case "stability": return "长连接"
            case "appWatch": return "日志观测"
            case "google": return chain == nil ? "Google 直出" : "Google 链尾"
            default: return kind
            }
        }
        var result: String {
            switch state {
            case "ok":
                if let country { return country }
                if let total, total > 1 { return "\(count ?? 0)/\(total) 成功" }
                return "正常"
            case "mismatch": return "\(country ?? "未知")，预期 \(expected ?? "未知")"
            case "failed": return "失败"
            case "partial": return "\(count ?? 0)/\(total ?? 0) 成功"
            case "unknown": return "未确认"
            case "timeout": return "超时"
            case "rate_limited": return "限流"
            case "route": return "路径未确认"
            case "history": return "账本不可用"
            case "candidates": return "候选不可用"
            case "interrupted": return kind == "appWatch" ? "观测中断" : "扫描中断"
            case "logMissing": return "等待日志文件"
            case "logError": return "无法读取日志"
            case "network": return "网络异常"
            case "format": return "解析失败"
            case "http": return "请求失败"
            case "budget": return "额度不足"
            case "running": return "扫描中"
            case "waiting": return "待记录"
            default: return "未确认"
            }
        }
        var needsAttention: Bool {
            overdue == true || (shortfall ?? 0) > 0 || !["ok", "running", "waiting", "logMissing"].contains(state)
        }
    }

    var summary: String {
        if running == false { return "后台未运行，记录已停止更新" }
        if readError == true || running == nil { return "无法读取完整状态" }
        let beats = jobs.filter { $0.kind == "heartbeat" }
        let ok = beats.filter { $0.state == "ok" && !$0.needsAttention }.count
        var parts = ["心跳 \(ok)/\(beats.count)"]
        let issues = jobs.filter(\.needsAttention)
        if issues.contains(where: { ($0.shortfall ?? 0) > 0 || $0.state == "budget" }) {
            parts.append("额度不足")
        }
        let late = issues.filter { $0.overdue == true }.count
        if late > 0 { parts.append("\(late) 项逾期") }
        let region = issues.filter { $0.kind == "google" && $0.state == "mismatch" }.count
        if region > 0 { parts.append("\(region) 条地区异常") }
        if issues.isEmpty {
            parts.append(jobs.contains { $0.state == "waiting" } ? "等待巡检记录" : "后台运行中")
        } else if parts.count == 1 {
            parts.append("\(issues.count) 项需关注")
        }
        return parts.joined(separator: " · ")
    }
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
    var entry: ProxyEntry? = nil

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

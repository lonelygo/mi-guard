import Foundation

struct ExitScoreBoard: Decodable, Sendable {
    let from, until: Date
    let groups: [ExitScoreGroup]
    let warnings: [String]?
}

struct ExitScoreGroup: Decodable, Identifiable, Sendable {
    let name, path, chain, target, current: String
    let live, canSurvey: Bool
    let recentIPs, matchingIPs, switches, same, changed, unverified, drifts: Int
    let nodes, addresses: [ExitScoreRow]
    let transitions: [ExitScoreTransition]?

    var id: String { name + "\u{0}" + path }
    var title: String {
        let detail: String
        switch path {
        case "front": detail = "前置"
        case "final": detail = "最终出口"
        default: detail = "直出"
        }
        return "\(name) · \(detail)"
    }
    var selectable: Bool { live && path == "direct" }
    var memberNames: Set<String> { Set(nodes.filter(\.present).map(\.name)) }
}

struct ExitScoreRow: Decodable, Identifiable, Sendable {
    let name, status: String
    let present: Bool
    let matched, mismatched, unknown, unpaired, compared, different: Int
    let changes, cfChanges, streak, days: Int
    let firstAt, since, lastMismatch: Date?
    let latest, lastChange, lastTrace: ExitReading?
    let countries: [String: Int]?
    let bins: [ExitScoreBin]?
    let evidence: [ExitReading]?
    let related: [String]
    let pulses, pulseFailures, pulseMs, sweeps, sweepFailures: Int
    let mbps, delayMs: Double

    var id: String { name }
    var known: Int { matched + mismatched }
    var ratio: Double? { known == 0 ? nil : Double(matched) / Double(known) }
    var score: String {
        guard let ratio else { return "—" }
        if matched == known { return "100%" }
        if matched == 0 { return "0%" }
        if ratio >= 0.999 { return ">99.9%" }
        if ratio < 0.001 { return "<0.1%" }
        return String(format: "%.1f%%", ratio * 100)
    }
    var label: String {
        switch status {
        case "matched": return "符合"
        case "mismatch": return "不符"
        case "stale": return "已过期"
        case "unknown": return latest?.google == nil ? "未确认" : "未设目标"
        default: return "未测"
        }
    }
}

struct ExitScoreBin: Decodable, Sendable {
    let hit, miss, unknown: Int
}

struct ExitReading: Decodable, Sendable {
    let at: Date
    let node: String
    let source, ip, cf, google, colo, reason: String?
    let traceAt: Date?

    var sourceLabel: String {
        switch source {
        case "current": return "巡检"
        case "survey": return "补测"
        case "manual": return "手动"
        case "candidate": return "候选"
        case "decision": return "决策"
        case "snapshot": return "旧版快照"
        default: return "观测"
        }
    }
    var country: String {
        if let google { return google }
        switch reason {
        case "budget": return "额度不足"
        case "rate_limited": return "限流"
        case "timeout": return "超时"
        case "route": return "路径未确认"
        case "http": return "请求异常"
        case "format": return "解析失败"
        case "network": return "网络异常"
        case nil: return "未测"
        default: return "未确认"
        }
    }
}

struct ExitScoreTransition: Decodable, Sendable {
    let at: Date
    let before, after, fromIP, toIP, source: String
    let trigger: String?

    var verdict: String {
        if fromIP.isEmpty || toIP.isEmpty { return "无法确认" }
        return fromIP == toIP ? "IP 相同" : "IP 变化"
    }
    var cause: String {
        switch trigger {
        case "countryRecovery": return "地区恢复"
        case "hardFailure": return "心跳失败"
        case "slowConfirmation": return "持续降速"
        case "scheduledSweep": return "完整扫描"
        default: return source == "observed" ? "外部切换" : "已记录切换"
        }
    }
}

struct ExitSurvey: Decodable, Sendable {
    let total, checked, unknown, withoutIP: Int
}

enum ExitScoreExport {
    // A JSON string is also a double-quoted YAML scalar. Emit only explicit
    // live choices; preserve exact names, flags, quotes and backslashes.
    static func proxies(_ group: ExitScoreGroup, selection: Set<String>) -> String? {
        guard group.selectable, !selection.isEmpty, selection.isSubset(of: group.memberNames) else { return nil }
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.withoutEscapingSlashes]
        var lines = ["proxies:"]
        for row in group.nodes where selection.contains(row.name) {
            guard !row.name.isEmpty, !row.name.unicodeScalars.contains(where: {
                CharacterSet.controlCharacters.contains($0) || CharacterSet.newlines.contains($0)
            }), let data = try? encoder.encode(row.name) else { return nil }
            lines.append("  - " + String(decoding: data, as: UTF8.self))
        }
        return lines.joined(separator: "\n")
    }

    static func table(_ group: ExitScoreGroup, from: Date, until: Date, addresses: Bool = false) -> String {
        var header = ["策略组", "起始时间", "截至时间", addresses ? "公网 IP" : "节点", "地区观测时间",
                      addresses ? "观测节点" : "本次 IP", "CF", "Google", "预期", "符合率", "符合", "不符",
                      "未确认", "有效天数", "CF 与 Google 不同", "配对次数", "Google 地区变化", "CF 地区变化"]
        if !addresses {
            header += ["心跳失败", "心跳总数", "完整扫描成功", "完整扫描总数", "中位 Mbps", "中位 ms",
                       "最近 Trace IP", "Trace 时间"]
        }
        header.append(addresses ? "时段内关联节点" : "时段内关联 IP")
        var lines = [header.joined(separator: "\t")]
        let stamp = ISO8601DateFormatter()
        func cell(_ text: String) -> String {
            let clean = text.components(separatedBy: CharacterSet.newlines.union(.init(charactersIn: "\t"))).joined(separator: " ")
            guard let first = clean.trimmingCharacters(in: .whitespaces).first,
                  "=+-@".contains(first) else { return clean }
            return "'" + clean
        }
        for n in addresses ? group.addresses : group.nodes {
            var fields = [group.title, stamp.string(from: from), stamp.string(from: until), n.name]
            let evidence = addresses ? n.latest?.node : n.latest?.ip
            fields += [n.latest.map { stamp.string(from: $0.at) } ?? "", evidence ?? "", n.latest?.cf ?? "",
                       n.latest?.country ?? "", group.target, n.score]
            fields += [n.matched, n.mismatched, n.unknown, n.days, n.different, n.compared, n.changes, n.cfChanges].map(String.init)
            if !addresses {
                fields += [n.pulseFailures, n.pulses, n.sweeps - n.sweepFailures, n.sweeps].map(String.init)
                fields += [n.mbps, n.delayMs].map { $0 > 0 ? String(format: "%.2f", $0) : "" }
                fields += [n.lastTrace?.ip ?? "", n.lastTrace.map { stamp.string(from: $0.traceAt ?? $0.at) } ?? ""]
            }
            fields.append(n.related.joined(separator: " | "))
            lines.append(fields.map(cell).joined(separator: "\t"))
        }
        return lines.joined(separator: "\n")
    }
}

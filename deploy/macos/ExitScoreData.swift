import Foundation

struct ExitScoreBoard: Decodable, Sendable {
    let from, until: Date
    let groups: [ExitScoreGroup]
    let warnings: [String]?
    let appWatch: Bool?
    let unattributed: ScoreStability?
    let idleSeconds, targetCount, intervalSeconds: Int?
}

struct ExitScoreGroup: Decodable, Identifiable, Sendable {
    var scheduled: Bool? = nil
    var rounds: [StabilityRound]? = nil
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
    var review: StabilityReview? = nil
    let name, status: String
    let present: Bool
    let stability: ScoreStability?
    let probeOnly: Bool?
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

struct ScoreStability: Decodable, Sendable {
    var targets: [StabilityTarget]? = nil
    let idleOK, idleLost, pingOK, pingLost, inconclusive, incidents, attempts: Int
    let recent: [StabilityReading]

    var hasFailure: Bool { idleLost + pingLost + incidents > 0 }
    var compact: String {
        var fields = [String]()
        if idleOK + idleLost > 0 { fields.append("静默通过 \(idleOK)/\(idleOK + idleLost)") }
        if pingOK + pingLost > 0 { fields.append("保活通过 \(pingOK)/\(pingOK + pingLost)") }
        if incidents > 0 { fields.append("应用异常 \(incidents) 次 · \(attempts) 次失败尝试") }
        if inconclusive > 0 { fields.append("未判定 \(inconclusive)") }
        return fields.joined(separator: "    ")
    }
}

struct StabilityReading: Decodable, Sendable {
    let at: Date
    let kind: String
    let node, ip, target, outcome: String?
    let traceAt: Date?
    let requestedMs, idleMs, pingMs, attempts: Int?
    let errors: [String: Int]?
    let transport: String?
    var group, roundID, traceCountry, entryIP, entryCountry: String?
    var roundAt: Date?
    var roundSize, targetCount: Int?

    enum CodingKeys: String, CodingKey {
        case at, kind, node, ip, target, outcome, traceAt, requestedMs, idleMs, pingMs, attempts, errors
        case group, roundID, roundAt, roundSize, targetCount, traceCountry, entryIP, entryCountry
        case transport = "protocol"
    }

    var disconnected: Bool {
        (outcome == "closed" || outcome == "tls_record") && (idleMs ?? 0) > 0
    }

    var observedPath: String {
        var items = [String]()
        if let entryIP {
            items.append("接入 " + [entryCountry, entryIP].compactMap { $0 }.joined(separator: " "))
        }
        if let ip, let traceAt {
            let version = ip.contains(":") ? "IPv6" : "IPv4"
            items.append("Trace " + [traceCountry, version, ip, traceAt.formatted(.dateTime.hour().minute().second())]
                .compactMap { $0 }.joined(separator: " "))
        }
        return items.joined(separator: "   ·   ")
    }

    var summary: String {
        if kind == "antigravity" {
            let names = ["eof": "EOF", "reset": "重置", "tls_record": "TLS 记录错误", "timeout": "超时"]
            let counts = (errors ?? [:]).sorted { $0.key < $1.key }.map { "\(names[$0.key] ?? $0.key) × \($0.value)" }
            return "Antigravity · " + counts.joined(separator: " · ")
        }
        let seconds = Double(idleMs ?? 0) / 1000
        let duration = String(format: "%.2f s", seconds)
        let verdict: String
        switch outcome {
        case "ok": verdict = "通过"
        case "closed": verdict = "连接关闭"
        case "tls_record": verdict = disconnected ? "TLS 记录错误" : "TLS 建连错误，未判定"
        case "timeout": verdict = "超时，未判定"
        case "unsupported": verdict = "目标不支持静默测量"
        case "budget": verdict = "达到探测上限"
        case "dial": verdict = "连接未就绪"
        case "protocol": verdict = "协议未确认"
        case "goaway": verdict = "对端发送 GOAWAY，未判定"
        default: verdict = "未判定"
        }
        let mode = kind == "ping" ? "每 \((pingMs ?? 0) / 1000) s 保活" : "静默"
        return "\(mode) \(duration) / \((requestedMs ?? 0) / 1000) s · \(verdict)"
    }
}

struct StabilityReview: Decodable, Sendable {
    let routeID, state: String
    let lastAt: Date
    let lastLoss: Date?
    let lossMs: Int?
    let streak: Int

    var label: String {
        switch state {
        case "lost": return "实测断开"
        case "observed": return "通过 · 不计轮"
        case "recovered": return "恢复待复核"
        case "passed": return "连续通过"
        case "passing": return lastLoss == nil ? "静默通过" : "恢复观察中"
        default: return "未判定"
        }
    }
}

struct StabilityReport: Decodable, Sendable {
    let readings: [StabilityReading]
    let warning: String?
}

struct StabilityRound: Decodable, Sendable, Identifiable {
    let id, kind: String
    let at: Date
    let expected: Int
    let readings: [StabilityReading]

    // The returned batch belongs to this exact operation. Keep it visible
    // during the ledger reload, even if a scheduled probe finishes too.
    init?(manual rows: [StabilityReading], group: String, ping: Int) {
        let mode = ping > 0 ? "ping" : "idle"
        guard let first = rows.first, let batch = first.roundID, !batch.isEmpty, rows.allSatisfy({
            $0.kind == mode && $0.group == group && $0.roundID == batch && ($0.pingMs ?? 0) == ping * 1000
        }) else { return nil }
        id = batch
        kind = mode
        at = first.roundAt ?? rows.map(\.at).min() ?? first.at
        expected = max(first.roundSize ?? rows.count, first.targetCount ?? 0)
        readings = rows
    }
}

struct StabilityTarget: Decodable, Sendable {
    let latest: StabilityReading
    let ok, lost, unknown: Int

    init(_ event: StabilityReading) {
        latest = event
        ok = event.outcome == "ok" ? 1 : 0
        lost = event.disconnected ? 1 : 0
        unknown = 1 - ok - lost
    }
}

enum StabilityScope: String, CaseIterable {
    case latest = "本轮", previous = "上一轮", period = "时段汇总"
}

struct StabilityMatrix {
    let idle, ping: StabilityRound?
    let scope: StabilityScope
    let hasPrevious: Bool
    let rows: [Line]

    struct Line: Identifiable {
        let node: ExitScoreRow
        let idle, ping: [StabilityTarget]
        var id: String { node.name }
        var policy: String { node.probeOnly == true ? "配置排除 · 仅探测" : "未配置排除" }
    }

    init(group: ExitScoreGroup, scope requested: StabilityScope, manual: StabilityRound? = nil) {
        var rounds = group.rounds ?? []
        if let manual {
            rounds.removeAll { $0.kind == manual.kind && ($0.id == manual.id || $0.at > manual.at) }
            rounds.insert(manual, at: 0)
        }
        let silent = rounds.filter { $0.kind == "idle" }, kept = rounds.filter { $0.kind == "ping" }
        hasPrevious = silent.count > 1 || kept.count > 1
        let mode: StabilityScope = rounds.isEmpty ? .period : (requested == .previous && !hasPrevious ? .latest : requested)
        scope = mode
        let index = mode == .previous ? 1 : 0
        let a = mode == .period ? nil : silent.dropFirst(index).first
        let b = mode == .period ? nil : kept.dropFirst(index).first
        idle = a
        ping = b
        let byNode = Dictionary(grouping: (a?.readings ?? []) + (b?.readings ?? []), by: { $0.node ?? "" })
        rows = group.nodes.map { node in
            let targets: [StabilityTarget]
            if mode == .period {
                targets = node.stability?.targets ?? (node.stability?.recent ?? [])
                    .filter { $0.kind != "antigravity" }.map(StabilityTarget.init)
            } else {
                targets = (byNode[node.name] ?? []).map(StabilityTarget.init)
            }
            let sorted = targets.sorted { ($0.latest.target ?? "") < ($1.latest.target ?? "") }
            return Line(node: node, idle: sorted.filter { $0.latest.kind == "idle" },
                        ping: sorted.filter { $0.latest.kind == "ping" })
        }.sorted { $0.id.localizedStandardCompare($1.id) == .orderedAscending }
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
    var entryIP: String? = nil
    var entryCountry: String? = nil

    var entry: ProxyEntry? {
        entryIP.map { ProxyEntry(ip: $0, country: entryCountry, streams: 1) }
    }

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
        case "manualTolerance": return "手选超出容差"
        case "probeOnlyRecovery": return "原节点仅探测"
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
        if !addresses { header.append("仅探测") }
        header += ["静默通过", "静默断开", "保活通过", "保活断开", "未判定", "应用异常事件", "失败尝试"]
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
            if !addresses { fields.append(n.probeOnly == true ? "是" : "否") }
            if let s = n.stability {
                fields += [s.idleOK, s.idleLost, s.pingOK, s.pingLost, s.inconclusive, s.incidents, s.attempts].map(String.init)
            } else {
                fields += Array(repeating: "", count: 7)
            }
            lines.append(fields.map(cell).joined(separator: "\t"))
        }
        return lines.joined(separator: "\n")
    }
}

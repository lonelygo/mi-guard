import Foundation

@main
struct ExitScoreTests {
    static func main() throws {
        let raw = Data(#"{"idleOK":1,"idleLost":1,"pingOK":1,"pingLost":0,"inconclusive":2,"incidents":1,"attempts":5,"recent":[{"at":"2026-12-23T12:00:00Z","kind":"idle","requestedMs":75000,"idleMs":50123,"target":"example.org","outcome":"closed"},{"at":"2026-12-23T11:30:00Z","kind":"antigravity","attempts":5,"errors":{"eof":4,"timeout":1}}]}"#.utf8)
        let stability = try DashboardSnapshot.decoder.decode(ScoreStability.self, from: raw)
        precondition(stability.hasFailure && stability.recent[0].summary.contains("50.12"))
        precondition(stability.recent[1].summary.contains("EOF × 4"))
        precondition(stability.compact.contains("1/2"))
        try testExports()
        try testCLI(CommandLine.arguments[1])
        print("exit score tests passed")
    }

    static func testExports() throws {
        let node = #"🇸🇬 SG/"name": \provider #1"#
        let groupJSON: [String: Any] = [
            "name": "SG", "path": "direct", "chain": "", "target": "SG", "current": node,
            "live": true, "canSurvey": true, "recentIPs": 1, "matchingIPs": 1,
            "switches": 0, "same": 0, "changed": 0, "unverified": 0, "drifts": 0,
            "nodes": [row(node, present: true, valid: 3), row("=bad", present: true, valid: 0),
                      row("archived", present: false, valid: 0)],
            "addresses": []
        ]
        func decode(_ replacements: [String: Any] = [:]) throws -> ExitScoreGroup {
            let json = groupJSON.merging(replacements) { _, new in new }
            return try DashboardSnapshot.decoder.decode(ExitScoreGroup.self,
                                                        from: JSONSerialization.data(withJSONObject: json))
        }
        let group = try decode()
        precondition(group.nodes[0].score == "75.0%" && group.nodes[1].score == "—")
        precondition(group.nodes[1].related.isEmpty && group.nodes[1].unknown == 1)
        let copy = ExitScoreExport.proxies(group, selection: [node, "=bad"])!
        let lines = copy.components(separatedBy: "\n")
        precondition(lines.count == 3 && lines[0] == "proxies:")
        for (line, expected) in zip(lines.dropFirst(), [node, "=bad"]) {
            precondition(line.hasPrefix("  - "))
            let scalar = try JSONSerialization.jsonObject(with: Data(line.dropFirst(4).utf8), options: [.fragmentsAllowed])
            precondition((scalar as? String) == expected)
        }
        for selection: Set<String> in [[], [node, "archived"], ["missing"]] {
            precondition(ExitScoreExport.proxies(group, selection: selection) == nil)
        }
        for g in try [decode(["live": false]), decode(["path": "front"]), decode(["path": "final"])] {
            precondition(ExitScoreExport.proxies(g, selection: [node]) == nil)
        }
        let table = ExitScoreExport.table(group, from: Date(timeIntervalSince1970: 1), until: Date(timeIntervalSince1970: 2))
        let rows = table.components(separatedBy: "\n").map { $0.components(separatedBy: "\t") }
        precondition(rows.count == 4 && rows.allSatisfy { $0.count == rows[0].count })
        precondition(rows[2].contains("'=bad") && rows[1].contains("75.0%") && rows[1].contains("1.1.1.1"))
        var ip = row("1.1.1.1", present: true, valid: 3)
        ip["related"] = ["=bad", node]
        let ipGroup = try decode(["addresses": [ip]])
        let ipTable = ExitScoreExport.table(ipGroup, from: Date(), until: Date(), addresses: true)
        let ipRows = ipTable.components(separatedBy: "\n").map { $0.components(separatedBy: "\t") }
        precondition(ipRows.count == 2 && ipRows[0].count == ipRows[1].count)
        precondition(ipRows[0].contains("公网 IP") && !ipRows[0].contains("心跳失败"))
        precondition(ipRows[1].contains("1.1.1.1") && ipRows[1].contains("'=bad | " + node))
    }

    static func row(_ name: String, present: Bool, valid: Int) -> [String: Any] {
        var value: [String: Any] = [
            "name": name, "present": present, "status": "unknown", "matched": valid,
            "mismatched": valid > 0 ? 1 : 0, "unknown": 1, "unpaired": 0, "compared": 0,
            "different": 0, "changes": 0, "cfChanges": 0, "streak": 0, "days": 0, "related": [],
            "pulses": 0, "pulseFailures": 0, "pulseMs": 0, "sweeps": 0, "sweepFailures": 0,
            "mbps": 0, "delayMs": 0
        ]
        if valid > 0 {
            value["lastTrace"] = ["at": "2026-01-01T01:02:03Z", "ip": "1.1.1.1", "node": name]
            value["latest"] = ["at": "2026-01-01T01:02:04.500Z", "node": name, "google": "SG"]
        }
        return value
    }

    // Use the shipped Go helper to catch mismatched Swift optionals, dates,
    // missing members and null arrays that a handcrafted fixture can mask.
    static func testCLI(_ path: String) throws {
        let base = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: base, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: base) }
        let config = base.appendingPathComponent("config.yaml")
        try """
        mihomo: {controller: "http://127.0.0.1:1", config_path: missing.yaml, test_group: bench}
        selection: {google_country: {direct: US}}
        groups: [{name: direct, mode: selector}]
        history: {file: ledger.json}
        """.write(to: config, atomically: true, encoding: .utf8)
        try #"{"direct":{"node":"a","since":"2026-01-01T01:02:03Z","last_seen":"2026-01-01T01:02:03Z"}}"#
            .write(to: base.appendingPathComponent("ledger.json.selections.json"), atomically: true, encoding: .utf8)
        let process = Process()
        let output = Pipe()
        process.executableURL = URL(fileURLWithPath: path)
        process.arguments = ["scoreboard", "-c", config.path, "--days", "1"]
        process.standardOutput = output
        try process.run()
        let data = output.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        precondition(process.terminationStatus == 0)
        let result = try DashboardSnapshot.decoder.decode(ExitScoreBoard.self, from: data)
        precondition(abs(result.until.timeIntervalSince(result.from) - 86400) < 0.01)
        precondition(result.groups.count == 1 && result.warnings?.isEmpty == false)
        let group = result.groups[0]
        precondition(group.name == "direct" && group.target == "US" && !group.canSurvey && !group.selectable)
        precondition(group.nodes.count == 1 && group.nodes[0].name == "a" && group.nodes[0].score == "—")
    }
}

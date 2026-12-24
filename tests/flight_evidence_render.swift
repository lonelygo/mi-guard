import AppKit
import Foundation
import SwiftUI
import Vision

@main
private enum FlightEvidenceRenderTests {
    @MainActor static func main() throws {
        _ = NSApplication.shared
        let directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("mi-guard-flight-evidence-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: directory) }
        let executable = directory.appendingPathComponent("mihomo-guard")
        let counter = directory.appendingPathComponent("calls")
        let script = """
        #!/bin/sh
        printf '%s\\n' "$*" >> '\(counter.path)'
        case "$*" in
        *--match-route*)
        cat <<'JSON'
        \(matchesFixture)
        JSON
        exit 0
        ;;
        esac
        cat <<'JSON'
        \(contextFixture)
        JSON
        """
        try Data(script.utf8).write(to: executable)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: executable.path)

        let data = try FlightMapData.decodeLine(Data(mapFixture.utf8))
        let route = data.live[0]
        let source = FlightEvidenceSource(readerURL: executable, configURL: nil)
        let pinned = FlightFocusOverlay(route: route, detail: data.activity?.details[route.id], interval: 1,
                                        live: true, point: nil, available: CGSize(width: 420, height: 620),
                                        top: 70, trailing: 0, close: {}, evidenceSource: source,
                                        horizon: .live, fullActivity: data.activity)
        let pinnedWindow = makeWindow(pinned, size: CGSize(width: 420, height: 620))
        let hosting = pinnedWindow.contentView!
        let deadline = Date().addingTimeInterval(2)
        repeat {
            RunLoop.main.run(until: Date().addingTimeInterval(0.05))
            hosting.layoutSubtreeIfNeeded()
        } while (try? callCount(counter)) != 1 && Date() < deadline
        RunLoop.main.run(until: Date().addingTimeInterval(0.12))
        if CommandLine.arguments.contains("--ocr") {
            let text = try recognizedText(in: hosting)
            precondition(text.contains("当前前置"), text)
            precondition(text.contains("前置组总下载"), text)
            precondition(text.contains("同路径单流基准"), text)
            precondition(text.contains("今天、本周或本月"), text)
        }
        precondition(descendants(hosting).contains { $0 is NSScrollView })
        let pinnedCalls = try callCount(counter)
        precondition(pinnedCalls == 1) // live evidence comes from the unscoped snapshot; decisions use historical ranges
        pinnedWindow.close()

        let hover = FlightFocusOverlay(route: route, detail: data.activity?.details[route.id], interval: 1,
                                       live: true, point: nil, available: CGSize(width: 420, height: 250),
                                       top: 70, trailing: 0, close: nil, evidenceSource: source,
                                       horizon: .live, fullActivity: data.activity)
        let hoverWindow = makeWindow(hover, size: CGSize(width: 420, height: 250))
        RunLoop.main.run(until: Date().addingTimeInterval(0.25))
        let hoverCalls = try callCount(counter)
        precondition(hoverCalls == pinnedCalls) // hover never launches map-context
        hoverWindow.close()
        try pinnedHistory(source, counter: counter)
        print("Flight evidence render tests passed")
    }

    @MainActor private static func pinnedHistory(_ source: FlightEvidenceSource, counter: URL) throws {
        let key = String(repeating: "a", count: 32)
        let route = FlightRoute(id: "SG-NL", chain: "🐟 漏网之鱼 → 🚀 节点选择 → 🇸🇬 狮城节点 → RL 🇸🇬 新加坡-SG1",
                                entry: FlightPlace(id: "SG", name: "SG", countryCode: "SG", latitude: nil, longitude: nil),
                                target: FlightPlace(id: "NL", name: "NL", countryCode: "NL", latitude: nil, longitude: nil),
                                uploadBytes: 101_132, downloadBytes: 6_250_000, activeConnections: 165, matchKey: key)
        let size = CGSize(width: 400, height: 640)
        let card = FlightFocusOverlay(route: route, detail: nil, interval: nil, live: false,
                                      point: nil, available: size, top: 15, trailing: 0, close: {},
                                      evidenceSource: source, horizon: .today)
            .background(FlightAppearancePalette.background)
            .environment(\.flightUsesDracula, true)
            .preferredColorScheme(.dark)
        let window = makeWindow(card, size: size)
        defer { window.close() }
        let view = window.contentView!
        view.appearance = NSAppearance(named: .darkAqua)
        let end = Date().addingTimeInterval(3)
        repeat {
            RunLoop.main.run(until: Date().addingTimeInterval(0.04))
            view.layoutSubtreeIfNeeded()
        } while (try? callCount(counter)) != 3 && Date() < end
        RunLoop.main.run(until: Date().addingTimeInterval(0.3))
        let calls = try String(contentsOf: counter, encoding: .utf8)
        precondition(calls.contains("--range day --match-route \(key) --match-page 0"), calls)
        precondition(!calls.contains("example") && !calls.contains("SG1"), calls)
        if let index = CommandLine.arguments.firstIndex(of: "--history-preview") {
            guard let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else { throw CocoaError(.fileReadCorruptFile) }
            view.cacheDisplay(in: view.bounds, to: bitmap)
            try bitmap.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: CommandLine.arguments[index+1]))
        }
        if CommandLine.arguments.contains("--ocr") {
            let text = try recognizedText(in: view)
            precondition(text.contains("MATCH") && text.contains("media.example") && text.contains("Preview"), text)
        }
    }

    private static let matchesFixture = #"""
    {"range":"day","matchHistory":{"enabled":true,"total":6,"pageSize":4,
    "connections":121,"downloadBytes":4905000,"uploadBytes":57300,"items":[
      {"destination":"media.example:443","resolved":"203.0.113.17:443","application":"Preview","process":"Helper",
       "network":"TCP","connections":73,"first":"2026-12-24T01:01:00Z","last":"2026-12-24T08:02:00Z","downloadBytes":3570000,"uploadBytes":19000},
      {"destination":"sync.example:443","application":"Demo","network":"UDP","connections":25,
       "first":"2026-12-24T02:14:00Z","last":"2026-12-24T06:51:00Z","downloadBytes":886000,"uploadBytes":22000},
      {"destination":"[2001:db8:1:2:3:4:abcd:ef01]:8443","process":"helperd","network":"TCP","connections":16,
       "first":"2026-12-24T00:22:00Z","last":"2026-12-24T03:45:00Z","downloadBytes":340000,"uploadBytes":12900},
      {"destination":"203.0.113.53:443","network":"TCP","connections":4,
       "first":"2026-12-24T01:31:00Z","last":"2026-12-24T02:16:00Z","downloadBytes":98000,"uploadBytes":2300}
    ]}}
    """#

    @MainActor private static func makeWindow<V: View>(_ view: V, size: CGSize) -> NSWindow {
        let window = NSWindow(contentRect: CGRect(origin: .zero, size: size),
                              styleMask: [.borderless], backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.contentView = NSHostingView(rootView: view.frame(width: size.width, height: size.height))
        window.setFrameOrigin(NSPoint(x: -2400, y: -1800))
        window.orderBack(nil)
        return window
    }

    private static func callCount(_ url: URL) throws -> Int {
        try String(contentsOf: url, encoding: .utf8).split(separator: "\n").count
    }

    private static func descendants(_ root: NSView) -> [NSView] {
        [root] + root.subviews.flatMap(descendants)
    }

    private static func recognizedText(in view: NSView) throws -> String {
        guard let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else {
            throw CocoaError(.fileReadCorruptFile)
        }
        view.cacheDisplay(in: view.bounds, to: bitmap)
        guard let image = bitmap.cgImage else { throw CocoaError(.fileReadCorruptFile) }
        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.recognitionLanguages = ["zh-Hans", "en-US"]
        request.usesLanguageCorrection = false
        try VNImageRequestHandler(cgImage: image).perform([request])
        return (request.results ?? []).compactMap { $0.topCandidates(1).first?.string }.joined(separator: "\n")
    }

    private static let contextFixture = #"""
    {"generatedAt":"2026-12-01T06:00:00Z","range":"live",
     "period":{"start":"2026-12-01T05:00:00Z","end":"2026-12-01T06:00:00Z"},
     "routing":{"source":"controller","destinations":[
       {"id":"🔞 WARP-US","name":"WARP-US","kind":"group","groupType":"select","selectable":true},
       {"id":"DIRECT","name":"DIRECT","kind":"direct","selectable":false}]},
     "managedRoutes":[{"group":"🔞 WARP-US","chain":"US-WARP","mode":"chain",
       "current":{"node":"node-a","provider":"provider-a","scope":"front","verified":true},
       "benchmark":{"profile":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                    "streams":1,"medianMbps":68.5,"sampleCount":7,"httpDelayMs":221,
                    "bandwidthAt":"2026-12-01T05:45:00Z","measuredAt":"2026-12-01T05:55:00Z"}}],
     "decisions":{"presentationCount":1,"retainedCount":4,"retainedAutomaticSwitchCount":2,"truncated":true,
       "items":[{"timestamp":"2026-12-01T05:50:00Z","group":"🔞 WARP-US","source":"daemon",
                 "action":"switched","before":"node-b","after":"node-a",
                 "trigger":"scheduledSweep","reason":"actual retained reason"}]},
     "missing":[]}
    """#

    private static let mapFixture = #"""
    {"generatedAt":"2026-12-01T06:00:00Z","online":true,
     "live":[{"id":"route","chain":"AI → WARP-US","hops":["🔞 WARP-US","node-a"],
              "uploadBytes":20,"downloadBytes":2000,"activeConnections":2,"recent":{"up":20,"down":2000}}],
     "buckets":[],
     "activity":{"since":"2026-12-01T05:59:00Z","intervalSeconds":1,"coreMeter":true,
       "total":{"active":2,"recent":{"up":20,"down":2000},"observed":{"up":20,"down":2000}},
       "links":[{"name":"🔞 WARP-US","managed":true,"active":2,
                 "recent":{"up":20,"down":2000},"observed":{"up":20,"down":2000}}],
       "connections":[
         {"id":"c1","routeID":"route","destination":"chatgpt.com:443","network":"TCP","inbound":"TUN",
          "rule":"FINAL","ruleGroup":"AI","bytes":{"up":10,"down":1500},"recent":{"up":10,"down":1500}},
         {"id":"c2","routeID":"route","destination":"internal:443","network":"TCP","inbound":"INNER",
          "rule":"MATCH","ruleGroup":"AI","bytes":{"up":10,"down":500},"recent":{"up":10,"down":500}}]}}
    """#
}

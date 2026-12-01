import AppKit
import Foundation
import SwiftUI
import Vision

@main
private enum FlightActionRenderTests {
    @MainActor static func main() throws {
        _ = NSApplication.shared
        let directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("mi-guard-flight-action-ui-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: directory) }
        let helper = directory.appendingPathComponent("mihomo-guard")
        let calls = directory.appendingPathComponent("calls")
        let compactPlan = planJSON.replacingOccurrences(of: "\n", with: "")
        let script = """
        #!/bin/sh
        printf '%s\\n' "$*" >> '\(calls.path)'
        printf '%s\\n' '\(compactPlan)'
        """
        try Data(script.utf8).write(to: helper)
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: helper.path)

        var completed = 0
        let validity = FlightActionRenderValidity()
        let sheet = FlightActionRenderHarness(source: FlightEvidenceSource(readerURL: helper, configURL: nil),
                                              validity: validity, onComplete: { completed += 1 })
        let size = CGSize(width: 560, height: 560)
        let window = NSWindow(contentRect: CGRect(origin: .zero, size: size),
                              styleMask: [.borderless], backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        let hosting = NSHostingView(rootView: sheet.frame(width: size.width, height: size.height))
        window.contentView = hosting
        window.setFrameOrigin(NSPoint(x: -2400, y: -1800))
        window.orderBack(nil)
        let deadline = Date().addingTimeInterval(2)
        while (try? callCount(calls)) != 1, Date() < deadline {
            RunLoop.main.run(until: Date().addingTimeInterval(0.03))
        }
        RunLoop.main.run(until: Date().addingTimeInterval(0.1))
        hosting.layoutSubtreeIfNeeded()
        let count = try callCount(calls)
        precondition(count == 1)
        precondition(descendants(hosting).contains { $0 is NSScrollView })
        precondition(completed == 0) // reading a plan never performs an action
        validity.current = false // fixture: the source route disappeared while the stable sheet stayed open.
        RunLoop.main.run(until: Date().addingTimeInterval(0.1))
        hosting.layoutSubtreeIfNeeded()
        let callsAfterRemoval = try callCount(calls)
        precondition(callsAfterRemoval == count)
        if CommandLine.arguments.contains("--ocr") {
            let text = try recognizedText(in: hosting)
            for expected in ["线路操作", "轻量探测", "完整测速", "4.00 MiB", "预览切换", "实时路径"] {
                precondition(text.contains(expected), "missing \(expected): \(text)")
            }
        }
        window.close() // onDisappear stops any owned process; window lifetime stays test-owned.
        print("Flight action render tests passed")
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

    private static let planJSON = #"""
    {"schema":"map-action/v1","op":"plan","query":"WARP-US","group":"WARP-US","chain":"US-WARP",
     "type":"Selector","current":"node-a","nodes":["node-a","node-b"],
     "selectableNodes":["node-a","node-b"],
     "follower":{"group":"美国节点","type":"select","current":"node-a","selectable":true},
     "quickBytes":4194304,"benchStreams":4,"bytesPerStream":4194304,"groupBytes":33554432,
     "remainingBytes":67108864,"token":"preview-token"}
    """#
}

@MainActor
private final class FlightActionRenderValidity: ObservableObject {
    @Published var current = true
}

private struct FlightActionRenderHarness: View {
    let source: FlightEvidenceSource
    @ObservedObject var validity: FlightActionRenderValidity
    let onComplete: () -> Void

    var body: some View {
        FlightActionSheet(source: source, group: "WARP-US", canStartNewActions: validity.current,
                          onComplete: onComplete)
    }
}

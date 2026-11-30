import AppKit
import SwiftUI

@main
private enum FlightMapRenderTest {
    @MainActor static func main() throws {
        var arguments = Array(CommandLine.arguments.dropFirst())
        var preview = Data(previewDocument.utf8)
        if arguments.contains("--missing-geo") {
            preview = Data(missingGeoDocument.utf8)
        }
        if let index = arguments.firstIndex(of: "--snapshot") {
            guard arguments.indices.contains(index + 1), !arguments[index + 1].hasPrefix("--") else { throw RenderError.failed }
            let path = arguments[index + 1]
            preview = path == "-" ? FileHandle.standardInput.readDataToEndOfFile() : try Data(contentsOf: URL(fileURLWithPath: path))
            arguments.removeSubrange(index...index + 1)
        }
        let output = arguments.first { !$0.hasPrefix("--") } ?? "/tmp/mi-guard-flight-map.png"
        let light = arguments.contains("--light")
        let compact = arguments.contains("--compact")
        let panel = arguments.contains("--panel")
        let error = arguments.contains("--error")
        let contentSize = compact ? CGSize(width: 680, height: 430) : CGSize(width: 1080, height: 680)
        let surfaceSize = CGSize(width: contentSize.width + 40, height: contentSize.height + 40)
        let data = try FlightMapData.decodeLine(preview)
        if arguments.contains("--missing-geo") {
            let origin = data.origin(selectedID: nil)
            let state = FlightMapEmptyState.resolve(routes: data.live, origin: origin, showTargets: true,
                                                    live: true, online: data.online, geoNotice: data.geoNotice)
            precondition(state?.title == "缺少线路地区")
            precondition(state?.detail.contains("指定的国家地区数据库无法读取") == true)
        }
        var pickedRoute: String?
        let content: AnyView
        if panel {
            let launcher = FlightMapPreviewLauncher()
            let controller = FlightPanelController(reader: URL(fileURLWithPath: "/tmp/flight-map-preview"),
                                                   configURL: nil, launcher: launcher)
            controller.setForeground(true)
            controller.setVisible(true)
            launcher.send(String(decoding: preview, as: UTF8.self))
            RunLoop.main.run(until: Date().addingTimeInterval(0.02))
            if error {
                launcher.finish(1)
                RunLoop.main.run(until: Date().addingTimeInterval(0.02))
            }
            precondition(controller.data != nil)
            content = AnyView(FlightPanel(controller: controller, configURL: nil))
        } else {
            content = AnyView(FlightMapView(data: data, onSelectRoute: { pickedRoute = $0 }))
        }
        let root = content.frame(width: contentSize.width, height: contentSize.height).padding(20)
            .background(Color(nsColor: .windowBackgroundColor)).preferredColorScheme(light ? .light : .dark)
        let view = NSHostingView(rootView: root)
        view.appearance = NSAppearance(named: light ? .aqua : .darkAqua)
        view.frame = CGRect(origin: .zero, size: surfaceSize)
        let window = NSWindow(contentRect: view.frame, styleMask: [.borderless], backing: .buffered, defer: false)
        window.contentView = view
        view.layoutSubtreeIfNeeded()
        let interacting = arguments.contains("--connections") || arguments.contains("--focus") || arguments.contains("--rank-keys")
        if interacting {
            window.setFrameOrigin(NSPoint(x: -2400, y: -1800))
            window.acceptsMouseMovedEvents = true
            window.orderBack(nil)
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
        }
        let tracking = descendants(view).compactMap { $0 as? FlightMapTrackingView }.first
        if arguments.contains("--connections"), let tracking {
            let point = tracking.convert(CGPoint(x: min(720, tracking.bounds.width - 20) - 28, y: 35), to: nil)
            try click(point, in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            view.layoutSubtreeIfNeeded()
            guard descendants(view).contains(where: { $0 is NSTextField || $0 is NSTextView }) else {
                throw RenderError.controlMissing(["实时连接搜索框"])
            }
        }
        var hovered: (String, CGPoint)?
        if arguments.contains("--focus") {
            guard let tracking, let scene = tracking.scene else { throw RenderError.controlMissing(["线路命中区域"]) }
            let candidates = scene.drawings.filter { $0.id != tracking.preferred && $0.weight > 0 }
            for item in candidates {
                for leg in item.legs {
                    for arc in leg.curves {
                        for t in [0.26, 0.36, 0.64, 0.74] {
                            var p = FlightProjection.quadraticPoint(t, start: arc.0, control: arc.1, end: arc.2)
                            p.y += 3 // outside a thin stroke, inside its pointer target
                            if p.y > 98 && p.y < tracking.bounds.height - 72 && tracking.route(at: p) == item.id {
                                hovered = (item.id, tracking.convert(p, to: nil))
                                break
                            }
                        }
                        if hovered != nil { break }
                    }
                    if hovered != nil { break }
                }
                if hovered != nil { break }
            }
            guard let (id, point) = hovered else { throw RenderError.controlMissing(["可悬停的跨洋航线"]) }
            let before = tracking.preferred
            func move(_ point: CGPoint) throws {
                guard let event = NSEvent.mouseEvent(with: .mouseMoved, location: point, modifierFlags: [],
                                                     timestamp: ProcessInfo.processInfo.systemUptime,
                                                     windowNumber: window.windowNumber, context: nil,
                                                     eventNumber: 0, clickCount: 0, pressure: 0) else { throw RenderError.failed }
                tracking.mouseMoved(with: event)
                RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            }
            try move(point)
            guard tracking.preferred == id, pickedRoute == nil else { throw RenderError.controlMissing(["悬停高亮"]) }
            try move(tracking.convert(.zero, to: nil))
            guard tracking.preferred == before else { throw RenderError.controlMissing(["离开航线"]) }
            try move(point)
            view.layoutSubtreeIfNeeded()
        }
        if arguments.contains("--rank-keys"), let tracking {
            let y: CGFloat = tracking.bounds.width >= 880 ? 31 : 92
            try click(tracking.convert(CGPoint(x: tracking.bounds.width - 62, y: y), to: nil), in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.15))
            guard let down = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [],
                                              timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
                                              context: nil, characters: "\u{f701}", charactersIgnoringModifiers: "\u{f701}",
                                              isARepeat: false, keyCode: 125) else { throw RenderError.failed }
            window.sendEvent(down)
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            let ranked = data.routes(for: .live)
            guard ranked.count > 1, pickedRoute == ranked[1].id else { throw RenderError.controlMissing(["排行方向键"]) }
        }
        guard let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else {
            throw RenderError.failed
        }
        view.cacheDisplay(in: view.bounds, to: bitmap)
        guard bitmap.pixelsWide >= Int(surfaceSize.width), bitmap.pixelsHigh >= Int(surfaceSize.height),
              let image = bitmap.representation(using: .png, properties: [:]) else {
            throw RenderError.failed
        }
        try image.write(to: URL(fileURLWithPath: output), options: .atomic)
        if let (id, point) = hovered {
            try click(point, in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            guard pickedRoute == id else { throw RenderError.controlMissing(["点击固定航线"]) }
        }
        if arguments.contains("--connections"), !panel,
           let first = data.activity?.connections(on: data.live).first {
            try click(NSPoint(x: surfaceSize.width - 95, y: surfaceSize.height - 235), in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            guard pickedRoute == first.routeID else { throw RenderError.controlMissing(["选择连接对应的线路"]) }
        }
        print("Flight map render passed: \(output)")
    }

    private static func descendants(_ view: NSView) -> [NSView] {
        view.subviews.flatMap { [$0] + descendants($0) }
    }

    private static func click(_ point: NSPoint, in window: NSWindow) throws {
        for type in [NSEvent.EventType.leftMouseDown, .leftMouseUp] {
            guard let event = NSEvent.mouseEvent(with: type, location: point, modifierFlags: [],
                                                 timestamp: ProcessInfo.processInfo.systemUptime,
                                                 windowNumber: window.windowNumber, context: nil,
                                                 eventNumber: 0, clickCount: 1, pressure: 1) else { throw RenderError.failed }
            window.sendEvent(event)
        }
    }

    private static let previewDocument = #"""
    {
        "generatedAt":"2026-11-27T06:00:00Z","online":true,"preferredOriginID":"CN","geoNotice":"使用示例地区。",
        "live":[
            {"id":"web","chain":"普通策略 → 东京","hops":["普通策略","东京"],"entry":{"id":"JP","name":"JP"},"target":{"id":"US","name":"US"},"downloadBytes":20000000,"activeConnections":1,"recent":{"up":2000,"down":1400000}},
            {"id":"warp","chain":"媒体 → US-WARP","hops":["媒体","US-WARP"],"entry":{"id":"HK","name":"HK"},"exit":{"id":"US","name":"US"},"target":{"id":"US","name":"US"},"downloadBytes":10000000,"activeConnections":4,"recent":{"up":4000,"down":800000}},
            {"id":"direct","chain":"DIRECT","hops":["DIRECT"],"target":{"id":"SG","name":"SG"},"downloadBytes":40000,"activeConnections":1,"recent":{"up":0,"down":0}}
        ],
        "activity":{
            "since":"2026-11-27T05:55:00Z","intervalSeconds":1,"coreMeter":true,
            "total":{"active":6,"observed":{"up":140000,"down":30040000},"recent":{"up":6000,"down":2200000}},
            "links":[
                {"name":"US-WARP","managed":true,"active":4,"observed":{"up":40000,"down":10000000},"recent":{"up":4000,"down":800000}},
                {"name":"DIRECT","active":1,"observed":{"up":0,"down":40000},"recent":{"up":0,"down":0}},
                {"name":"普通策略","active":1,"observed":{"up":100000,"down":20000000},"recent":{"up":2000,"down":1400000}},
                {"name":"东京","active":1,"observed":{"up":100000,"down":20000000},"recent":{"up":2000,"down":1400000}}
            ],
            "connections":[
                {"id":"1","routeID":"web","destination":"docs.example:443","network":"TCP","process":"Safari","rule":"RuleSet","bytes":{"up":100000,"down":20000000},"recent":{"up":2000,"down":1400000}},
                {"id":"2","routeID":"warp","destination":"video.example:443","network":"UDP","rule":"GeoSite","ruleGroup":"video","bytes":{"up":20000,"down":5000000},"recent":{"up":2000,"down":380000}},
                {"id":"4","routeID":"warp","destination":"video.example:443","network":"TCP","rule":"GeoSite","ruleGroup":"video","bytes":{"up":10000,"down":2600000},"recent":{"up":900,"down":200000}},
                {"id":"5","routeID":"warp","destination":"media.example:443","network":"TCP","rule":"GeoSite","ruleGroup":"video","bytes":{"up":6200,"down":1700000},"recent":{"up":800,"down":155000}},
                {"id":"6","routeID":"warp","destination":"cdn.example:443","network":"TCP","rule":"RuleSet","ruleGroup":"media","bytes":{"up":3800,"down":700000},"recent":{"up":300,"down":65000}},
                {"id":"3","routeID":"direct","destination":"mirror.example:443","network":"TCP","bytes":{"up":0,"down":40000},"recent":{"up":0,"down":0}}
            ]
        }
    }
    """#

    private static let missingGeoDocument = #"""
    {
        "generatedAt":"2026-11-30T03:25:37Z","online":true,"preferredOriginID":"CN",
        "geoNotice":"指定的国家地区数据库无法读取。仍显示内核报告和手动配置的地区。",
        "live":[
            {"id":"unknown","chain":"WARP-US → RL 美国-US2","hops":["WARP-US","RL 美国-US2"],
             "uploadBytes":17364418560,"downloadBytes":5100273664,"activeConnections":119,
             "recent":{"up":403456,"down":95232}}
        ],
        "activity":{
            "since":"2026-11-30T03:24:00Z","intervalSeconds":1,"coreMeter":true,
            "total":{"active":119,"observed":{"up":2831155,"down":1992294},
                     "recent":{"up":403456,"down":95232}},
            "links":[{"name":"WARP-US","managed":true,"active":119,
                      "observed":{"up":2831155,"down":1992294},"recent":{"up":403456,"down":95232}}],
            "connections":[]
        }
    }
    """#

    private enum RenderError: Error { case failed, controlMissing([String]) }
}

private final class FlightMapPreviewProcess: FlightPanelProcess {
    func stop() {}
}

private final class FlightMapPreviewLauncher: FlightPanelLaunching {
    private var receive: ((Data) -> Void)?
    private var finishHandler: ((Int32) -> Void)?

    func launch(reader: URL, configURL: URL?, receive: @escaping (Data) -> Void,
                failure: @escaping (Error) -> Void, finish: @escaping (Int32) -> Void) throws -> FlightPanelProcess {
        self.receive = receive
        finishHandler = finish
        return FlightMapPreviewProcess()
    }

    func send(_ document: String) { receive?(Data(document.utf8)) }
    func finish(_ status: Int32) { finishHandler?(status) }
}

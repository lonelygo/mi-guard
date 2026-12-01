import AppKit
import SwiftUI
import Vision

@main
private enum FlightMapRenderTest {
    @MainActor static func main() throws {
        var arguments = Array(CommandLine.arguments.dropFirst())
        var preview = Data(previewDocument.utf8)
        if arguments.contains("--missing-geo") {
            preview = Data(missingGeoDocument.utf8)
        }
        if arguments.contains("--roles") {
            preview = Data(rolesDocument.utf8)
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
        let interacting = arguments.contains("--connections") || arguments.contains("--focus") ||
            arguments.contains("--rank-keys") || arguments.contains("--viewport") || arguments.contains("--roles")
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
        if arguments.contains("--viewport") {
            guard let tracking, let scene = tracking.scene,
                  let probe = routeProbe(in: tracking, scene: scene) else {
                throw RenderError.controlMissing(["可缩放的航线命中区域"])
            }
            let anchor = probe.point
            let anchorInWindow = tracking.convert(anchor, to: nil)
            tracking.magnify(with: FlightMapGestureEvent(location: anchorInWindow, magnification: 0.58))
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            view.layoutSubtreeIfNeeded()
            guard let zoomedTracking = descendants(view).compactMap({ $0 as? FlightMapTrackingView }).first,
                  let zoomedScene = zoomedTracking.scene,
                  zoomedTracking.viewport.scale > 1.5 else {
                throw RenderError.controlMissing(["指针锚点缩放"])
            }
            let anchored = zoomedTracking.viewport.screenPoint(from: anchor, in: zoomedScene.rect)
            guard hypot(anchored.x - anchor.x, anchored.y - anchor.y) < 1 else {
                throw RenderError.controlMissing(["缩放锚点保持"])
            }
            let beforePan = zoomedTracking.viewport
            zoomedTracking.scrollWheel(with: FlightMapGestureEvent(location: zoomedTracking.convert(anchor, to: nil),
                                                                    scrollX: 42, scrollY: -31))
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            view.layoutSubtreeIfNeeded()
            guard let pannedTracking = descendants(view).compactMap({ $0 as? FlightMapTrackingView }).first,
                  let pannedScene = pannedTracking.scene,
                  pannedTracking.viewport != beforePan else {
                throw RenderError.controlMissing(["放大后平移"])
            }
            let transformed = pannedTracking.viewport.screenPoint(from: anchor, in: pannedScene.rect)
            guard pannedTracking.route(at: transformed) == probe.id else {
                throw RenderError.controlMissing(["视口变换后的航线命中"])
            }
            try click(pannedTracking.convert(transformed, to: nil), in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            guard pickedRoute == probe.id else {
                throw RenderError.controlMissing(["视口变换后的航线选择"])
            }
            try click(pannedTracking.convert(CGPoint(x: 62, y: 128), to: nil), in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            view.layoutSubtreeIfNeeded()
            guard let resetTracking = descendants(view).compactMap({ $0 as? FlightMapTrackingView }).first,
                  resetTracking.viewport.isIdentity else {
                throw RenderError.controlMissing(["回到全图动作"])
            }
        }
        if arguments.contains("--roles") {
            guard let tracking, let scene = tracking.scene,
                  let cluster = scene.roleClusters.first(where: { $0.needsExpansion }),
                  let marker = scene.markers[cluster.id] else {
                throw RenderError.controlMissing(["同地区多角色"])
            }
            RunLoop.main.run(until: Date().addingTimeInterval(1.6))
            view.layoutSubtreeIfNeeded()
            let baseline = try renderedPNG(view)
            let anchor = marker.point
            let verticalOffset: CGFloat = anchor.y < scene.rect.midY ? 25 : -25
            let collapsedPoint = roleCalloutPoint(anchor: anchor, size: CGSize(width: 74, height: 24),
                                                  verticalOffset: verticalOffset, inside: scene.rect)
            try click(tracking.convert(collapsedPoint, to: nil), in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.15))
            view.layoutSubtreeIfNeeded()
            let expandedBitmap = try renderedBitmap(view)
            let recognized = try recognizedText(in: expandedBitmap)
            for role in cluster.roles {
                guard recognized.contains(role.title) else {
                    throw RenderError.controlMissing(["可读角色标签 \(role.title)：\(recognized)"])
                }
            }
            let panelSize = CGSize(width: 134, height: CGFloat(35 + 20 * cluster.roles.count))
            let panelPoint = roleCalloutPoint(anchor: anchor, size: panelSize, verticalOffset: 0, inside: scene.rect)
            try click(tracking.convert(panelPoint, to: nil), in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.15))
            view.layoutSubtreeIfNeeded()
            let collapsed = try renderedPNG(view)
            guard collapsed == baseline else {
                throw RenderError.controlMissing(["多角色折叠状态"])
            }
            // Leave the artifact expanded so the render output is useful for visual review too.
            try click(tracking.convert(collapsedPoint, to: nil), in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.15))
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

    private static func routeProbe(in tracking: FlightMapTrackingView,
                                   scene: FlightMapScene) -> (id: String, point: CGPoint)? {
        for item in scene.drawings where item.id != tracking.preferred && item.weight > 0 {
            for leg in item.legs {
                for arc in leg.curves {
                    for t in [0.26, 0.36, 0.64, 0.74] {
                        var point = FlightProjection.quadraticPoint(t, start: arc.0, control: arc.1, end: arc.2)
                        point.y += 3
                        if point.y > 98, point.y < tracking.bounds.height - 72,
                           tracking.route(at: point) == item.id {
                            return (item.id, point)
                        }
                    }
                }
            }
        }
        return nil
    }

    private static func roleCalloutPoint(anchor: CGPoint, size: CGSize, verticalOffset: CGFloat,
                                         inside bounds: CGRect) -> CGPoint {
        let gap: CGFloat = 12
        let fitsRight = anchor.x + gap + size.width <= bounds.maxX
        let x = fitsRight ? anchor.x + gap + size.width / 2 : anchor.x - gap - size.width / 2
        return CGPoint(x: min(max(bounds.minX + size.width / 2, x), bounds.maxX - size.width / 2),
                       y: min(max(bounds.minY + size.height / 2, anchor.y + verticalOffset),
                              bounds.maxY - size.height / 2))
    }

    private static func renderedBitmap(_ view: NSView) throws -> NSBitmapImageRep {
        guard let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else { throw RenderError.failed }
        view.cacheDisplay(in: view.bounds, to: bitmap)
        return bitmap
    }

    private static func renderedPNG(_ view: NSView) throws -> Data {
        guard let png = try renderedBitmap(view).representation(using: .png, properties: [:]) else {
            throw RenderError.failed
        }
        return png
    }

    private static func recognizedText(in bitmap: NSBitmapImageRep) throws -> String {
        guard let image = bitmap.cgImage else { throw RenderError.failed }
        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.recognitionLanguages = ["zh-Hans", "en-US"]
        request.usesLanguageCorrection = false
        try VNImageRequestHandler(cgImage: image).perform([request])
        return (request.results ?? []).compactMap { $0.topCandidates(1).first?.string }.joined(separator: "\n")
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

    private static let rolesDocument = #"""
    {
        "generatedAt":"2026-12-01T03:00:00Z","online":true,"preferredOriginID":"CN","geoNotice":"使用示例地区。",
        "live":[
            {"id":"local-chain","chain":"本地 → 国内接入 → 国内出口","hops":["本地","国内接入","国内出口"],
             "entry":{"id":"CN","name":"China mainland"},"exit":{"id":"CN","name":"China mainland"},
             "target":{"id":"US","name":"United States"},"downloadBytes":12000000,"activeConnections":2,
             "recent":{"up":2000,"down":900000}}
        ],
        "activity":{
            "since":"2026-12-01T02:59:00Z","intervalSeconds":0,"coreMeter":true,
            "total":{"active":2,"observed":{"up":40000,"down":12000000},"recent":{"up":2000,"down":900000}},
            "links":[{"name":"国内接入","active":2,"observed":{"up":40000,"down":12000000},
                      "recent":{"up":2000,"down":900000}}],
            "connections":[]
        }
    }
    """#

    private enum RenderError: Error { case failed, controlMissing([String]) }
}

private final class FlightMapGestureEvent: NSEvent {
    private let testLocation: NSPoint
    private let testMagnification: CGFloat
    private let testScrollX: CGFloat
    private let testScrollY: CGFloat

    init(location: NSPoint, magnification: CGFloat = 0, scrollX: CGFloat = 0, scrollY: CGFloat = 0) {
        testLocation = location
        testMagnification = magnification
        testScrollX = scrollX
        testScrollY = scrollY
        super.init()
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    override var locationInWindow: NSPoint { testLocation }
    override var magnification: CGFloat { testMagnification }
    override var scrollingDeltaX: CGFloat { testScrollX }
    override var scrollingDeltaY: CGFloat { testScrollY }
    override var hasPreciseScrollingDeltas: Bool { true }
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

import AppKit
import SwiftUI
import Vision

@main
private enum FlightMapRenderTest {
    @MainActor static func main() throws {
        var arguments = Array(CommandLine.arguments.dropFirst())
        var preview = Data(previewDocument.utf8)
        if arguments.contains("--apps") { preview = Data(appDocument.utf8) }
        if arguments.contains("--missing-geo") {
            preview = Data(missingGeoDocument.utf8)
        }
        if arguments.contains("--roles") {
            preview = Data(rolesDocument.utf8)
        }
        if arguments.contains("--audit") {
            preview = Data(auditDocument.utf8)
        }
        if arguments.contains("--heat") {
            preview = Data(heatDocument.utf8)
        }
        if arguments.contains("--search") {
            preview = Data(searchDocument.utf8)
        }
        if let index = arguments.firstIndex(of: "--snapshot") {
            guard arguments.indices.contains(index + 1), !arguments[index + 1].hasPrefix("--") else { throw RenderError.failed }
            let path = arguments[index + 1]
            preview = path == "-" ? FileHandle.standardInput.readDataToEndOfFile() : try Data(contentsOf: URL(fileURLWithPath: path))
            arguments.removeSubrange(index...index + 1)
        }
        let output = arguments.first { !$0.hasPrefix("--") } ?? "/tmp/mi-guard-flight-map.png"
        let light = arguments.contains("--light")
        let dracula = arguments.contains("--dracula")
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
            content = AnyView(FlightMapView(data: data,
                                            initialHorizon: arguments.contains("--heat") ? .week : .live,
                                            onSelectRoute: { pickedRoute = $0 }))
        }
        let root = content.frame(width: contentSize.width, height: contentSize.height).padding(20)
            .background(dracula ? FlightAppearancePalette.background : Color(nsColor: .windowBackgroundColor))
            .environment(\.flightUsesDracula, dracula)
            .preferredColorScheme(light && !dracula ? .light : .dark)
        let view = NSHostingView(rootView: root)
        view.appearance = NSAppearance(named: light && !dracula ? .aqua : .darkAqua)
        view.frame = CGRect(origin: .zero, size: surfaceSize)
        let window = NSWindow(contentRect: view.frame, styleMask: [.borderless], backing: .buffered, defer: false)
        window.contentView = view
        view.layoutSubtreeIfNeeded()
        let interacting = arguments.contains("--apps") || arguments.contains("--connections") || arguments.contains("--focus") ||
            arguments.contains("--rank-keys") || arguments.contains("--viewport") || arguments.contains("--roles") ||
            arguments.contains("--audit") || arguments.contains("--heat") || arguments.contains("--search")
        if interacting {
            window.setFrameOrigin(NSPoint(x: -2400, y: -1800))
            window.acceptsMouseMovedEvents = true
            window.orderBack(nil)
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
        }
        let tracking = descendants(view).compactMap { $0 as? FlightMapTrackingView }.first
        if arguments.contains("--apps") {
            try click(try textPoint(containing: "应用路径", in: view), in: window)
            try settle(view)
            _ = try textPointCaseInsensitive(containing: "Studio", in: view)
            _ = try textPointCaseInsensitive(containing: "api.example:443", in: view)
            _ = try textPointCaseInsensitive(containing: "192.0.2.20", in: view)
            _ = try textPointCaseInsensitive(containing: "198.51.100.31", in: view)
            if !compact {
                try click(try textPoint(containing: "只看跨线", in: view), in: window)
                try settle(view)
            }
        }
        if arguments.contains("--connections") {
            try click(try textPoint(containing: "连接", in: view), in: window)
            try settle(view)
            guard descendants(view).contains(where: { $0 is FlightConnectionFindField }) else {
                throw RenderError.controlMissing(["实时连接搜索框"])
            }
        }
        if arguments.contains("--search") {
            try exerciseConnectionSearch(in: view, window: window, pickedRoute: { pickedRoute })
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
        if arguments.contains("--audit") {
            guard let tracking, let beforeScene = tracking.scene,
                  Set(beforeScene.drawings.map(\.id)) == Set(["shared", "unmatched"]),
                  let projected = data.matchAuditProjection().activity,
                  projected.total.active == 1,
                  projected.total.recent == FlightVolume(up: 1, down: 10),
                  projected.total.observed == FlightVolume(up: 10, down: 100) else {
                throw RenderError.controlMissing(["MATCH 审计基线"])
            }
            let togglePoint = try textPoint(containing: "MATCH", in: view)
            try click(togglePoint, in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.18))
            view.layoutSubtreeIfNeeded()
            guard let filteredTracking = descendants(view).compactMap({ $0 as? FlightMapTrackingView }).first,
                  let filteredScene = filteredTracking.scene,
                  filteredScene.drawings.map(\.id) == ["shared"],
                  abs((filteredScene.drawings.first?.weight ?? 0) - 11) < 0.001 else {
                throw RenderError.controlMissing(["MATCH 隐藏未命中线路"])
            }
            let filteredBitmap = try renderedBitmap(view)
            let filteredRows = try recognizedRows(in: filteredBitmap)
            let filteredText = filteredRows.map(\.text).joined(separator: "\n")
            let compactText = filteredText.filter { !$0.isWhitespace }
            for expected in ["MATCH", "匹配连接累计", "连接1", "10B/s", "1B/s"] {
                guard compactText.contains(expected) else {
                    throw RenderError.controlMissing(["MATCH 过滤读数 \(expected)：\(filteredText)"])
                }
            }
            guard filteredRows.contains(where: { $0.text.contains("MATCH 业务连接") }) else {
                throw RenderError.controlMissing(["MATCH 琥珀色审计标识"])
            }
            try click(togglePoint, in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.18))
            view.layoutSubtreeIfNeeded()
            guard let restored = descendants(view).compactMap({ $0 as? FlightMapTrackingView }).first?.scene,
                  Set(restored.drawings.map(\.id)) == Set(["shared", "unmatched"]) else {
                throw RenderError.controlMissing(["MATCH 退出后恢复全部线路"])
            }
            // Leave the visual artifact in audit mode after proving restoration.
            try click(togglePoint, in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.18))
            view.layoutSubtreeIfNeeded()
        }
        if arguments.contains("--heat") {
            let routes = data.routes(for: .week, now: data.generatedAt ?? Date())
            let heat = FlightTargetHeat(routes: routes)
            let totals = Dictionary(uniqueKeysWithValues: heat.regions.map { ($0.id, $0.bytes) })
            guard totals["US"] == 5 << 20, totals["DE"] == 3 << 20, heat.unknownBytes == 2 << 20 else {
                throw RenderError.controlMissing(["历史目标热力汇总"])
            }
            let legendPoint = try textPoint(containing: "目标地区流量", in: view)
            try click(legendPoint, in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.25))
            view.layoutSubtreeIfNeeded()
            let popovers = NSApplication.shared.windows.filter { $0 !== window && $0.isVisible }.compactMap(\.contentView)
            var popoverText = ""
            var popoverView: NSView?
            for candidate in popovers {
                let text = try recognizedText(in: renderedBitmap(candidate))
                if text.contains("目标地区观测流量") {
                    popoverText = text
                    popoverView = candidate
                    break
                }
            }
            for expected in ["目标地区观测流量", "5 MB", "3 MB", "目标地区未知", "2 MB"] {
                guard popoverText.contains(expected) else {
                    throw RenderError.controlMissing(["热力弹窗 \(expected)：\(popoverText)"])
                }
            }
            if let popoverView {
                let popoverURL = URL(fileURLWithPath: output).deletingPathExtension()
                    .appendingPathExtension("popover.png")
                try renderedPNG(popoverView).write(to: popoverURL, options: .atomic)
            }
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
        let bitmap = try view.sRGBSnapshot()
        if dracula && !compact && (!interacting || arguments.contains("--search")) {
            // Sample ocean at two latitudes inside the map. A background gradient
            // can agree with the palette at one end while missing it elsewhere.
            for latitude in [0.45, 0.72] {
                let y = Int(latitude * Double(bitmap.pixelsHigh))
                let water = (12..<88).filter { column in
                    bitmap.isDraculaBackground(x: column * bitmap.pixelsWide / 100, y: y)
                }
                guard water.count >= 10 else { throw RenderError.controlMissing(["地图海洋底色 #282A36"]) }
            }
        }
        guard bitmap.pixelsWide >= Int(surfaceSize.width), bitmap.pixelsHigh >= Int(surfaceSize.height),
              let image = bitmap.representation(using: .png, properties: [:]) else {
            throw RenderError.failed
        }
        try image.write(to: URL(fileURLWithPath: output), options: .atomic)
        if arguments.contains("--apps") {
            try click(try textPointCaseInsensitive(containing: "api.example:443", in: view), in: window)
            try settle(view)
            guard pickedRoute == "api" else { throw RenderError.controlMissing(["应用请求定位航线"]) }
        }
        if let (id, point) = hovered {
            try click(point, in: window)
            RunLoop.main.run(until: Date().addingTimeInterval(0.12))
            guard pickedRoute == id else { throw RenderError.controlMissing(["点击固定航线"]) }
        }
        if arguments.contains("--connections"), !panel,
           let first = data.activity?.connections(on: data.live).first {
            try click(try textPointCaseInsensitive(containing: first.destination, in: view), in: window)
            try settle(view)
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

    @MainActor
    private static func exerciseConnectionSearch(in view: NSView, window: NSWindow,
                                                 pickedRoute: () -> String?) throws {
        guard let field = connectionSearchField(in: view) else {
            throw RenderError.controlMissing(["常驻实时连接搜索框"])
        }

        try enter("research", in: field, window: window)
        try settle(view)
        try requireScene(["shared": 55], in: view, purpose: "按规则组过滤")
        try requireRows(containing: ["docs.example:443"], excluding: ["video.example:443", "ordinary.example:443"],
                        in: view, purpose: "按规则组打开匹配连接")

        try enter("203.0.113.10", in: connectionSearchField(in: view), window: window)
        try settle(view)
        try requireScene(["shared": 55], in: view, purpose: "按解析 IP 过滤")
        try requireRows(containing: ["docs.example:443"], excluding: ["video.example:443"],
                        in: view, purpose: "解析 IP 对应连接")

        // Both docs and video use the same route. The filtered route weight must
        // contain only docs, proving that route membership did not widen the scope.
        try enter("docs.example", in: connectionSearchField(in: view), window: window)
        try settle(view)
        try requireScene(["shared": 55], in: view, purpose: "共享线路连接级过滤")
        try requireRows(containing: ["docs.example:443"], excluding: ["video.example:443"],
                        in: view, purpose: "共享线路只显示命中连接")

        try click(try regexTogglePoint(in: view), in: window)
        try settle(view)
        guard connectionSearchField(in: view)?.placeholderString?.contains("正则表达式") == true else {
            throw RenderError.controlMissing(["正则搜索状态"])
        }
        try enter(#"^video\.example:443$"#, in: connectionSearchField(in: view), window: window)
        try settle(view)
        try requireScene(["shared": 11], in: view, purpose: "正则过滤")
        try requireRows(containing: ["video.example:443"], excluding: ["docs.example:443"],
                        in: view, purpose: "正则连接结果")

        try enter("[", in: connectionSearchField(in: view), window: window)
        try settle(view)
        try requireScene([:], in: view, purpose: "无效正则清空投影")
        try requireText("正则表达式无效", in: view, purpose: "无效正则提示")

        try enter(#"^absent\.example$"#, in: connectionSearchField(in: view), window: window)
        try settle(view)
        try requireScene([:], in: view, purpose: "无匹配清空投影")
        try requireText("没有匹配", in: view, purpose: "无匹配提示")

        try enter("", in: connectionSearchField(in: view), window: window)
        try settle(view)
        try requireScene(["shared": 5_499, "ordinary": 4_888], in: view, purpose: "清除搜索恢复线路")

        try click(try regexTogglePoint(in: view), in: window)
        try settle(view)
        try enter("RuleSet", in: connectionSearchField(in: view), window: window)
        try settle(view)
        try requireScene(["shared": 55], in: view, purpose: "选择前过滤")
        try click(try textPointCaseInsensitive(containing: "docs.example:443", in: view), in: window)
        try settle(view)
        guard pickedRoute() == "shared",
              descendants(view).compactMap({ $0 as? FlightMapTrackingView }).first?.preferred == "shared" else {
            throw RenderError.controlMissing(["选择搜索结果并固定线路高亮"])
        }
    }

    private static func connectionSearchField(in view: NSView) -> FlightConnectionFindField? {
        descendants(view).compactMap { $0 as? FlightConnectionFindField }.first(where: { !$0.isHidden })
    }

    private static func regexTogglePoint(in view: NSView) throws -> NSPoint {
        guard let field = connectionSearchField(in: view) else {
            throw RenderError.controlMissing(["正则切换旁的实时连接搜索框"])
        }
        // The SwiftUI toggle is the next HStack item after this AppKit-backed
        // field. Anchor the native event to the field instead of a window pixel.
        return field.convert(NSPoint(x: field.bounds.maxX + 34, y: field.bounds.midY), to: nil)
    }

    @MainActor
    private static func enter(_ text: String, in field: FlightConnectionFindField?, window: NSWindow) throws {
        guard let field else { throw RenderError.controlMissing(["实时连接搜索框"]) }
        guard window.makeFirstResponder(field) else { throw RenderError.controlMissing(["搜索框焦点"]) }
        field.selectText(nil)
        guard let editor = field.currentEditor() as? NSTextView else {
            throw RenderError.controlMissing(["搜索框原生编辑器"])
        }
        let length = (editor.string as NSString).length
        editor.setSelectedRange(NSRange(location: 0, length: length))
        editor.insertText(text, replacementRange: editor.selectedRange())
        field.sendAction(field.action, to: field.target)
    }

    @MainActor
    private static func settle(_ view: NSView, for interval: TimeInterval = 0.22) throws {
        RunLoop.main.run(until: Date().addingTimeInterval(interval))
        view.layoutSubtreeIfNeeded()
    }

    @MainActor
    private static func requireScene(_ expected: [String: Double], in view: NSView, purpose: String) throws {
        var actual: [String: Double]?
        for _ in 0..<20 {
            view.layoutSubtreeIfNeeded()
            actual = descendants(view).compactMap({ $0 as? FlightMapTrackingView }).first?.scene.map {
                Dictionary(uniqueKeysWithValues: $0.drawings.map { ($0.id, $0.weight) })
            }
            if let actual, actual.count == expected.count,
               expected.allSatisfy({ id, weight in abs((actual[id] ?? -.infinity) - weight) < 0.001 }) {
                return
            }
            RunLoop.main.run(until: Date().addingTimeInterval(0.05))
        }
        guard let actual else {
            throw RenderError.controlMissing(["\(purpose)：地图场景"])
        }
        throw RenderError.controlMissing(["\(purpose)：线路和速率 \(actual)"])
    }

    private static func requireRows(containing included: [String], excluding excluded: [String],
                                    in view: NSView, purpose: String) throws {
        let text = try recognizedText(in: renderedBitmap(view))
        let compact = text.filter { !$0.isWhitespace }.lowercased()
        guard included.allSatisfy({ compact.contains($0.lowercased()) }),
              excluded.allSatisfy({ !compact.contains($0.lowercased()) }) else {
            throw RenderError.controlMissing(["\(purpose)：\(text)"])
        }
    }

    private static func requireText(_ expected: String, in view: NSView, purpose: String) throws {
        let text = try recognizedText(in: renderedBitmap(view))
        guard text.filter({ !$0.isWhitespace }).contains(expected.filter({ !$0.isWhitespace })) else {
            throw RenderError.controlMissing(["\(purpose)：\(text)"])
        }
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

    private static func recognizedRows(in bitmap: NSBitmapImageRep) throws -> [(text: String, box: CGRect)] {
        guard let image = bitmap.cgImage else { throw RenderError.failed }
        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.recognitionLanguages = ["zh-Hans", "en-US"]
        request.usesLanguageCorrection = false
        try VNImageRequestHandler(cgImage: image).perform([request])
        return (request.results ?? []).compactMap { observation in
            observation.topCandidates(1).first.map { ($0.string, observation.boundingBox) }
        }
    }

    private static func recognizedText(in bitmap: NSBitmapImageRep) throws -> String {
        try recognizedRows(in: bitmap).map(\.text).joined(separator: "\n")
    }

    private static func textPoint(containing text: String, in view: NSView) throws -> NSPoint {
        let bitmap = try renderedBitmap(view)
        guard let row = try recognizedRows(in: bitmap).first(where: { $0.text.contains(text) }) else {
            throw RenderError.controlMissing(["可点击文字 \(text)"])
        }
        return NSPoint(x: view.bounds.minX + row.box.midX * view.bounds.width,
                       y: view.bounds.minY + row.box.midY * view.bounds.height)
    }

    private static func textPointCaseInsensitive(containing text: String, in view: NSView) throws -> NSPoint {
        let bitmap = try renderedBitmap(view)
        guard let row = try recognizedRows(in: bitmap).first(where: {
            $0.text.localizedCaseInsensitiveContains(text)
        }) else {
            throw RenderError.controlMissing(["可点击文字 \(text)"])
        }
        return NSPoint(x: view.bounds.minX + row.box.midX * view.bounds.width,
                       y: view.bounds.minY + row.box.midY * view.bounds.height)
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

    private static let appDocument = #"""
    {
        "generatedAt":"2026-12-23T06:00:00Z","online":true,"preferredOriginID":"CN",
        "live":[
            {"id":"api","chain":"AI → 🇺🇲 US-Stable → US 03","hops":["AI","🇺🇲 US-Stable","US 03"],
             "entryIP":"198.51.100.31",
             "observedExit":{"ip":"192.0.2.20","country":"US","colo":"IAD","at":"2026-12-23T05:57:17Z"},
             "entry":{"id":"JP","name":"JP"},"target":{"id":"US","name":"US"},"downloadBytes":20000000,"activeConnections":2,"recent":{"up":2000,"down":1400000}},
            {"id":"login","chain":"Google → 🇺🇲 US-Stable → US 01","hops":["Google","🇺🇲 US-Stable","US 01"],
             "entryIP":"2001:db8:fffe:bbbb:aaaa:ffee:1234:5678",
             "observedExit":{"ip":"192.0.2.20","country":"US","colo":"IAD","at":"2026-12-23T05:58:09Z"},
             "entry":{"id":"HK","name":"HK"},"target":{"id":"US","name":"US"},"downloadBytes":500000,"activeConnections":1,"recent":{"up":4000,"down":8000}},
            {"id":"media","chain":"媒体 → 🇸🇬 狮城节点 → SG 04","hops":["媒体","🇸🇬 狮城节点","SG 04"],
             "observedExit":{"ip":"2001:db8:1234:5678:abcd:efab:1111:2","country":"SG","colo":"SIN","at":"2026-12-23T05:49:55Z"},
             "entry":{"id":"SG","name":"SG"},"target":{"id":"AU","name":"AU"},"downloadBytes":10000000,"activeConnections":1,"recent":{"up":4000,"down":800000}}
        ],
        "activity":{
            "since":"2026-12-23T05:55:00Z","intervalSeconds":1,"coreMeter":true,
            "total":{"active":4,"observed":{"up":140000,"down":30040000},"recent":{"up":10000,"down":2208000}},
            "links":[],
            "connections":[
                {"id":"1","routeID":"api","destination":"api.example:443","network":"TCP","process":"agent","application":"Studio","rule":"RuleSet","ruleGroup":"ai","bytes":{"up":90000,"down":10000000},"recent":{"up":1500,"down":700000}},
                {"id":"2","routeID":"api","destination":"api.example:443","network":"TCP","process":"agent","application":"Studio","rule":"RuleSet","ruleGroup":"ai","bytes":{"up":10000,"down":10000000},"recent":{"up":500,"down":700000}},
                {"id":"3","routeID":"login","destination":"login.example:443","network":"TCP","process":"Studio","application":"Studio","rule":"RuleSet","ruleGroup":"google","bytes":{"up":20000,"down":500000},"recent":{"up":4000,"down":8000}},
                {"id":"4","routeID":"media","destination":"assets.example:443","network":"UDP","process":"Studio","application":"Studio","rule":"GeoSite","ruleGroup":"media","bytes":{"up":20000,"down":10000000},"recent":{"up":4000,"down":800000}}
            ]
        }
    }
    """#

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

    private static let auditDocument = #"""
    {
        "generatedAt":"2026-12-01T03:00:00Z","online":true,"preferredOriginID":"CN",
        "live":[
            {"id":"shared","chain":"共享路径","hops":["共享路径"],"entry":{"id":"JP","name":"Japan"},
             "target":{"id":"US","name":"United States"},"downloadBytes":3300,"uploadBytes":330,
             "activeConnections":2,"recent":{"up":33,"down":330}},
            {"id":"unmatched","chain":"普通路径","hops":["普通路径"],"entry":{"id":"SG","name":"Singapore"},
             "target":{"id":"DE","name":"Germany"},"downloadBytes":3000,"uploadBytes":300,
             "activeConnections":1,"recent":{"up":30,"down":300}}
        ],
        "activity":{
            "since":"2026-12-01T02:59:00Z","intervalSeconds":1,"coreMeter":true,
            "total":{"active":3,"observed":{"up":330,"down":3300},"recent":{"up":33,"down":330}},
            "links":[
                {"name":"共享路径","active":2,"observed":{"up":30,"down":300},"recent":{"up":3,"down":30}},
                {"name":"普通路径","active":1,"observed":{"up":300,"down":3000},"recent":{"up":30,"down":300}}
            ],
            "connections":[
                {"id":"match","routeID":"shared","destination":"fallback.example:443","network":"TCP","rule":"MATCH",
                 "bytes":{"up":10,"down":100},"recent":{"up":1,"down":10}},
                {"id":"other","routeID":"shared","destination":"classified.example:443","network":"TCP","rule":"RuleSet",
                 "bytes":{"up":20,"down":200},"recent":{"up":2,"down":20}},
                {"id":"unmatched","routeID":"unmatched","destination":"ordinary.example:443","network":"TCP","rule":"GeoSite",
                 "bytes":{"up":300,"down":3000},"recent":{"up":30,"down":300}}
            ]
        }
    }
    """#

    private static let searchDocument = #"""
    {
        "generatedAt":"2026-12-01T03:00:00Z","online":true,"preferredOriginID":"CN",
        "live":[
            {"id":"shared","chain":"共享入口 → 共享出口","hops":["共享入口","共享出口"],
             "entry":{"id":"JP","name":"Japan"},"exit":{"id":"US","name":"United States"},
             "target":{"id":"DE","name":"Germany"},"downloadBytes":999999,"uploadBytes":99999,
             "activeConnections":9,"recent":{"up":999,"down":9999}},
            {"id":"ordinary","chain":"普通入口 → 普通出口","hops":["普通入口","普通出口"],
             "entry":{"id":"SG","name":"Singapore"},"exit":{"id":"AU","name":"Australia"},
             "target":{"id":"GB","name":"United Kingdom"},"downloadBytes":888888,"uploadBytes":88888,
             "activeConnections":8,"recent":{"up":888,"down":8888}}
        ],
        "activity":{
            "since":"2026-12-01T02:59:00Z","intervalSeconds":2,"coreMeter":true,
            "total":{"active":3,"observed":{"up":160,"down":1600},"recent":{"up":15,"down":150}},
            "links":[
                {"name":"共享入口","active":2,"observed":{"up":130,"down":1300},"recent":{"up":12,"down":120}},
                {"name":"共享出口","active":2,"observed":{"up":130,"down":1300},"recent":{"up":12,"down":120}},
                {"name":"普通入口","active":1,"observed":{"up":30,"down":300},"recent":{"up":3,"down":30}},
                {"name":"普通出口","active":1,"observed":{"up":30,"down":300},"recent":{"up":3,"down":30}}
            ],
            "connections":[
                {"id":"docs","routeID":"shared","destination":"docs.example:443",
                 "resolvedDestination":"203.0.113.10:443","network":"TCP","process":"Safari",
                 "rule":"RuleSet","ruleGroup":"research","inbound":"TUN",
                 "bytes":{"up":100,"down":1000},"recent":{"up":10,"down":100}},
                {"id":"video","routeID":"shared","destination":"video.example:443",
                 "resolvedDestination":"203.0.113.11:443","network":"UDP","process":"Player",
                 "rule":"GeoSite","ruleGroup":"video","inbound":"TUN",
                 "bytes":{"up":30,"down":300},"recent":{"up":2,"down":20}},
                {"id":"ordinary","routeID":"ordinary","destination":"ordinary.example:80",
                 "resolvedDestination":"198.51.100.20:80","network":"TCP","process":"curl",
                 "rule":"MATCH","inbound":"TUN",
                 "bytes":{"up":30,"down":300},"recent":{"up":3,"down":30}}
            ]
        }
    }
    """#

    private static let heatDocument = #"""
    {
        "generatedAt":"2026-12-01T12:00:00Z","online":false,"preferredOriginID":"CN",
        "buckets":[
            {"start":"2026-11-30T01:00:00Z","end":"2026-11-30T01:01:00Z","chain":"美国历史",
             "entry":{"id":"JP","name":"Japan"},"target":{"id":"US","name":"United States"},
             "downloadBytes":5242880,"connections":5},
            {"start":"2026-11-30T02:00:00Z","end":"2026-11-30T02:01:00Z","chain":"德国历史",
             "entry":{"id":"SG","name":"Singapore"},"target":{"id":"DE","name":"Germany"},
             "downloadBytes":3145728,"connections":3},
            {"start":"2026-11-30T03:00:00Z","end":"2026-11-30T03:01:00Z","chain":"未知目标",
             "entry":{"id":"HK","name":"Hong Kong"},"target":{"id":"unknown","name":"Unknown"},
             "downloadBytes":2097152,"connections":2}
        ]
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

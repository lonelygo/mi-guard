import SwiftUI

private enum FlightMapStyle {
    static let cyan = Color(red: 0.18, green: 0.77, blue: 0.94)
    static let teal = Color(red: 0.20, green: 0.84, blue: 0.69)
    static let violet = Color(red: 0.70, green: 0.43, blue: 0.98)
    static let coral = Color(red: 1.00, green: 0.42, blue: 0.43)
    static let ink = Color(red: 0.025, green: 0.035, blue: 0.055)
    static let captionBand: CGFloat = 86
}

struct FlightMapEmptyState: Equatable {
    let symbol: String
    let title: String
    let detail: String

    static func resolve(routes: [FlightRoute], origin: FlightPlace?, showTargets: Bool,
                        live: Bool, online: Bool, geoNotice: String?) -> FlightMapEmptyState? {
        if routes.isEmpty {
            if live, online {
                return FlightMapEmptyState(symbol: "network.slash", title: "当前没有活跃连接",
                                           detail: "连接出现后会自动显示实时路线和流量。")
            }
            return FlightMapEmptyState(symbol: live ? "antenna.radiowaves.left.and.right" : "map",
                                       title: live ? "等待线路数据" : "所选时段没有航线观测",
                                       detail: live ? "正在等待 Mihomo 返回活跃连接。" : "可以切换时间范围查看其他记录。")
        }
        guard routes.allSatisfy({ $0.legs(origin: origin, includeTarget: showTargets).isEmpty }) else { return nil }
        if !showTargets, routes.contains(where: { !$0.legs(origin: origin, includeTarget: true).isEmpty }) {
            return FlightMapEmptyState(symbol: "eye.slash", title: "目标路线已隐藏",
                                       detail: "打开“显示目标”即可绘制代理出口到目标地区的路线。")
        }
        if !showTargets, origin == nil,
           routes.contains(where: { $0.target?.coordinate != nil }),
           routes.allSatisfy({ $0.entry?.coordinate == nil && $0.exit?.coordinate == nil }) {
            return FlightMapEmptyState(symbol: "eye.slash", title: "显示目标并选择起点",
                                       detail: "当前只有目标地区可定位。打开“显示目标”并选择示意起点后即可绘制路线。")
        }
        if routes.allSatisfy({ !$0.hasKnownGeography }) {
            let trimmed = geoNotice?.trimmingCharacters(in: .whitespacesAndNewlines)
            let reason = trimmed.flatMap { $0.isEmpty ? nil : $0 }
            let fallback = "内核可能只提供了域名，或地区库只有运营商标签。可用 flight_map.route_regions 标注已知线路，或在 flight_map.country_database 中指定其他地区库。"
            let detail = live ? reason ?? fallback
                : "这些历史航线保存时没有地区，已有汇总会继续显示地区未知。设置地区数据库或线路地区后，新观测的路线可以定位。"
            return FlightMapEmptyState(symbol: "mappin.slash", title: "缺少线路地区", detail: detail)
        }
        if origin == nil {
            return FlightMapEmptyState(symbol: "location", title: "选择示意起点",
                                       detail: "线路已有地区信息，选择地图起点后即可补全第一段路线。")
        }
        return FlightMapEmptyState(symbol: "mappin.and.ellipse", title: "已标注单一地区",
                                   detail: "当前线路只有一个可定位地区，或该地区与示意起点相同。")
    }
}

struct FlightMapView: View {
    let data: FlightMapData
    let onSelectRoute: ((String) -> Void)?

    @SwiftUI.State private var horizon: FlightHorizon
    @SwiftUI.State private var showTargets = true
    @SwiftUI.State private var selectedRouteID: String?
    @SwiftUI.State private var choosingOrigin = false
    @SwiftUI.State private var rankingExpanded = false
    @SwiftUI.State private var showConnections = false
    @SwiftUI.State private var focusedHop: String?
    @AppStorage("flightMap.originID") private var originID = ""

    init(data: FlightMapData, initialHorizon: FlightHorizon = .live,
         onSelectRoute: ((String) -> Void)? = nil) {
        self.data = data
        self.onSelectRoute = onSelectRoute
        _horizon = SwiftUI.State(initialValue: initialHorizon)
    }

    var body: some View {
        let routes = data.routes(for: horizon, now: data.generatedAt ?? Date(), hop: focusedHop)
        let origin = data.origin(selectedID: originID.isEmpty ? nil : originID)
        VStack(alignment: .leading, spacing: 10) {
            controls(origin: origin)
            if horizon == .live, let activity = data.activity {
                FlightActivityStrip(activity: activity, hop: $focusedHop, showingConnections: $showConnections)
            }
            GeometryReader { geometry in
                ZStack(alignment: .topTrailing) {
                    map(routes: routes, origin: origin)
                    if showConnections, horizon == .live, let activity = data.activity {
                        FlightConnectionsInspector(activity: activity, routes: routes, close: { showConnections = false }) { routeID in
                            select(routeID)
                            showConnections = false
                        }
                        .frame(width: max(1, min(420, geometry.size.width - 24, max(295, geometry.size.width * 0.44))),
                               height: max(90, geometry.size.height - FlightMapStyle.captionBand - 24))
                        .padding(12)
                    } else if rankingExpanded {
                        routeList(routes: routes)
                            .frame(width: min(292, max(238, geometry.size.width * 0.32)))
                            .frame(maxHeight: max(190, geometry.size.height - 72), alignment: .top)
                            .padding(12)
                            .transition(.move(edge: .trailing).combined(with: .opacity))
                    } else {
                        Button { withAnimation(.easeOut(duration: 0.18)) { rankingExpanded = true } } label: {
                            Label("线路排行 \(routes.count)", systemImage: "list.number")
                                .font(.callout.weight(.semibold))
                                .padding(.horizontal, 11).padding(.vertical, 8)
                                .background(.ultraThinMaterial, in: Capsule())
                        }
                        .buttonStyle(.plain).padding(12)
                        .help("展开线路流量排行")
                    }
                }
            }
        }
        .onAppear {
            preserveOrSelectFirst(in: routes)
        }
        .onChange(of: routes.map(\.id)) { _ in preserveOrSelectFirst(in: routes) }
        .onChange(of: horizon) { _ in showConnections = false }
    }

    private func controls(origin: FlightPlace?) -> some View {
        HStack(spacing: 12) {
            Picker("时间范围", selection: $horizon) {
                ForEach(FlightHorizon.allCases) { value in Text(value.title).tag(value) }
            }
            .pickerStyle(.segmented).frame(maxWidth: 330)

            Spacer(minLength: 8)
            Toggle("显示目标", isOn: $showTargets).toggleStyle(.switch).controlSize(.small)
                .help("补充代理出口到目标地区的线路")
            Button { choosingOrigin.toggle() } label: {
                Label(origin?.displayName ?? "选择起点", systemImage: "location")
            }
            .disabled(data.originChoices.allSatisfy { $0.coordinate == nil })
            .help("仅保存地区级示意起点，不保存 IP 或城市")
            .popover(isPresented: $choosingOrigin, arrowEdge: .bottom) {
                FlightOriginPicker(origins: data.originChoices, selectedID: $originID) { choosingOrigin = false }
            }
        }
    }

    private func map(routes: [FlightRoute], origin: FlightPlace?) -> some View {
        let emptyState = FlightMapEmptyState.resolve(routes: routes, origin: origin, showTargets: showTargets,
                                                     live: horizon == .live, online: data.online,
                                                     geoNotice: data.geoNotice)
        return FlightMapCanvas(routes: routes, origin: origin, showTargets: showTargets, animated: horizon == .live,
                        metered: horizon == .live && data.activity != nil,
                        selectedRouteID: selectedRouteID,
                        bottomReserved: selectedRouteID == nil ? 0 : FlightMapStyle.captionBand,
                        emptyState: emptyState) { id in
            select(id)
        }
        .overlay(alignment: .bottom) {
            if let route = routes.first(where: { $0.id == selectedRouteID }) {
                FlightRouteCaption(route: route, live: horizon == .live,
                                   interval: horizon == .live ? data.activity?.intervalSeconds : nil)
                    .padding(.horizontal, 18).padding(.bottom, 16)
            }
        }
        .clipShape(RoundedRectangle(cornerRadius: 14))
        .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(Color.secondary.opacity(0.22), lineWidth: 0.7))
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func routeList(routes: [FlightRoute]) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text(horizon == .live ? "活跃线路" : "已观测流量排行").font(.headline)
                Spacer()
                Text("\(routes.count)").font(.caption.monospacedDigit()).foregroundColor(.secondary)
                Button { withAnimation(.easeOut(duration: 0.18)) { rankingExpanded = false } } label: {
                    Image(systemName: "xmark").frame(width: 20, height: 20)
                }
                .buttonStyle(.plain).help("收起线路排行")
            }
            if horizon == .live {
                Text(data.activity == nil ? "字节数为当前活跃连接建立以来的累计值。" : "按最近一个采样间隔的传输量排序，累计值来自当前活跃连接。")
                    .font(.caption).foregroundColor(.secondary)
            } else {
                Text("守护进程每 10 秒采样。短连接和连接关闭前的末段可能缺失，观测量是实际流量的下界。")
                    .font(.caption).foregroundColor(.secondary).fixedSize(horizontal: false, vertical: true)
            }
            if routes.isEmpty {
                VStack(spacing: 7) {
                    Image(systemName: "map").font(.title2).foregroundColor(.secondary)
                    Text(horizon == .live ? (data.online ? "当前没有活跃连接" : "尚无实时快照") : "所选时段没有观测记录").font(.callout)
                        .multilineTextAlignment(.center).foregroundColor(.secondary)
                }.frame(maxWidth: .infinity).padding(.vertical, 28)
            } else {
                ScrollView {
                    LazyVStack(spacing: 7) {
                        ForEach(routes) { route in
                            FlightRouteRow(route: route, selected: route.id == selectedRouteID) { select(route.id) }
                        }
                    }
                }
            }
        }
        .padding(14)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Color.white.opacity(0.10), lineWidth: 0.7))
        .shadow(color: .black.opacity(0.22), radius: 16, y: 6)
    }

    private func preserveOrSelectFirst(in routes: [FlightRoute]) {
        if !routes.contains(where: { $0.id == selectedRouteID }) { selectedRouteID = routes.first?.id }
    }

    private func select(_ id: String) {
        selectedRouteID = id
        onSelectRoute?(id)
    }
}

private struct FlightOriginPicker: View {
    let origins: [FlightPlace]
    @Binding var selectedID: String
    let dismiss: () -> Void
    @SwiftUI.State private var search = ""

    var body: some View {
        let query = search.trimmingCharacters(in: .whitespacesAndNewlines)
        let rows = origins.filter { place in
            place.coordinate != nil && (query.isEmpty || place.displayName.localizedCaseInsensitiveContains(query)
                                        || place.id.localizedCaseInsensitiveContains(query))
        }
        VStack(alignment: .leading, spacing: 10) {
            Text("示意起点").font(.headline)
            TextField("搜索地区或代码", text: $search).textFieldStyle(.roundedBorder)
            ScrollView {
                LazyVStack(spacing: 2) {
                    ForEach(rows) { place in
                        Button {
                            selectedID = place.id
                            dismiss()
                        } label: {
                            HStack {
                                Text(place.displayName).lineLimit(1)
                                Spacer()
                                Text(place.id).font(.caption.monospaced()).foregroundColor(.secondary)
                                if selectedID == place.id { Image(systemName: "checkmark").foregroundColor(FlightMapStyle.cyan) }
                            }
                            .padding(.horizontal, 8).frame(height: 30).contentShape(Rectangle())
                        }.buttonStyle(.plain)
                    }
                }
            }
            Text("只保存地区代码，用于地图布局。不会保存 IP 或城市。")
                .font(.caption).foregroundColor(.secondary)
        }
        .padding(14).frame(width: 290, height: 360)
    }
}

private struct FlightRouteRow: View {
    let route: FlightRoute
    let selected: Bool
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 7) {
                    Circle().fill(selected ? FlightMapStyle.cyan : Color.secondary.opacity(0.45)).frame(width: 7, height: 7)
                    Text(route.mapTitle).font(.callout.weight(.medium)).lineLimit(1)
                    Spacer(minLength: 4)
                    Text(FlightMapFormat.bytes(route.bytes)).font(.caption.monospacedDigit()).foregroundColor(.secondary)
                }
                if !route.mapGeography.isEmpty {
                    Text(route.mapGeography.joined(separator: " · ")).font(.caption).foregroundColor(.secondary).lineLimit(2)
                }
                HStack {
                    if route.activeConnections > 0 {
                        Label("\(route.activeConnections) 条", systemImage: "arrow.left.arrow.right")
                    }
                    if !route.hasKnownGeography {
                        Label("地区未知", systemImage: "questionmark.circle")
                    }
                    Spacer(minLength: 0)
                }.font(.caption).foregroundColor(.secondary)
            }
            .padding(9)
            .background(RoundedRectangle(cornerRadius: 8).fill(selected ? FlightMapStyle.cyan.opacity(0.13) : Color.clear))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(route.mapTitle)
        .accessibilityValue("流量 \(FlightMapFormat.bytes(route.bytes))，连接 \(route.activeConnections) 条\(route.hasKnownGeography ? "" : "，地区未知")")
        .accessibilityAddTraits(selected ? [.isSelected] : [])
    }

}

private extension FlightRoute {
    var mapTitle: String {
        let proxy = [entry?.displayName, exit?.displayName].compactMap { $0 }.reduce(into: [String]()) { values, item in
            if values.last != item { values.append(item) }
        }
        var parts = chain.isEmpty ? [] : [chain]
        parts.append(contentsOf: proxy)
        if let target { parts.append(target.displayName) }
        return parts.isEmpty ? "未知线路" : parts.joined(separator: " → ")
    }

    var mapGeography: [String] {
        [entry.map { "代理接入 \($0.displayName)" },
         exit.map { "配置的线路地区 \($0.displayName)" },
         target.map { "目标 \($0.displayName)" }].compactMap { $0 }
    }
}

private struct FlightRouteCaption: View {
    let route: FlightRoute
    let live: Bool
    let interval: Double?

    var body: some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 4) {
                Text(route.mapTitle).font(.callout.weight(.semibold)).lineLimit(2).help(route.mapTitle)
                if !route.mapGeography.isEmpty {
                    Text(route.mapGeography.joined(separator: "  ·  "))
                        .font(.caption).foregroundColor(.white.opacity(0.70)).lineLimit(1)
                }
            }
            Spacer(minLength: 10)
            VStack(alignment: .trailing, spacing: 4) {
                if let interval {
                    Text("↓ \(FlightMapFormat.rate(route.recent?.down ?? 0, seconds: interval))   ↑ \(FlightMapFormat.rate(route.recent?.up ?? 0, seconds: interval))")
                        .font(.callout.monospacedDigit().weight(.semibold))
                } else {
                    Text(FlightMapFormat.bytes(route.bytes)).font(.callout.monospacedDigit().weight(.semibold))
                }
                Text(live ? "\(route.activeConnections) 条活跃连接 · 累计 \(FlightMapFormat.bytes(route.bytes))" : "\(route.activeConnections) 条观测")
                    .font(.caption).foregroundColor(.white.opacity(0.70))
            }
        }
        .foregroundColor(.white)
        .padding(.horizontal, 14).padding(.vertical, 10)
        .frame(maxWidth: 680)
        .background(FlightMapStyle.ink.opacity(0.88), in: RoundedRectangle(cornerRadius: 10))
        .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(Color.white.opacity(0.13), lineWidth: 0.7))
        .shadow(color: .black.opacity(0.35), radius: 10, y: 4)
        .accessibilityElement(children: .combine)
        .accessibilityLabel("已选择线路 \(route.mapTitle)，流量 \(FlightMapFormat.bytes(route.bytes))，\(route.activeConnections) 条\(live ? "活跃连接" : "观测")")
    }
}

private struct FlightMapCanvas: View {
    let routes: [FlightRoute]
    let origin: FlightPlace?
    let showTargets: Bool
    let animated: Bool
    let metered: Bool
    let selectedRouteID: String?
    let bottomReserved: CGFloat
    let emptyState: FlightMapEmptyState?
    let select: (String) -> Void

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.controlActiveState) private var controlActiveState

    var body: some View {
        let activeAnimation = animated && !reduceMotion && controlActiveState != .inactive &&
            (!metered || routes.contains { ($0.recent?.total ?? 0) > 0 })
        ZStack {
            Canvas { context, size in
                drawBackground(context: &context, size: size)
                drawWorld(context: &context, size: projectedSize(size))
            }
            TimelineView(.animation(minimumInterval: activeAnimation ? 1 / 30 : 1,
                                    paused: routes.isEmpty || !activeAnimation)) { timeline in
                Canvas { context, size in
                    let size = projectedSize(size)
                    // Wrapped arcs belong to the geographic viewport, including on letterboxed windows.
                    context.clip(to: Path(FlightProjection.mapRect(in: size)))
                    let peak = max(1, routes.map(weight).max() ?? 1)
                    for route in routes where route.id != selectedRouteID {
                        draw(route: route, context: &context, size: size, peak: peak, selected: false,
                             time: timeline.date.timeIntervalSinceReferenceDate, animate: activeAnimation)
                    }
                    if let selected = routes.first(where: { $0.id == selectedRouteID }) {
                        draw(route: selected, context: &context, size: size, peak: peak, selected: true,
                             time: timeline.date.timeIntervalSinceReferenceDate, animate: activeAnimation)
                    }
                    drawMarkers(context: &context, size: size)
                }
            }
        }
        .background(Color(nsColor: colorScheme == .dark ? .black : .white))
        .contentShape(Rectangle())
        .overlay {
            if let emptyState {
                VStack(spacing: 7) {
                    Image(systemName: emptyState.symbol).font(.title2).foregroundColor(FlightMapStyle.cyan)
                    Text(emptyState.title).font(.headline)
                    Text(emptyState.detail)
                        .font(.callout).foregroundColor(.secondary)
                        .multilineTextAlignment(.center).fixedSize(horizontal: false, vertical: true)
                }
                .padding(.horizontal, 18).padding(.vertical, 15)
                .frame(maxWidth: 530)
                .background(.ultraThinMaterial, in: RoundedRectangle(cornerRadius: 12))
                .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Color.secondary.opacity(0.2), lineWidth: 0.7))
                .padding(.horizontal, 26).padding(.bottom, bottomReserved)
                .allowsHitTesting(false)
                .accessibilityElement(children: .combine)
                .accessibilityLabel("\(emptyState.title)。\(emptyState.detail)")
            }
        }
        .overlay(alignment: .topLeading) {
            HStack(spacing: 10) {
                FlightLegend(color: FlightMapStyle.cyan, title: "起点 → 接入")
                FlightLegend(color: FlightMapStyle.teal, title: "接入 → 配置地区")
                if showTargets { FlightLegend(color: FlightMapStyle.violet, title: "→ 目标") }
            }
            .padding(.horizontal, 10).padding(.vertical, 7)
            .background(.ultraThinMaterial, in: RoundedRectangle(cornerRadius: 8))
            .padding(10)
        }
        .overlay(FlightMapHitTargets(routes: routes, origin: origin, showTargets: showTargets,
                                     selectedRouteID: selectedRouteID, bottomReserved: bottomReserved, select: select))
        .accessibilityElement(children: .contain)
        .accessibilityLabel("网络线路地图")
    }

    private func projectedSize(_ size: CGSize) -> CGSize {
        CGSize(width: size.width, height: max(1, size.height - min(bottomReserved, size.height * 0.32)))
    }

    private func drawBackground(context: inout GraphicsContext, size: CGSize) {
        let top = colorScheme == .dark ? Color(red: 0.045, green: 0.060, blue: 0.082) : Color(red: 0.925, green: 0.955, blue: 0.960)
        let bottom = colorScheme == .dark ? FlightMapStyle.ink : Color(red: 0.845, green: 0.905, blue: 0.910)
        context.fill(Path(CGRect(origin: .zero, size: size)), with: .linearGradient(Gradient(colors: [top, bottom]),
                                                                                   startPoint: .zero, endPoint: CGPoint(x: 0, y: size.height)))
    }

    private func drawWorld(context: inout GraphicsContext, size: CGSize) {
        let rect = FlightProjection.mapRect(in: size)
        let cloud = FlightLandDotCache.cloud(in: size)
        let spacing = rect.width / CGFloat(cloud.columns)
        let diameter = min(2.2, max(1.25, spacing * 0.25))
        var dots = Path()
        for point in cloud.normalizedPoints {
            let center = CGPoint(x: rect.minX + point.x * rect.width, y: rect.minY + point.y * rect.height)
            dots.addEllipse(in: CGRect(x: center.x - diameter / 2, y: center.y - diameter / 2,
                                       width: diameter, height: diameter))
        }
        let color = colorScheme == .dark ? Color.white.opacity(0.22)
            : Color(red: 0.15, green: 0.34, blue: 0.35).opacity(0.30)
        context.fill(dots, with: .color(color))
    }

    private func draw(route: FlightRoute, context: inout GraphicsContext, size: CGSize, peak: Int64,
                      selected: Bool, time: TimeInterval, animate: Bool) {
        let weight = weight(route)
        let width = routeWidth(weight, peak: peak) + (selected ? 0.35 : 0)
        let opacity = selected ? 0.86 : (metered && weight == 0 ? 0.18 : 0.50)
        for (legIndex, leg) in route.legs(origin: origin, includeTarget: showTargets).enumerated() {
            guard let from = leg.from.coordinate, let to = leg.to.coordinate else { continue }
            let color = legColor(leg.kind).opacity(opacity)
            for arc in FlightProjection.shiftedArcs(from: from, to: to, in: size) {
                var path = Path(); path.move(to: arc.0); path.addQuadCurve(to: arc.2, control: arc.1)
                context.stroke(path, with: .color(color), style: StrokeStyle(lineWidth: width, lineCap: .round))
                if animate && (!metered || weight > 0) {
                    let speed = 0.10 + Double(route.activeConnections.clamped(to: 0...20)) / 260
                    let progress = (time * speed + Double(legIndex) * 0.19).truncatingRemainder(dividingBy: 1)
                    if !metered || (route.recent?.up ?? 0) > 0 {
                        drawPulse(at: progress, arc: arc, width: width, color: color, context: &context)
                    }
                    if metered && (route.recent?.down ?? 0) > 0 {
                        drawPulse(at: 1 - progress, arc: arc, width: width, color: color, context: &context)
                    }
                }
            }
        }
    }

    private func weight(_ route: FlightRoute) -> Int64 { metered ? route.recent?.total ?? 0 : route.bytes }

    private func drawPulse(at progress: Double, arc: (CGPoint, CGPoint, CGPoint), width: CGFloat,
                           color: Color, context: inout GraphicsContext) {
        let point = FlightProjection.quadraticPoint(progress, start: arc.0, control: arc.1, end: arc.2)
        let radius = max(1.8, width / 2)
        let dot = CGRect(x: point.x - radius, y: point.y - radius, width: radius * 2, height: radius * 2)
        context.fill(Path(ellipseIn: dot.insetBy(dx: -1, dy: -1)), with: .color(color.opacity(0.24)))
        context.fill(Path(ellipseIn: dot), with: .color(color))
    }

    private func drawMarkers(context: inout GraphicsContext, size: CGSize) {
        var places: [String: (FlightPlace, Color)] = [:]
        if let origin, origin.coordinate != nil { places[origin.id] = (origin, FlightMapStyle.cyan) }
        for route in routes {
            if let entry = route.entry, entry.coordinate != nil { places[entry.id] = (entry, FlightMapStyle.cyan) }
            if let exit = route.exit, exit.coordinate != nil { places[exit.id] = (exit, FlightMapStyle.teal) }
            if showTargets, let target = route.target, target.coordinate != nil { places[target.id] = (target, FlightMapStyle.violet) }
        }
        for (_, item) in places {
            guard let coordinate = item.0.coordinate, let point = FlightProjection.point(for: coordinate, in: size) else { continue }
            context.fill(Path(ellipseIn: CGRect(x: point.x - 5, y: point.y - 5, width: 10, height: 10)),
                         with: .color(item.1.opacity(0.18)))
            context.fill(Path(ellipseIn: CGRect(x: point.x - 2, y: point.y - 2, width: 4, height: 4)), with: .color(item.1))
        }
    }

    private func legColor(_ kind: FlightLegKind) -> Color {
        switch kind {
        case .originToEntry: return FlightMapStyle.cyan
        case .entryToExit: return FlightMapStyle.teal
        case .exitToTarget: return FlightMapStyle.violet
        }
    }

    private func routeWidth(_ bytes: Int64, peak: Int64) -> CGFloat {
        guard bytes > 0, peak > 0 else { return 0.9 }
        let ratio = log10(Double(bytes) + 1) / max(1, log10(Double(peak) + 1))
        return 0.65 + CGFloat(ratio) * 1.2
    }
}

private struct FlightLegend: View {
    let color: Color
    let title: String

    var body: some View {
        HStack(spacing: 5) {
            Capsule().fill(color).frame(width: 15, height: 3)
            Text(title).font(.caption2).foregroundColor(.secondary)
        }
    }
}

private struct FlightMapHitTargets: View {
    let routes: [FlightRoute]
    let origin: FlightPlace?
    let showTargets: Bool
    let selectedRouteID: String?
    let bottomReserved: CGFloat
    let select: (String) -> Void

    var body: some View {
        GeometryReader { geometry in
            ZStack {
                ForEach(routes) { route in
                    let size = CGSize(width: geometry.size.width,
                                      height: max(1, geometry.size.height - min(bottomReserved, geometry.size.height * 0.32)))
                    if let point = routeFocus(route, size: size) {
                        Button { select(route.id) } label: { Color.clear.frame(width: 30, height: 30) }
                            .buttonStyle(.plain).position(point)
                            .accessibilityLabel("选择线路 \(route.id)")
                            .accessibilityAddTraits(route.id == selectedRouteID ? [.isSelected] : [])
                    }
                }
            }
        }
    }

    private func routeFocus(_ route: FlightRoute, size: CGSize) -> CGPoint? {
        guard let leg = route.legs(origin: origin, includeTarget: showTargets).last,
              let from = leg.from.coordinate, let to = leg.to.coordinate else { return nil }
        return FlightProjection.visibleMidpoint(from: from, to: to, in: size)
    }
}

enum FlightMapFormat {
    static let byteFormatter: ByteCountFormatter = {
        let value = ByteCountFormatter()
        value.allowedUnits = [.useKB, .useMB, .useGB, .useTB]
        value.countStyle = .binary
        return value
    }()

    static func bytes(_ value: Int64) -> String {
        value < 1024 ? "\(max(0, value)) B" : byteFormatter.string(fromByteCount: value)
    }

    static func rate(_ bytesInInterval: Int64, seconds: Double) -> String {
        guard seconds > 0 else { return "—" }
        let rate = (Double(max(0, bytesInInterval)) / seconds).rounded()
        return bytes(rate >= Double(Int64.max) ? Int64.max : Int64(rate)) + "/s"
    }
}

private extension Int {
    func clamped(to range: ClosedRange<Int>) -> Int { Swift.min(range.upperBound, Swift.max(range.lowerBound, self)) }
}

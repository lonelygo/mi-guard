import SwiftUI

enum FlightMapStyle {
    static let cyan = adaptive(dark: FlightAppearancePalette.cyan,
                               light: NSColor(srgbRed: 0.025, green: 0.43, blue: 0.62, alpha: 1))
    static let teal = adaptive(dark: FlightAppearancePalette.green,
                               light: NSColor(srgbRed: 0.0, green: 0.47, blue: 0.36, alpha: 1))
    static let violet = adaptive(dark: FlightAppearancePalette.purple,
                                 light: NSColor(srgbRed: 0.49, green: 0.22, blue: 0.72, alpha: 1))

    private static func adaptive(dark: Color, light: NSColor) -> Color {
        let darkColor = NSColor(dark)
        return Color(nsColor: NSColor(name: nil) { appearance in
            appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? darkColor : light
        })
    }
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
        if FlightRoleModel.hasLocalTopology(routes: routes, origin: origin, includeTarget: showTargets) { return nil }
        if !showTargets, routes.contains(where: { !$0.legs(origin: origin, includeTarget: true).isEmpty }) {
            return FlightMapEmptyState(symbol: "eye.slash", title: "目标路线已隐藏",
                                       detail: "打开“显示目标”即可绘制代理出口到目标地区的路线。")
        }
        if !showTargets, origin == nil,
           routes.contains(where: { $0.target?.coordinate != nil }),
           routes.allSatisfy({ $0.entry?.coordinate == nil && $0.mapExit?.coordinate == nil }) {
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
    let sampleFresh: Bool
    let evidenceSource: FlightEvidenceSource?
    let onSelectRoute: ((String) -> Void)?

    @SwiftUI.State private var horizon: FlightHorizon
    @SwiftUI.State private var showTargets = true
    @SwiftUI.State private var selectedRouteID: String?
    @SwiftUI.State private var pinnedID: String?
    @SwiftUI.State private var mapHover: String?
    @SwiftUI.State private var hoverPoint: CGPoint?
    @SwiftUI.State private var listHover: String?
    @SwiftUI.State private var rankingExpanded = false
    @SwiftUI.State private var showConnections = false
    @SwiftUI.State private var showApps = false
    @SwiftUI.State private var focusedHop: String?
    @SwiftUI.State private var choosingOrigin = false
    @SwiftUI.State private var matchOnly = false
    @SwiftUI.State private var searchText = ""
    @SwiftUI.State private var query = FlightConnectionSearchQuery("")
    @SwiftUI.State private var filtered: (scope: FlightFilterRequest.Scope, frame: FlightMapData, error: String?)?
    @SwiftUI.State private var actionPresentation: FlightActionPresentation?
    @SwiftUI.State private var evidenceRefreshRevision = 0
    @FocusState private var rankingFocused: Bool
    @SwiftUI.State private var viewport = FlightViewport()
    @StateObject private var sceneCache = FlightSceneCache()
    @AppStorage("flightMap.originID") private var originID = ""

    init(data: FlightMapData, sampleFresh: Bool = true, evidenceSource: FlightEvidenceSource? = nil, initialHorizon: FlightHorizon = .live,
         onSelectRoute: ((String) -> Void)? = nil) {
        self.data = data
        self.sampleFresh = sampleFresh
        self.evidenceSource = evidenceSource
        self.onSelectRoute = onSelectRoute
        _horizon = SwiftUI.State(initialValue: initialHorizon)
    }

    var body: some View {
        let request = horizon == .live && (matchOnly || !query.isEmpty)
            ? FlightFilterRequest(frame: data, query: query, matchOnly: matchOnly) : nil
        // An incoming sample can reuse the preceding result while it is filtered.
        // A changed search or a restarted observer cannot reuse those rows.
        let current = request?.scope == filtered?.scope ? filtered : nil
        let frame = current?.frame ?? data
        let routes = frame.routes(for: horizon, now: frame.generatedAt ?? Date(), hop: focusedHop)
        let origin = data.origin(selectedID: originID.isEmpty ? nil : originID)
        VStack(alignment: .leading, spacing: 10) {
            controls(origin: origin)
            if horizon == .live {
                searchBar(matches: current?.frame.activity?.usage(for: focusedHop)?.active,
                          error: query.errorDescription ?? current?.error)
            }
            GeometryReader { geometry in
                if request != nil && current == nil {
                    ProgressView("正在筛选实时连接…").frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    map(routes: routes, activity: horizon == .live ? frame.activity : nil, origin: origin,
                        size: geometry.size, searchError: current?.error ?? query.errorDescription)
                }
            }
        }
        .task(id: request) {
            guard let request else { filtered = nil; return }
            let work = Task.detached(priority: .userInitiated) {
                request.frame.connectionProjection(matching: request.query, matchOnly: request.matchOnly)
            }
            let result = await withTaskCancellationHandler(operation: { await work.value }, onCancel: { work.cancel() })
            guard !Task.isCancelled else { return }
            filtered = (request.scope, result.frame, result.error)
        }
        .onAppear { reconcile(routes) }
        .onChange(of: routes.map(\.id)) { _ in reconcile(routes) }
        .onChange(of: horizon) { _ in resetFocus(); showConnections = false; viewport.reset(); filtered = nil }
        .onChange(of: originID) { _ in resetFocus(); viewport.reset() }
        .onChange(of: focusedHop) { _ in resetFocus() }
        .onChange(of: matchOnly) { _ in resetFocus() }
        .onChange(of: showConnections) { open in
            mapHover = nil
            listHover = nil
            if open { rankingExpanded = false; pinnedID = nil }
        }
        .onDisappear { resetFocus(); filtered = nil }
        .sheet(item: $actionPresentation) { presentation in
            FlightActionSheet(
                source: presentation.source,
                group: presentation.group,
                canStartNewActions: presentation.canStart(currentSource: evidenceSource, horizon: horizon,
                                                            sampleFresh: sampleFresh,
                                                            liveRouteIDs: Set(data.live.map(\.id))),
                onComplete: { evidenceRefreshRevision += 1 }
            )
        }
    }

    private func controls(origin: FlightPlace?) -> some View {
        HStack(spacing: 12) {
            Picker("时间范围", selection: $horizon) {
                ForEach(FlightHorizon.allCases) { value in Text(value.title).tag(value) }
            }
            .pickerStyle(.segmented).frame(maxWidth: 330)
            Spacer(minLength: 8)
            Toggle("显示目标", isOn: $showTargets).toggleStyle(.switch).controlSize(.small)
                .help("显示已定位的目标地区")
            Button { choosingOrigin.toggle() } label: {
                Label(origin?.displayName ?? "选择起点", systemImage: "location")
            }
            .disabled(data.originChoices.allSatisfy { $0.coordinate == nil })
            .popover(isPresented: $choosingOrigin, arrowEdge: .bottom) {
                FlightOriginPicker(origins: data.originChoices, selectedID: $originID) { choosingOrigin = false }
            }
        }
    }

    private func searchBar(matches: Int?, error: String?) -> some View {
        HStack(spacing: 9) {
            FlightSearchField(text: Binding(get: { searchText }, set: { updateSearch($0, regex: query.usesRegularExpression) }),
                              regex: query.usesRegularExpression)
                .frame(minWidth: 135, maxWidth: 440).frame(height: 24)
            Toggle("正则", isOn: Binding(get: { query.usesRegularExpression }, set: { updateSearch(searchText, regex: $0) }))
                .toggleStyle(.button).controlSize(.small).help("使用不区分大小写的正则表达式")
            if let error {
                Label(error, systemImage: "exclamationmark.circle").foregroundColor(.orange).font(.caption)
                    .lineLimit(1).help(error)
            } else if !query.isEmpty, let matches {
                Text("匹配 \(matches) 条连接").font(.caption.monospacedDigit()).foregroundColor(.secondary)
                    .fixedSize()
            }
            Spacer(minLength: 0)
            Toggle("仅看 MATCH", isOn: $matchOnly).toggleStyle(.button).controlSize(.small)
                .fixedSize().help("只统计命中兜底规则的业务连接")
        }
    }

    private func updateSearch(_ text: String, regex: Bool) {
        let next = FlightConnectionSearchQuery(text, regularExpression: regex)
        if query.isEmpty && !next.isEmpty && !showConnections {
            showApps = false
            showConnections = true
        }
        searchText = text
        query = next
        resetFocus()
    }

    private func map(routes: [FlightRoute], activity: FlightActivity?, origin: FlightPlace?, size: CGSize,
                     searchError: String?) -> some View {
        let live = horizon == .live
        let auditing = live && matchOnly
        let heat = !live && showTargets && !routes.isEmpty ? FlightTargetHeat(routes: routes) : nil
        let interval = activity.map { sampleFresh ? $0.intervalSeconds : 0 }
        let stripHeight: CGFloat = activity == nil ? 0 : 66
        let railTop = stripHeight + 12
        let rankWidth = min(282, max(214, size.width * 0.31))
        let effectiveID = showConnections ? nil : (pinnedID ?? listHover ?? mapHover)
        let subject = routes.first { $0.id == effectiveID }
        let selected = routes.first { $0.id == selectedRouteID }
        let empty = live && !query.isEmpty && routes.isEmpty && data.online
            ? FlightMapEmptyState(symbol: "magnifyingglass", title: searchError ?? "没有匹配的实时连接",
                                  detail: searchError == nil ? "可以更换关键词、清空搜索或调整筛选范围。" : "请调整表达式，或切回普通搜索。")
            : auditing && routes.isEmpty && data.online
            ? FlightMapEmptyState(symbol: "line.3.horizontal.decrease.circle", title: "当前范围没有 MATCH 连接",
                                  detail: "新连接命中兜底规则后会自动出现在这里。")
            : FlightMapEmptyState.resolve(routes: routes, origin: origin, showTargets: showTargets,
                                                live: live, online: data.online, geoNotice: data.geoNotice)
        let input = FlightMapScene.Input(routes: routes, origin: origin, showTargets: showTargets,
                                         live: live, interval: interval, size: size, top: stripHeight * 0.68, bottom: 56)
        let scene = sceneCache.scene(input)
        return ZStack(alignment: .topTrailing) {
            FlightMapCanvas(scene: scene, animated: live,
                            interval: interval, selectedRouteID: selectedRouteID, focusedRouteID: effectiveID,
                            topReserved: input.top, bottomReserved: input.bottom, emptyState: empty,
                            viewport: $viewport, matchOnly: auditing, heat: heat,
                            hover: { id, point in
                                guard !showConnections, !rankingExpanded, pinnedID == nil else { return }
                                mapHover = id
                                if let point { hoverPoint = point }
                            },
                            select: { id in pin(id) })
            if let activity {
                FlightActivityStrip(activity: activity, interval: interval ?? 0, filtered: auditing || !query.isEmpty,
                                    hop: $focusedHop, showingConnections: $showConnections, showingApps: $showApps)
                    .frame(maxWidth: min(820, size.width - (size.width >= 880 ? 155 : 20)))
                    .padding([.top, .horizontal], 10)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            HStack(spacing: 8) {
                if auditing {
                    Label("MATCH 业务连接", systemImage: "line.diagonal")
                        .font(.caption.weight(.medium)).foregroundColor(.orange)
                        .padding(.horizontal, 9).padding(.vertical, 6).flightGlass(8)
                } else {
                    legend(showTargets)
                }
                if let heat { FlightHeatLegend(heat: heat) }
            }
            .padding(.leading, 12).padding(.top, railTop).frame(maxWidth: .infinity, alignment: .leading)
            if !viewport.isIdentity {
                Button { viewport.reset() } label: {
                    Label("回到全图", systemImage: "arrow.down.right.and.arrow.up.left")
                        .font(.caption.weight(.medium)).padding(.horizontal, 8).padding(.vertical, 5).flightGlass(8)
                }
                .buttonStyle(.plain).padding(.leading, 12).padding(.top, railTop + 36)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            if showConnections, let activity {
                FlightConnectionsInspector(activity: activity, interval: interval ?? 0, routes: routes,
                                           showingApps: $showApps,
                                           emptyText: searchError ?? (query.isEmpty ? "当前线路没有活跃连接" : "没有匹配的连接"),
                                           close: { showConnections = false }) { id in
                    showConnections = false
                    hoverPoint = nil
                    pin(id)
                }
                .frame(width: max(1, min(470, size.width - 24, max(326, size.width * 0.47))))
                .frame(maxHeight: max(90, size.height - railTop - 12), alignment: .top)
                .padding(.trailing, 12).padding(.top, railTop)
            } else if rankingExpanded {
                routeList(routes: routes)
                    .frame(width: rankWidth, height: max(110, size.height - railTop - 18))
                    .padding(.trailing, 12).padding(.top, railTop)
            } else {
                Button {
                    mapHover = nil
                    rankingExpanded = true
                } label: {
                    Label("线路排行 \(routes.count)", systemImage: "list.number")
                        .font(.callout.weight(.semibold)).padding(.horizontal, 10).padding(.vertical, 6)
                        .flightGlass(9)
                }
                .buttonStyle(.plain).padding(.trailing, 12).padding(.top, size.width >= 880 ? 17 : railTop)
            }

            if let subject {
                FlightFocusOverlay(route: subject, detail: activity?.details[subject.id], interval: interval,
                                   live: live, showTargets: showTargets, point: rankingExpanded ? nil : hoverPoint,
                                   stopXs: scene.visibleStopXs(for: subject.id, viewport: viewport),
                                   available: size, top: railTop, trailing: rankingExpanded ? rankWidth + 22 : 0,
                                   close: pinnedID == nil ? nil : { resetFocus() },
                                   evidenceSource: evidenceSource, horizon: horizon,
                                   fullActivity: live && sampleFresh ? data.activity : nil,
                                   evidenceRefreshRevision: evidenceRefreshRevision,
                                   requestAction: { group in presentAction(group: group, routeID: subject.id) })
            } else if let selected, !rankingExpanded, !showConnections {
                FlightRouteCaption(route: selected, showTargets: showTargets, live: live, interval: interval)
                    .padding(.horizontal, 18).padding(.bottom, 12)
                    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottom)
                    .allowsHitTesting(false)
            }
        }
        .frame(width: size.width, height: size.height)
        .clipShape(RoundedRectangle(cornerRadius: 14))
        .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(Color.secondary.opacity(0.23), lineWidth: 0.7).allowsHitTesting(false))
    }

    private func legend(_ targets: Bool) -> some View {
        HStack(spacing: 11) {
            legendItem(FlightMapStyle.cyan, "→ 接入")
            legendItem(FlightMapStyle.teal, "→ 出口")
            if targets { legendItem(FlightMapStyle.violet, "→ 目标") }
        }
        .font(.caption2.weight(.medium)).padding(.horizontal, 9).padding(.vertical, 6)
        .flightGlass(8)
    }

    private func legendItem(_ tint: Color, _ title: String) -> some View {
        HStack(spacing: 5) {
            Capsule().fill(tint).frame(width: 13, height: 2.5)
            Text(title)
        }
    }

    private func routeList(routes: [FlightRoute]) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text(horizon == .live ? "活跃线路" : "已观测流量排行").font(.headline)
                Text("\(routes.count)").font(.caption.monospacedDigit()).foregroundColor(.secondary)
                Spacer()
                Button { closeRanking() } label: { Image(systemName: "xmark").frame(width: 22, height: 22) }
                    .buttonStyle(.plain).accessibilityLabel("收起线路排行")
            }
            if routes.isEmpty {
                Text(horizon == .live ? "当前范围没有活跃连接" : "所选时段没有观测记录").foregroundColor(.secondary)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollViewReader { proxy in
                    ScrollView {
                        LazyVStack(spacing: 3) {
                            ForEach(routes) { route in
                                FlightRouteRow(route: route, showTargets: showTargets, selected: route.id == (listHover ?? selectedRouteID),
                                               interval: horizon == .live ? data.activity.map { sampleFresh ? $0.intervalSeconds : 0 } : nil) {
                                    listHover = nil
                                    pin(route.id)
                                    rankingFocused = true
                                }
                                .id(route.id)
                                .onHover { inside in
                                    if inside { listHover = route.id }
                                    else if listHover == route.id { listHover = nil }
                                }
                            }
                        }
                    }
                    .onChange(of: selectedRouteID) { id in if let id { proxy.scrollTo(id) } }
                }
            }
        }
        .padding(12).frame(maxHeight: .infinity, alignment: .topLeading).flightGlass(12)
        .focusable().focused($rankingFocused)
        .onAppear { rankingFocused = true }
        .onMoveCommand { direction in
            guard !routes.isEmpty, direction == .up || direction == .down else { return }
            let i = routes.firstIndex { $0.id == selectedRouteID } ?? (direction == .up ? routes.count : -1)
            listHover = nil
            pin(routes[min(routes.count - 1, max(0, i + (direction == .up ? -1 : 1)))].id)
        }
        .onExitCommand { closeRanking() }
        .help("用上下方向键查看线路")
    }

    private func closeRanking() {
        rankingExpanded = false
        resetFocus()
    }

    private func reconcile(_ rows: [FlightRoute]) {
        let ids = Set(rows.map(\.id))
        if !ids.contains(selectedRouteID ?? "") { selectedRouteID = rows.first?.id }
        if let pinnedID, !ids.contains(pinnedID) { self.pinnedID = nil }
        if let mapHover, !ids.contains(mapHover) { self.mapHover = nil }
        if let listHover, !ids.contains(listHover) { self.listHover = nil }
    }

    private func pin(_ id: String) {
        selectedRouteID = id
        pinnedID = id
        onSelectRoute?(id)
    }

    private func presentAction(group: String, routeID: String) {
        guard let evidenceSource, horizon == .live, sampleFresh,
              data.live.contains(where: { $0.id == routeID }), pinnedID == routeID else { return }
        actionPresentation = FlightActionPresentation(source: evidenceSource, group: group, routeID: routeID)
    }

    private func resetFocus() {
        listHover = nil
        mapHover = nil
        hoverPoint = nil
        pinnedID = nil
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
    let showTargets: Bool
    let selected: Bool
    let interval: Double?
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 7) {
                    Circle().fill(selected ? FlightMapStyle.cyan : Color.secondary.opacity(0.45)).frame(width: 7, height: 7)
                    Text(route.mapTitle).font(.callout.weight(.medium)).lineLimit(1)
                    Spacer(minLength: 4)
                    Text(interval.map { FlightMapFormat.rate(route.recent?.total ?? 0, seconds: $0) } ?? FlightMapFormat.bytes(route.bytes))
                        .font(.caption.monospacedDigit()).foregroundColor(.secondary)
                }
                let geography = route.mapGeography(showTargets: showTargets)
                if !geography.isEmpty {
                    Text(verbatim: geography).font(.caption).foregroundColor(.secondary).lineLimit(2)
                }
                if let ip = route.entryIP {
                    Text(verbatim: "接入 \(ip)").font(.caption.monospaced()).foregroundColor(FlightMapStyle.cyan)
                        .lineLimit(1).minimumScaleFactor(0.85).truncationMode(.middle).help(ip)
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
        .accessibilityLabel(route.mapTitle + (route.entryIP.map { "，接入 IP \($0)" } ?? ""))
        .accessibilityValue("流量 \(FlightMapFormat.bytes(route.bytes))，连接 \(route.activeConnections) 条\(route.hasKnownGeography ? "" : "，地区未知")")
        .accessibilityAddTraits(selected ? [.isSelected] : [])
    }

}

extension FlightRoute {
    var mapTitle: String {
        if !chain.isEmpty { return chain }
        return target?.displayName ?? mapExit?.displayName ?? entry?.displayName ?? "未知线路"
    }

    func mapGeography(showTargets: Bool) -> String {
        let path = FlightRoleModel.path(route: self, origin: nil, includeTarget: showTargets)
        return path.points.map { point in
            let name = point.role == .exit ? (observedExit?.place == nil ? "配置出口" : "观测出口") : point.role.title
            let code = point.place.countryCode ?? (point.place.id.count == 2 ? point.place.id : point.place.displayName)
            return "\(name) \(code)"
        }.joined(separator: " → ")
    }
}

private struct FlightRouteCaption: View {
    let route: FlightRoute
    let showTargets: Bool
    let live: Bool
    let interval: Double?

    var body: some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 4) {
                Text(route.mapTitle).font(.callout.weight(.semibold)).lineLimit(2).help(route.mapTitle)
                let geography = route.mapGeography(showTargets: showTargets)
                if !geography.isEmpty {
                    Text(verbatim: geography)
                        .font(.caption).foregroundColor(.secondary).lineLimit(1)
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
                    .font(.caption).foregroundColor(.secondary)
            }
        }
        .padding(.horizontal, 14).padding(.vertical, 10)
        .frame(maxWidth: 680)
        .flightGlass(12)
        .accessibilityElement(children: .combine)
        .accessibilityLabel("已选择线路 \(route.mapTitle)，流量 \(FlightMapFormat.bytes(route.bytes))，\(route.activeConnections) 条\(live ? "活跃连接" : "观测")")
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

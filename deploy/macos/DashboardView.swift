import SwiftUI

// Select the Monterey property wrapper explicitly on SDKs that also export a State macro.
private typealias ViewState<Value> = SwiftUI.State<Value>

enum DashboardStyle {
    static let accent = Color(nsColor: NSColor(name: nil) { appearance in
        if appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua {
            return NSColor(srgbRed: 0x8b / 255, green: 0xe9 / 255, blue: 0xfd / 255, alpha: 1)
        }
        return NSColor(srgbRed: 0.02, green: 0.43, blue: 0.45, alpha: 1)
    })
}

private struct DashboardCardModifier: ViewModifier {
    let padding: CGFloat
    @Environment(\.flightUsesDracula) private var usesDracula

    func body(content: Content) -> some View {
        content.padding(padding)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 11).fill(
                usesDracula ? FlightAppearancePalette.background : Color(nsColor: .controlBackgroundColor)
            ))
            .overlay(RoundedRectangle(cornerRadius: 11).strokeBorder(
                usesDracula ? FlightAppearancePalette.comment.opacity(0.72)
                    : Color(nsColor: .separatorColor).opacity(0.6), lineWidth: 0.7
            ))
    }
}

private extension DashboardSection {
    var dashboardTitle: String {
        switch self {
        case .overview: return "概览"
        case .nodes: return "节点分析"
        case .selections: return "线路选用"
        case .flights: return "飞行地图"
        case .scores: return "出口记分板"
        case .notifications: return "通知记录"
        }
    }

    var dashboardSymbol: String {
        switch self {
        case .overview: return "square.grid.2x2"
        case .nodes: return "waveform.path.ecg"
        case .selections: return "arrow.triangle.branch"
        case .flights: return "map"
        case .scores: return "list.number"
        case .notifications: return "bell"
        }
    }
}

extension View {
    func dashboardCard(_ padding: CGFloat = 16) -> some View {
        modifier(DashboardCardModifier(padding: padding))
    }

    func dashboardAppearance(_ choice: FlightAppearanceChoice) -> some View {
        modifier(DashboardAppearance(choice: choice))
    }
}

private struct DashboardAppearance: ViewModifier {
    let choice: FlightAppearanceChoice
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        let dracula = choice.usesDracula(colorScheme: scheme)
        return content
            .background(dracula ? FlightAppearancePalette.background : Color(nsColor: .windowBackgroundColor))
            .background(DashboardWindowBackdrop(dracula: dracula).frame(width: 0, height: 0).accessibilityHidden(true))
            .foregroundColor(dracula ? FlightAppearancePalette.foreground : .primary)
            .accentColor(dracula ? FlightAppearancePalette.cyan : DashboardStyle.accent)
            .environment(\.flightUsesDracula, dracula)
    }
}

/// AppKit paints the title bar outside the SwiftUI content. Resolve its
/// background from the same appearance as the page, including system changes.
private struct DashboardWindowBackdrop: NSViewRepresentable {
    let dracula: Bool

    final class Backdrop: NSView {
        var dracula = false { didSet { if oldValue != dracula { apply() } } }

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            apply()
        }

        private func apply() {
            guard let window else { return }
            window.backgroundColor = dracula ? FlightAppearancePalette.windowBackground : .windowBackgroundColor
            window.titlebarAppearsTransparent = dracula
        }
    }

    func makeNSView(context: Context) -> Backdrop { Backdrop() }
    func updateNSView(_ view: Backdrop, context: Context) { view.dracula = dracula }
}

struct DashboardDisclosureButton<Label: View>: View {
    @Binding var isExpanded: Bool
    @ViewBuilder let label: () -> Label

    var body: some View {
        Button {
            isExpanded.toggle()
        } label: {
            HStack(spacing: 9) {
                HStack(spacing: 9) { label() }
                    .frame(maxWidth: .infinity, alignment: .leading)
                Image(systemName: isExpanded ? "chevron.down" : "chevron.right")
                    .font(.caption.weight(.semibold)).flightSecondaryText().accessibilityHidden(true)
            }
            .frame(maxWidth: .infinity, minHeight: 28, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityValue(isExpanded ? "已展开" : "已折叠")
    }
}

struct DashboardView: View {
    @ObservedObject var controller: DashboardController
    var showSettings: () -> Void

    var body: some View {
        HStack(spacing: 0) {
            DashboardSidebar(controller: controller, showSettings: showSettings)
            Divider()
            if controller.section == .flights {
                if controller.showExitMap {
                    ExitMapView(source: ExitProbeSource(readerURL: controller.readerURL, configURL: controller.configURL),
                                exitMode: $controller.showExitMap, requestedID: $controller.requestedExitID,
                                controller: controller.exitMap)
                        .id(controller.configURL)
                } else {
                    FlightPanel(reader: controller.readerURL, configURL: controller.configURL, exitMode: $controller.showExitMap)
                        .id(controller.configURL)
                }
            } else if controller.section == .scores {
                ExitScoreView(controller: controller.scores, source: ExitProbeSource(readerURL: controller.readerURL, configURL: controller.configURL))
                    .id(controller.configURL)
            } else if controller.section == .notifications {
                NotificationInboxView(controller: controller)
            } else {
                DashboardPage(section: controller.section, snapshot: controller.snapshot,
                              history: DashboardHistory(controller.snapshot?.samples ?? []),
                              problem: controller.problem, loading: controller.loading, refresh: controller.refresh,
                              exitInspector: controller.exitInspector,
                              exitSource: ExitProbeSource(readerURL: controller.readerURL, configURL: controller.configURL),
                              requestedDecisionID: controller.requestedDecisionID,
                              navigate: { controller.clearDecisionFocus(); controller.section = $0 },
                              focusDecision: controller.focusDecision)
                    .id(controller.configURL)
            }
        }
        .frame(minWidth: 835, idealWidth: 1080, maxWidth: .infinity, minHeight: 565, idealHeight: 700, maxHeight: .infinity)
        .dashboardAppearance(controller.appearanceChoice)
    }
}

private struct DashboardSidebar: View {
    @ObservedObject var controller: DashboardController
    let showSettings: () -> Void
    @Environment(\.flightUsesDracula) private var usesDracula
    @FocusState private var focusedSection: DashboardSection?
    private static let icon = Bundle.main.url(forResource: "AppIcon", withExtension: "icns").flatMap { NSImage(contentsOf: $0) }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 9) {
                if let icon = Self.icon {
                    Image(nsImage: icon).resizable().frame(width: 32, height: 32).accessibilityHidden(true)
                } else {
                    Image(systemName: "shield.lefthalf.fill").font(.system(size: 22, weight: .medium))
                        .foregroundColor(DashboardStyle.accent).frame(width: 32, height: 32).accessibilityHidden(true)
                }
                Text("mi-guard").font(.system(size: 17, weight: .semibold))
            }
            .padding(.horizontal, 16).padding(.top, 19).padding(.bottom, 16)

            VStack(spacing: 2) { navigationRows }
                .padding(.horizontal, 8)
            Spacer(minLength: 0)

            Divider()
            Button(action: showSettings) {
                Label("设置…", systemImage: "gearshape")
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 17).padding(.vertical, 11).contentShape(Rectangle())
            }
            .buttonStyle(.plain).help("打开 mi-guard 设置 (⌘,)")
        }
        .frame(width: 176).background(FlightSidebarBackground())
    }

    private var navigationRows: some View {
        ForEach(DashboardSection.allCases, id: \.self) { section in
            let selected = section == controller.section
            let highlight = usesDracula ? FlightAppearancePalette.surface : DashboardStyle.accent.opacity(0.16)
            Button { select(section) } label: {
                HStack(spacing: 9) {
                    Image(systemName: section.dashboardSymbol)
                        .frame(width: 19).foregroundColor(selected ? DashboardStyle.accent : .secondary)
                    Text(section.dashboardTitle).fontWeight(selected ? .semibold : .regular)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 9).frame(height: 32)
                .background(RoundedRectangle(cornerRadius: 7).fill(selected ? highlight : .clear))
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .focused($focusedSection, equals: section)
            .onMoveCommand { move($0, from: section) }
            .accessibilityAddTraits(selected ? [.isSelected] : [])
        }
    }

    private func move(_ direction: MoveCommandDirection, from section: DashboardSection) {
        let sections = DashboardSection.allCases
        guard direction == .up || direction == .down, let index = sections.firstIndex(of: section) else { return }
        let next = direction == .up ? index - 1 : index + 1
        guard sections.indices.contains(next) else { return }
        select(sections[next])
        focusedSection = sections[next]
    }

    private func select(_ section: DashboardSection) {
        if section == .selections { controller.clearDecisionFocus() }
        controller.section = section
    }
}

private struct FlightSidebarBackground: View {
    @Environment(\.flightUsesDracula) private var usesDracula

    @ViewBuilder var body: some View {
        if usesDracula { FlightAppearancePalette.background }
        else { Rectangle().fill(.regularMaterial) }
    }
}

private struct DashboardPage: View {
    let section: DashboardSection
    let snapshot: DashboardSnapshot?
    let history: DashboardHistory
    let problem: String?
    let loading: Bool
    let refresh: () -> Void
    @ObservedObject var exitInspector: ExitInspectorController
    let exitSource: ExitProbeSource
    let requestedDecisionID: String?
    let navigate: (DashboardSection) -> Void
    let focusDecision: (String) -> Void
    @ViewState private var requested: DashboardSeries?
    @ViewState private var period = DashboardPeriod.all
    @ViewState private var search = ""

    var body: some View {
        let query = section == .nodes ? search.trimmingCharacters(in: .whitespacesAndNewlines) : ""
        let selection = history.selection(requested, matching: query)
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 4) {
                    Text(section.dashboardTitle).font(.system(size: 26, weight: .semibold))
                        .accessibilityAddTraits(.isHeader)
                    if let snapshot { Text(subtitle(snapshot)).font(.callout).flightSecondaryText() }
                }
                Spacer()
                if loading { ProgressView().controlSize(.small).accessibilityLabel("正在读取记录") }
                Button(action: refresh) { Label("刷新", systemImage: "arrow.clockwise") }
                    .disabled(loading).help("重新读取本地记录")
            }
            .padding(.horizontal, 22).padding(.top, 18).padding(.bottom, 15)

            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if let problem {
                        VStack(alignment: .leading, spacing: 6) {
                            Label(snapshot == nil ? "无法读取本地记录" : "读取失败，正在显示上一次的记录", systemImage: "exclamationmark.triangle")
                                .font(.headline)
                            Text(verbatim: problem).font(.callout).textSelection(.enabled)
                        }.dashboardCard()
                    }
                    if let snapshot {
                        switch section {
                        case .overview, .nodes:
                            if section == .overview {
                                ManagedRoutesCard(groups: snapshot.groups.filter { $0.effectiveRole == .managed },
                                                  decisions: snapshot.decisionHistory,
                                                  onSelections: { navigate(.selections) }, onDecision: focusDecision)
                                BudgetSummary(snapshot: snapshot, history: history)
                                if let monitor = snapshot.monitor { MonitorStatusView(monitor: monitor) }
                            } else if !history.routes.isEmpty {
                                RouteBrowser(history: history, routes: history.routes.filter { $0.matches(query) },
                                            selected: selection?.route, search: $search, choose: selectRoute)
                            }
                            if let selection {
                                TrendCard(history: history, series: selection, period: $period, inNodes: section == .nodes,
                                          selectRoute: selectRoute, selectSeries: { requested = $0 })
                                if section == .overview {
                                    DashboardOverview(history: history, focus: selection, period: period) { series in
                                        search = ""
                                        requested = series
                                        navigate(.nodes)
                                    }
                                }
                            } else if history.routes.isEmpty {
                                DashboardEmpty(symbol: "waveform.path.ecg", title: "暂无测速记录",
                                               detail: "手动测速或守护进程的测速记录会显示在这里。").dashboardCard()
                            }
                        case .selections:
                            if let warning = snapshot.decisionWarning, !warning.isEmpty {
                                Label(warning, systemImage: "exclamationmark.triangle")
                                    .font(.callout).flightSecondaryText().dashboardCard(12)
                            }
                            if let warning = snapshot.egressWarning, !warning.isEmpty {
                                Label(warning, systemImage: "network.slash")
                                    .font(.callout).flightSecondaryText().dashboardCard(12)
                            }
                            if requestedDecisionID != nil { decisionPanel(snapshot) }
                            if snapshot.groups.isEmpty {
                                DashboardEmpty(symbol: "arrow.triangle.branch", title: "暂无线路选用记录",
                                               detail: "首次观测到策略组的选用节点后，这里会显示节点和观测时段。").dashboardCard()
                            } else {
                                if snapshot.groups.allSatisfy({ $0.lastSeen == nil }) {
                                    Text("运行 mihomo-guard check 或启动 daemon 后，这里会记录各组实际选用的节点。")
                                        .font(.callout).flightSecondaryText()
                                }
                                SelectionGroupsCard(groups: snapshot.groups, decisions: snapshot.decisionHistory,
                                                    inspector: exitInspector, source: exitSource,
                                                    refresh: refresh, onDecision: focusDecision)
                                ExitInspectorCard(controller: exitInspector, source: exitSource, refresh: refresh)
                            }
                            if requestedDecisionID == nil { decisionPanel(snapshot) }
                        case .flights, .notifications, .scores:
                            EmptyView()
                        }
                    } else if problem == nil {
                        DashboardEmpty(symbol: loading ? "clock" : "tray", title: loading ? "正在读取本地记录…" : "尚未载入记录",
                                       detail: loading ? "" : "选择配置文件或刷新以读取测速历史。").dashboardCard()
                    }
                }
                .padding(.horizontal, 22).padding(.bottom, 20).frame(maxWidth: .infinity, alignment: .leading)
            }
            .id(section == .selections ? "selections/" + (requestedDecisionID ?? "") : section.rawValue)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .onAppear { if let selection { requested = selection } }
        .onChange(of: selection) { if let choice = $0 { requested = choice } }
    }

    private func subtitle(_ snapshot: DashboardSnapshot) -> String {
        switch section {
        case .overview:
            return "本期 \(DashboardFormat.date.string(from: snapshot.cycleStart)) 起 · \(DashboardFormat.date.string(from: snapshot.cycleEnd)) 结转"
        case .nodes: return "\(history.routes.count) 条测速路径 · \(history.sampleCount) 条历史记录"
        case .selections: return "选用时长截至各策略组的末次观测"
        case .flights: return "Mihomo 内核路由的实时与历史流向"
        case .scores: return "出口记分板"
        case .notifications: return "通知记录"
        }
    }

    private func decisionPanel(_ snapshot: DashboardSnapshot) -> some View {
        DecisionHistoryPanel(decisions: snapshot.decisionHistory,
                             selected: snapshot.selectedDecision.flatMap { $0.id == requestedDecisionID ? $0 : nil },
                             requestedID: requestedDecisionID, onDecision: focusDecision)
    }

    private func selectRoute(_ route: DashboardRoute) { requested = history.profiles[route]?.first }
}

struct DashboardEmpty: View {
    let symbol: String
    let title: String
    let detail: String

    var body: some View {
        VStack(spacing: 7) {
            Image(systemName: symbol).font(.title2).flightSecondaryText().accessibilityHidden(true)
            Text(title).font(.headline)
            if !detail.isEmpty { Text(detail).font(.callout).flightSecondaryText() }
        }
        .multilineTextAlignment(.center).frame(maxWidth: .infinity).padding(.vertical, 16)
    }
}

private struct BudgetSummary: View {
    let snapshot: DashboardSnapshot
    let history: DashboardHistory

    var body: some View {
        let settled = DashboardFormat.settled(used: snapshot.usedBytes, pending: snapshot.pendingBytes)
        HStack(alignment: .top, spacing: 15) {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 6) {
                    metricLabel("账期额度占用", "gauge")
                    Spacer(minLength: 0)
                    Text(verbatim: snapshot.budgetPolicyLabel)
                        .font(.caption.weight(.medium))
                        .foregroundColor(snapshot.allowOverBudget == true || snapshot.usedBytes >= snapshot.budgetBytes ? .orange : .secondary)
                }
                HStack(alignment: .firstTextBaseline, spacing: 5) {
                    Text(verbatim: DashboardFormat.bytes(snapshot.usedBytes)).font(.system(size: 21, weight: .semibold))
                    Text(verbatim: "/ \(DashboardFormat.bytes(snapshot.budgetBytes))").font(.callout).flightSecondaryText()
                    Spacer(minLength: 0)
                    if snapshot.overageBytes > 0 {
                        Text(verbatim: "超出 \(DashboardFormat.bytes(snapshot.overageBytes))").font(.caption).foregroundColor(.orange)
                    } else {
                        Text(verbatim: "剩余 \(DashboardFormat.bytes(snapshot.budgetBytes - snapshot.usedBytes))").font(.caption).flightSecondaryText()
                    }
                }.lineLimit(1).minimumScaleFactor(0.8)
                GeometryReader { geometry in
                    let cap = Double(max(1, snapshot.budgetBytes))
                    let used = min(1, max(0, Double(snapshot.usedBytes) / cap))
                    let paid = min(used, Double(settled) / cap)
                    ZStack(alignment: .leading) {
                        Capsule().fill(Color.secondary.opacity(0.14))
                        Rectangle().fill(DashboardStyle.accent.opacity(0.43)).frame(width: geometry.size.width * used)
                        Rectangle().fill(DashboardStyle.accent).frame(width: geometry.size.width * paid)
                    }.clipShape(Capsule())
                }.frame(height: 4).accessibilityHidden(true)
                Text(verbatim: "已结算 \(DashboardFormat.bytes(settled)) · 待结算 \(DashboardFormat.bytes(snapshot.pendingBytes))")
                    .font(.caption).flightSecondaryText()
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .help("\(snapshot.budgetPolicyLabel) · 额度 \(snapshot.budgetBytes) B，占用 \(snapshot.usedBytes) B，其中已结算 \(settled) B，待结算 \(snapshot.pendingBytes) B。测速和 Google 地区校验按请求上限预留，按实际用量结算。")
            .accessibilityElement(children: .ignore).accessibilityLabel("本账期测速预算")
            .accessibilityValue("\(snapshot.budgetPolicyLabel)，额度 \(snapshot.budgetBytes) 字节，占用 \(snapshot.usedBytes) 字节，其中已结算 \(settled) 字节，待结算 \(snapshot.pendingBytes) 字节")
            Divider()
            HStack(alignment: .top, spacing: 14) {
                VStack(alignment: .leading, spacing: 6) {
                    metricLabel("已观测节点", "server.rack")
                    Text(verbatim: "\(history.nodeCount)").font(.system(size: 21, weight: .semibold)).monospacedDigit()
                    Text("共 \(history.sampleCount) 条测速记录").font(.caption).flightSecondaryText()
                }
                .frame(maxWidth: .infinity, alignment: .leading).help("同一提供方的同名节点只计一次")
                Divider()
                VStack(alignment: .leading, spacing: 6) {
                    metricLabel("上次发起全扫", "clock.arrow.circlepath")
                        .help("记录完整扫描的发起时间。额度不足时也会记录，实际测速结果见历史吞吐量。")
                    if let date = snapshot.lastSweep {
                        Text(verbatim: DashboardFormat.clock.string(from: date)).font(.system(size: 21, weight: .semibold)).monospacedDigit()
                        Text(verbatim: "\(DashboardFormat.date.string(from: date)) 开始").font(.caption).flightSecondaryText()
                    } else {
                        Text("未记录").font(.headline).flightSecondaryText()
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .fixedSize(horizontal: false, vertical: true).dashboardCard()
    }

    private func metricLabel(_ title: String, _ symbol: String) -> some View {
        HStack(spacing: 5) {
            Image(systemName: symbol).foregroundColor(DashboardStyle.accent).accessibilityHidden(true)
            Text(title).flightSecondaryText()
        }.font(.callout)
    }
}

private struct RouteBrowser: View {
    let history: DashboardHistory
    let routes: [DashboardRoute]
    let selected: DashboardRoute?
    @Binding var search: String
    let choose: (DashboardRoute) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("测速路径").font(.headline)
                Spacer()
                Image(systemName: "magnifyingglass").flightSecondaryText().accessibilityHidden(true)
                TextField("搜索节点、提供方或路径", text: $search).textFieldStyle(.roundedBorder).frame(maxWidth: 225)
            }
            if routes.isEmpty {
                HStack {
                    Text("没有匹配的路径").flightSecondaryText()
                    Button("清除搜索") { search = "" }
                }.frame(maxWidth: .infinity).padding(.vertical, 8)
            } else {
                List(selection: Binding<DashboardRoute?>(get: { selected }, set: { if let route = $0 { choose(route) } })) {
                    ForEach(routes, id: \.self) { route in
                        HStack(spacing: 9) {
                            Text(verbatim: route.name).fontWeight(.medium).frame(maxWidth: .infinity, alignment: .leading)
                            Text(verbatim: route.context).flightSecondaryText().frame(maxWidth: .infinity, alignment: .leading)
                            let count = (history.profiles[route] ?? []).reduce(0) { $0 + (history.records[$1]?.count ?? 0) }
                            Text("\(count) 条").font(.caption.monospacedDigit()).flightSecondaryText()
                        }
                        .lineLimit(1).truncationMode(.middle).padding(.vertical, 2).help(route.title).tag(route)
                    }
                }
                .listStyle(.plain).frame(height: CGFloat(min(4, routes.count)) * 27 + 5)
            }
        }.dashboardCard(13)
    }
}

private struct TrendCard: View {
    let history: DashboardHistory
    let series: DashboardSeries
    @Binding var period: DashboardPeriod
    let inNodes: Bool
    let selectRoute: (DashboardRoute) -> Void
    let selectSeries: (DashboardSeries) -> Void
    @ViewState private var expanded = true
    @ViewState private var showRows = false

    var body: some View {
        let all = history.records[series] ?? []
        let domain = period.domain(first: all.first?.time, last: all.last?.time, now: Date())
        let rows = all.filter { domain.contains($0.time) }
        let plot = DashboardPlot(series: series, domain: domain, readings: rows.map { ($0.time, $0.successful ? $0.mbps : nil) })
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 16) {
                DashboardDisclosureButton(isExpanded: $expanded) {
                    Label("历史吞吐量", systemImage: "chart.xyaxis.line").font(.headline)
                }
                if expanded {
                    Picker("历史时段", selection: $period) {
                        ForEach(DashboardPeriod.allCases, id: \.self) { Text($0.title).tag($0) }
                    }.labelsHidden().pickerStyle(.segmented).frame(width: 208)
                }
            }
            if expanded {
                selectors
                measurements(rows: rows, plot: plot)
            }
        }.dashboardCard()
    }

    private var selectors: some View {
        HStack(spacing: 0) {
            if inNodes {
                SeriesLabel(current: series.route.name, detail: series.route.context, selectable: false)
                    .help(series.route.title)
            } else {
                SeriesMenu(name: "节点与路径", current: series.route.name, detail: series.route.context,
                           values: history.routes, selected: Binding(get: { series.route }, set: selectRoute), title: { $0.title })
            }
            Divider().padding(.vertical, 6)
            SeriesMenu(name: "测量方式", current: series.profile.source, detail: series.profile.parameters,
                       values: history.profiles[series.route] ?? [], selected: Binding(get: { series }, set: selectSeries),
                       title: history.profileLabel)
        }
        .fixedSize(horizontal: false, vertical: true)
        .background(RoundedRectangle(cornerRadius: 7).fill(Color.secondary.opacity(0.065)))
    }

    @ViewBuilder private func measurements(rows: [LedgerSample], plot: DashboardPlot) -> some View {
        if let latest = rows.last {
            HStack(alignment: .lastTextBaseline, spacing: 7) {
                if latest.successful {
                    Text(verbatim: DashboardFormat.number(latest.mbps)).font(.system(size: 25, weight: .semibold)).monospacedDigit()
                    Text("Mbps").font(.callout).flightSecondaryText()
                } else {
                    Label("测速失败", systemImage: "xmark.circle").font(.headline).foregroundColor(Color(nsColor: .systemRed))
                }
                Text(verbatim: "最近一次 · \(DashboardFormat.shortStamp.string(from: latest.time))")
                    .font(.caption).flightSecondaryText().help(DashboardFormat.precise.string(from: latest.time))
                Spacer(minLength: 4)
                Text(series.canConnect ? "成功 \(rows.count - plot.failures.count) 次 · 失败 \(plot.failures.count) 次" : "参数或路径不全 · 仅显示独立点")
                    .font(.caption).flightSecondaryText()
            }
            if !latest.successful && !latest.error.isEmpty {
                Text(verbatim: latest.error == "failed" ? "未取得有效的下载结果" : latest.error)
                    .font(.callout).textSelection(.enabled)
            }
            DashboardChart(plot: plot)
            Divider()
            DashboardDisclosureButton(isExpanded: $showRows) {
                Text("测速明细（\(rows.count)）").font(.callout.weight(.medium))
            }
            if showRows { SampleRows(rows: rows) }
        } else {
            VStack(spacing: 0) {
                DashboardEmpty(symbol: "calendar", title: "此时段没有测速记录", detail: "")
                if period != .all { Button("查看全部时段") { period = .all } }
            }.padding(.bottom, 8)
        }
    }
}

private struct SeriesLabel: View {
    let current: String
    let detail: String
    let selectable: Bool

    var body: some View {
        HStack(spacing: 6) {
            VStack(alignment: .leading, spacing: 3) {
                Text(verbatim: current).font(.headline)
                Text(verbatim: detail).font(.caption).flightSecondaryText()
            }.lineLimit(1).truncationMode(.middle)
            Spacer(minLength: 0)
            if selectable { Image(systemName: "chevron.down").font(.caption.weight(.semibold)).flightSecondaryText() }
        }
        .padding(.horizontal, 10).padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct SeriesMenu<Value: Hashable>: View {
    let name: String
    let current: String
    let detail: String
    let values: [Value]
    let selected: Binding<Value>
    let title: (Value) -> String

    var body: some View {
        SeriesLabel(current: current, detail: detail, selectable: true)
            .accessibilityHidden(true)
            .overlay(SeriesPopUp(name: name, titles: values.map(title),
                                 selection: values.firstIndex(of: selected.wrappedValue)) { index in
                if values.indices.contains(index) { selected.wrappedValue = values[index] }
            }.frame(maxWidth: .infinity, maxHeight: .infinity))
            .help(title(selected.wrappedValue))
    }
}

// Keep the native menu, keyboard interaction and VoiceOver control over the full two-line label.
struct SeriesPopUp: NSViewRepresentable {
    let name: String
    let titles: [String]
    let selection: Int?
    let choose: (Int) -> Void

    final class Coordinator: NSObject {
        var choose: (Int) -> Void
        init(choose: @escaping (Int) -> Void) { self.choose = choose }
        @objc func picked(_ sender: NSPopUpButton) { choose(sender.indexOfSelectedItem) }
    }

    final class FullRowPopUpButton: NSPopUpButton {
        override var intrinsicContentSize: NSSize {
            NSSize(width: NSView.noIntrinsicMetric, height: NSView.noIntrinsicMetric)
        }
    }

    func makeCoordinator() -> Coordinator { Coordinator(choose: choose) }

    func makeNSView(context: Context) -> NSPopUpButton {
        let control = FullRowPopUpButton(frame: .zero, pullsDown: false)
        control.isTransparent = true
        control.target = context.coordinator
        control.action = #selector(Coordinator.picked(_:))
        control.setContentHuggingPriority(.defaultLow, for: .horizontal)
        control.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        return control
    }

    func updateNSView(_ control: NSPopUpButton, context: Context) {
        context.coordinator.choose = choose
        if control.itemTitles != titles {
            control.removeAllItems()
            for (index, title) in titles.enumerated() {
                control.menu?.addItem(NSMenuItem(title: title, action: nil, keyEquivalent: ""))
                control.item(at: index)?.tag = index
            }
        }
        control.selectItem(at: selection ?? -1)
        control.setAccessibilityLabel(name)
    }
}

struct ProxyEntryLine: View {
    let title: String
    let entry: ProxyEntry

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 7) {
            Text(title).flightSecondaryText().fixedSize().frame(minWidth: 74, alignment: .leading)
            Text(verbatim: entry.country ?? "未知").fontWeight(.medium).fixedSize().frame(minWidth: 24, alignment: .leading)
            Text(verbatim: entry.ip).font(.caption.monospaced()).foregroundColor(DashboardStyle.accent)
                .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
            if entry.streams > 1 { Text("×\(entry.streams) 流").flightSecondaryText().fixedSize() }
        }.font(.caption)
            .help("代理对端 \(entry.ip) · 地区由本机 IP 库估算，HTTP 204 延迟单独测量。")
    }
}

private struct SampleRows: View {
    let rows: [LedgerSample]

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 10) {
                Text("本地时间").frame(width: 150, alignment: .leading)
                Text("吞吐量（Mbps）").frame(maxWidth: .infinity, alignment: .leading)
                Text("探测延迟").frame(width: 64, alignment: .trailing)
                Text("实际下载量").frame(width: 96, alignment: .trailing)
                Text("失败 / 尝试").frame(width: 66, alignment: .trailing)
            }
            .font(.caption.weight(.medium)).flightSecondaryText().padding(.top, 5)
            ForEach(rows.indices.reversed(), id: \.self) { index in
                let row = rows[index]
                let speed = row.successful ? DashboardFormat.number(row.mbps) : "失败"
                let latency = row.latencyMS > 0 ? "\(row.latencyMS) ms" : "未记录"
                let reason = row.error.isEmpty || row.error == "failed" ? "未取得有效的下载结果" : row.error
                Divider()
                VStack(alignment: .leading, spacing: 4) {
                    HStack(alignment: .firstTextBaseline, spacing: 10) {
                        Text(verbatim: DashboardFormat.stamp.string(from: row.time)).frame(width: 150, alignment: .leading)
                        Text(verbatim: speed).foregroundColor(row.successful ? .primary : Color(nsColor: .systemRed))
                            .frame(maxWidth: .infinity, alignment: .leading)
                        Text(verbatim: latency).frame(width: 64, alignment: .trailing)
                        Text(verbatim: DashboardFormat.bytes(row.bytes)).frame(width: 96, alignment: .trailing)
                        Text(verbatim: "\(row.failures) / \(row.attempts)").frame(width: 66, alignment: .trailing)
                    }.font(.callout.monospacedDigit())
                    ForEach(row.entries ?? []) { entry in
                        ProxyEntryLine(title: "测速接入", entry: entry)
                    }
                    if !row.successful {
                        Text(verbatim: reason).font(.callout).flightSecondaryText().fixedSize(horizontal: false, vertical: true)
                    }
                }
                .textSelection(.enabled).help("\(DashboardFormat.precise.string(from: row.time)) · \(row.bytes) B")
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("\(DashboardFormat.precise.string(from: row.time))，\(row.successful ? speed + " Mbps" : "失败，" + reason)，探测延迟 \(latency)，实际 \(row.bytes) 字节，\(row.attempts) 次尝试，\(row.failures) 次失败" + (row.entries ?? []).map { "，测速接入 " + $0.label }.joined())
            }
        }
    }
}

private struct SelectionGroupsCard: View {
    let groups: [LedgerGroup]
    let decisions: [DecisionRecord]
    @ObservedObject var inspector: ExitInspectorController
    let source: ExitProbeSource
    let refresh: () -> Void
    let onDecision: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Label("策略组状态", systemImage: "arrow.triangle.branch").font(.headline)
            ForEach(groups, id: \.name) { group in
                Divider()
                SelectionGroupRow(group: group, latest: decisions.first { $0.group == group.name },
                                  inspector: inspector, source: source, refresh: refresh, onDecision: onDecision)
            }
        }.dashboardCard()
    }
}

enum ExitObservationPresentation {
    static func active(_ observation: ExitObservation?, for group: LedgerGroup) -> ExitObservation? {
        guard let observation, observation.group == group.name,
              observation.chainName == group.chain else { return nil }
        // A just-completed probe may be newer than the dashboard snapshot, so
        // show its actual node promptly. Once history catches up, do not keep
        // showing that IP if the selected node has since changed.
        if group.node.isEmpty || observation.node == group.node { return observation }
        guard let lastSeen = group.lastSeen else { return observation }
        return observation.at > lastSeen ? observation : nil
    }

    static func detail(active observation: ExitObservation?, stored: ExitObservation?,
                       for group: LedgerGroup) -> ExitObservation? {
        newest(active(observation, for: group), stored)
    }

    static func compact(active observation: ExitObservation?, stored: ExitObservation?,
                        for group: LedgerGroup) -> ExitObservation? {
        let currentActive = active(observation, for: group).flatMap { $0.node == group.node ? $0 : nil }
        let currentStored = stored.flatMap { $0.node == group.node ? $0 : nil }
        return newest(currentActive, currentStored)
    }

    static func nodeLabel(chain: String) -> String {
        chain.isEmpty ? "实测节点" : "观测时前置"
    }

    static func googleCountryLabel(_ observation: ExitObservation) -> String {
        googleLabel(observation.google)
    }

    static func googleLabel(_ google: GoogleRegionObservation?) -> String {
        guard let google else { return "尚未查询" }
        if let country = google.observedCountry { return country }
        let detail: String
        switch google.reason {
        case "timeout": detail = "请求超时"
        case "route": detail = "无法核实探测路径"
        case "rate_limited": detail = "Google 限流"
        case "http": detail = "网页请求失败"
        case "format": detail = "无法读取条款地区"
        case "network": detail = "网络请求失败"
        case "budget": detail = "测速额度不足"
        default: return "无法确认"
        }
        return "无法确认 · " + detail
    }

    static func countriesDisagree(_ observation: ExitObservation) -> Bool {
        guard let cloudflare = observation.country, !cloudflare.isEmpty,
              let google = observation.google?.observedCountry else { return false }
        return cloudflare != google
    }

    private static func newest(_ first: ExitObservation?, _ second: ExitObservation?) -> ExitObservation? {
        guard let first else { return second }
        guard let second else { return first }
        // The stored record can reflect IP changes between refreshes that the view never saw.
        return first.at > second.at ? first : second
    }
}

private struct SelectionGroupRow: View {
    let group: LedgerGroup
    let latest: DecisionRecord?
    @ObservedObject var inspector: ExitInspectorController
    let source: ExitProbeSource
    let refresh: () -> Void
    let onDecision: (String) -> Void
    @ViewState private var expanded = false

    private var request: ExitProbeRequest {
        ExitProbeRequest(source: source, group: group.name, chain: group.chain, node: nil, includeGoogleCountry: true)
    }

    private var activeObservation: ExitObservation? { inspector.observation(for: request) }

    private var storedObservation: ExitObservation? {
        guard let observation = group.egress, observation.group == group.name,
              observation.chainName == group.chain, observation.node == group.node else { return nil }
        return observation
    }

    private var observation: ExitObservation? {
        ExitObservationPresentation.detail(active: activeObservation, stored: storedObservation, for: group)
    }

    private var compactObservation: ExitObservation? {
        ExitObservationPresentation.compact(active: activeObservation, stored: storedObservation, for: group)
    }

    private var longestObservation: ExitObservation? {
        guard let observation = group.longestEgress, observation.group == group.name,
              observation.chainName == group.chain, observation.node == group.longestNode else { return nil }
        return observation
    }

    private var span: String {
        guard let seconds = DashboardFormat.span(since: group.since, lastSeen: group.lastSeen) else { return "尚无观测" }
        if seconds == 0 && !group.guardSelected { return "首次观测" }
        return "已观测 " + DashboardFormat.duration(seconds)
    }

    @ViewBuilder private func countryStatus(_ title: String, expected: String, result: GoogleRegionObservation?) -> some View {
        let code = result?.observedCountry
        let status = code ?? (result == nil ? "待测" : "未确认")
        Text(verbatim: title + " " + status)
            .font(.caption.weight(.medium))
            .foregroundColor(code == nil ? .secondary : code == expected ? DashboardStyle.accent : Color(nsColor: .systemOrange))
            .help("Google 条款地区 · 预期 \(expected) · \(ExitObservationPresentation.googleLabel(result))")
    }

    @ViewBuilder private func countryDetail(_ title: String, result: GoogleRegionObservation?) -> some View {
        if let result {
            Text(verbatim: "\(title)  \(ExitObservationPresentation.googleLabel(result))  ·  \(DashboardFormat.stamp.string(from: result.at))")
                .font(.caption.monospacedDigit())
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            DashboardDisclosureButton(isExpanded: $expanded) {
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 8) {
                        Text(verbatim: group.name).font(.callout.weight(.semibold))
                        if group.effectiveRole == .managed {
                            TimelineView(.periodic(from: .now, by: 30)) { clock in
                                selectionState(at: clock.date)
                            }
                        }
                    }
                    Text(verbatim: groupSubtitle)
                        .font(.caption).flightSecondaryText()
                    if let expected = group.expectedCountry {
                        HStack(spacing: 10) {
                            countryStatus(group.chain.isEmpty ? "Google" : "Google 前置", expected: expected, result: group.memberGoogle)
                            if !group.chain.isEmpty {
                                countryStatus("出口", expected: expected, result: group.finalGoogle)
                            }
                        }
                    }
                }
                Spacer(minLength: 8)
                VStack(alignment: .trailing, spacing: 3) {
                    Text(verbatim: group.node.isEmpty ? "未记录节点" : group.node).font(.callout.weight(.medium))
                    Text(verbatim: span).font(.caption.monospacedDigit()).flightSecondaryText()
                    if let observation = compactObservation {
                        Text(verbatim: "出口 " + observation.ip).font(.caption.monospacedDigit())
                            .foregroundColor(DashboardStyle.accent).textSelection(.enabled)
                    }
                }
            }
            .accessibilityIdentifier("selection-group:" + group.name)
            .lineLimit(1).truncationMode(.middle).padding(.vertical, 2)
            if expanded {
                VStack(alignment: .leading, spacing: 5) {
                    if group.effectiveRole == .managed {
                        selectorControls
                        if let anchor = group.ipAffinity {
                            let source = anchor == group.name ? "本组当前节点" : anchor
                            let age = group.ipAffinityMaxAgeSeconds.map { " · 有效期 " + DashboardFormat.duration($0) } ?? ""
                            Label("出口亲和 · 同档优先匹配 \(source) 的公网 IP\(age)", systemImage: "link")
                                .font(.caption).fixedSize(horizontal: false, vertical: true)
                        }
                    }
                    if let start = group.since, let end = group.lastSeen {
                        Text(verbatim: "观测时段  " + DashboardFormat.stamp.string(from: start) + " – " + DashboardFormat.stamp.string(from: end))
                        if group.guardSelected { Text("起于守护进程确认切换") }
                    } else { Text("尚未记录选用时段") }
                    if !group.longestNode.isEmpty {
                        Text(verbatim: "最长观测  " + group.longestNode + " · " + DashboardFormat.duration(group.longestSeconds))
                    }
                    if let expected = group.expectedCountry {
                        Text(verbatim: "Google 巡检 · 预期 " + expected)
                            .font(.caption.weight(.semibold)).padding(.top, 4)
                        countryDetail(group.chain.isEmpty ? "直出" : "前置", result: group.memberGoogle)
                        if !group.chain.isEmpty {
                            countryDetail("最终出口", result: group.finalGoogle)
                        }
                    }
                    if let observation {
                        ExitObservationDetail(observation: observation, chain: group.chain, title: "最近实测出口")
                    } else {
                        Text(group.canProbeExit ? "尚未实测公网出口" : "历史观测不能主动查询出口")
                    }
                    if let longestObservation, longestObservation != observation {
                        ExitObservationDetail(observation: longestObservation, chain: group.chain, title: "最长节点曾观测出口")
                    }
                    HStack(spacing: 9) {
                        Button {
                            inspector.observe(request, completion: refresh)
                        } label: {
                            Label("查询当前出口", systemImage: "network")
                        }
                        .accessibilityIdentifier("egress-current:" + group.name)
                        .disabled(!group.canProbeExit || inspector.loadingRequest != nil)
                        if inspector.loadingRequest == request {
                            ProgressView().controlSize(.small).accessibilityLabel("正在查询当前出口")
                        }
                    }
                    if let error = inspector.error(for: request) {
                        Label(error, systemImage: "exclamationmark.triangle")
                            .foregroundColor(Color(nsColor: .systemOrange)).fixedSize(horizontal: false, vertical: true)
                    }
                    if let latest {
                        Button("查看最近一次决策") { onDecision(latest.id) }.buttonStyle(.link)
                    }
                }
                .font(.callout).flightSecondaryText().textSelection(.enabled).padding(.bottom, 5)
            }
        }
    }

    @ViewBuilder private func selectionState(at date: Date) -> some View {
        HStack(spacing: 6) {
            if group.control?.mode == "pause" {
                Label("已暂停", systemImage: "pause.circle").foregroundColor(.orange)
            } else if let c = group.control, c.isPinned(group.node, at: date), let until = c.until {
                Label("固定至 " + DashboardFormat.shortStamp.string(from: until), systemImage: "pin.fill")
                    .foregroundColor(DashboardStyle.accent)
            } else if group.control?.manualNode == group.node, !group.node.isEmpty {
                Label("手选", systemImage: "hand.point.up.left").foregroundColor(DashboardStyle.accent)
            }
            if group.probeOnly == true {
                Text("仅探测").foregroundColor(.orange)
            }
        }
        .font(.caption.weight(.medium))
    }

    private var selectorControls: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 10) {
                Menu {
                    Section("固定当前节点") {
                        Button("固定 15 分钟") { setControl("pin", "15m") }
                        Button("固定 1 小时") { setControl("pin", "1h") }
                        Button("固定 4 小时") { setControl("pin", "4h") }
                        Button("固定 1 小时，允许断网恢复") { setControl("pin", "1h", true) }
                    }.disabled(group.node.isEmpty)
                    Divider()
                    Button("暂停自动选线，继续监测") { setControl("pause") }
                        .disabled(group.control?.mode == "pause")
                    Button("恢复自动选线") { setControl("resume") }
                        .disabled(group.control?.mode == nil)
                } label: {
                    Label("自动选线", systemImage: "slider.horizontal.3")
                }
                .fixedSize().disabled(inspector.controlling != nil)
                .accessibilityIdentifier("selector-control:" + group.name)
                if inspector.controlling == group.name { ProgressView().controlSize(.small) }
                if let bandwidth = group.manualBandwidthPct, let delay = group.manualLatencyPct {
                    Text("保留手选    带宽 ≥ \(DashboardFormat.number(bandwidth))%    延迟 ≤ \(DashboardFormat.number(delay))%")
                        .font(.caption).monospacedDigit().help("与同一个合格替代节点比较。健康检查和地区校验继续生效。")
                }
            }
            if group.control?.mode == "pause" {
                Text("保持监测，暂停所有自动切换，直到手动恢复。").font(.caption)
            } else if let c = group.control, c.isPinned(group.node, at: Date()) {
                Text(c.allowHardFailure == true ? "固定期间仅连续心跳失败可触发恢复。" : "固定期间不会因断网或地区异常自动切换。")
                    .font(.caption)
            }
            if let re = group.excludeRegex {
                Text(verbatim: "仅探测，不自动选用    " + re).font(.caption.monospaced()).textSelection(.enabled)
            }
            if let problem = inspector.controlError, problem.group == group.name {
                Label(problem.message, systemImage: "exclamationmark.triangle").foregroundColor(.orange)
            }
        }
        .padding(.vertical, 5)
    }

    private func setControl(_ mode: String, _ duration: String? = nil, _ allowRecovery: Bool = false) {
        inspector.setControl(group, source: source, mode: mode, duration: duration, allowRecovery: allowRecovery,
                             completion: refresh)
    }

    private var groupSubtitle: String {
        switch group.effectiveRole {
        case .managed:
            return group.managedRouteLabel
        case .follower:
            return group.chain.isEmpty ? "随动策略组" : "随动策略组 · " + group.chain
        case .observed:
            return "历史观测"
        }
    }
}

private struct ExitObservationDetail: View {
    let observation: ExitObservation
    let chain: String
    let title: String

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack(spacing: 8) {
                Text(title).fontWeight(.medium)
                Text(chain.isEmpty ? "节点直出" : "链式最终出口")
                    .font(.caption).padding(.horizontal, 6).padding(.vertical, 2)
                    .background(Capsule().fill(DashboardStyle.accent.opacity(0.13)))
            }
            HStack(spacing: 8) {
                Text(verbatim: observation.ip).font(.system(.callout, design: .monospaced)).foregroundColor(.primary)
                    .textSelection(.enabled)
                Button {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(observation.ip, forType: .string)
                } label: {
                    Image(systemName: "doc.on.doc").accessibilityLabel("复制公网 IP")
                }.buttonStyle(.borderless).help("复制公网 IP")
            }
            Text(verbatim: ExitObservationPresentation.nodeLabel(chain: chain) + "  " + observation.node)
            if let entry = observation.entry {
                ProxyEntryLine(title: "探测接入", entry: entry)
            }
            HStack(spacing: 12) {
                if let country = observation.country, !country.isEmpty { Text(verbatim: "Trace 地区 " + country) }
                if let colo = observation.colo, !colo.isEmpty { Text(verbatim: "Trace 机房 " + colo) }
                if let warp = observation.warp, !warp.isEmpty { Text(verbatim: "WARP " + warp) }
            }
            Text(verbatim: "Trace 观测于 " + DashboardFormat.precise.string(from: observation.at))
                .help("公网 IP 与接入机房来自所配置的 Trace 服务，默认为 Cloudflare。")
            HStack(spacing: 8) {
                Text(verbatim: "Google 条款地区 " + ExitObservationPresentation.googleCountryLabel(observation))
                if ExitObservationPresentation.countriesDisagree(observation) {
                    Text("与 Trace 不一致").foregroundColor(Color(nsColor: .systemOrange))
                }
            }
            if let google = observation.google {
                Text(verbatim: "Google 观测于 " + DashboardFormat.precise.string(from: google.at))
            }
        }
        .font(.caption).flightSecondaryText().padding(.vertical, 3)
        .accessibilityElement(children: .combine)
    }
}

enum ExitProbeIssuePresentation {
    static func canProbe(issue: String?) -> Bool {
        issue?.isEmpty != false
    }

    static func message(issue: String?, chain: String) -> String? {
        guard let issue, !issue.isEmpty else { return nil }
        switch issue {
        case "fixed-listener-required":
            let displayChain = chain.isEmpty ? "当前链路" : chain
            return "要查询这条链，请在 Mihomo 的 listeners 中添加本机 mixed 监听，并将 proxy 设为『\(displayChain)』。"
        case "route-unavailable":
            return "这条链的当前路径不可用，请检查策略组当前选项后刷新。"
        default:
            return "这条线路当前不能查询公网出口，请检查 Mihomo 线路配置后刷新。"
        }
    }
}

private struct ExitInspectorCard: View {
    @ObservedObject var controller: ExitInspectorController
    let source: ExitProbeSource
    let refresh: () -> Void
    @ViewState private var expanded = false
    @ViewState private var selectedGroup = ""
    @ViewState private var selectedNode = ""

    private var groups: [ExitProbeGroup] { controller.inventory?.groups ?? [] }
    private var group: ExitProbeGroup? { groups.first { $0.name == selectedGroup } ?? groups.first }
    private var queryNode: String? {
        guard let group, group.chain.isEmpty, !selectedNode.isEmpty else { return nil }
        return selectedNode
    }
    private var request: ExitProbeRequest? {
        group.map {
            ExitProbeRequest(source: source, group: $0.name, chain: $0.chain, node: queryNode,
                             includeGoogleCountry: queryNode == nil)
        }
    }
    private var issueMessage: String? {
        group.flatMap { ExitProbeIssuePresentation.message(issue: $0.issue, chain: $0.chain) }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            DashboardDisclosureButton(isExpanded: $expanded) {
                Label("出口检查", systemImage: "network").font(.headline)
                Spacer(minLength: 8)
                Text("按需查询").font(.callout).flightSecondaryText()
            }
            .accessibilityIdentifier("egress-inspector")
            if expanded {
                Text("查询公网出口。查询当前出口时一并读取 Google 条款地区。")
                    .font(.callout).flightSecondaryText().fixedSize(horizontal: false, vertical: true)
                if controller.inventoryLoading {
                    HStack(spacing: 8) { ProgressView().controlSize(.small); Text("正在读取可查询线路…") }
                        .font(.callout).flightSecondaryText()
                } else if let error = controller.inventoryError {
                    Label(error, systemImage: "exclamationmark.triangle").font(.callout)
                        .foregroundColor(Color(nsColor: .systemOrange)).fixedSize(horizontal: false, vertical: true)
                    Button("重新读取") { controller.loadInventory(source, force: true) }
                } else if let group {
                    HStack(alignment: .bottom, spacing: 12) {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("策略组").font(.caption).flightSecondaryText()
                            Picker("策略组", selection: Binding(get: { group.name }, set: { chooseGroup($0) })) {
                                ForEach(groups) { Text(verbatim: $0.name).tag($0.name) }
                            }.labelsHidden().frame(minWidth: 220)
                        }
                        if group.chain.isEmpty && !group.nodes.isEmpty {
                            VStack(alignment: .leading, spacing: 4) {
                                Text("节点").font(.caption).flightSecondaryText()
                                Picker("节点", selection: Binding(get: { queryNode ?? "" }, set: { selectedNode = $0 })) {
                                    Text(verbatim: group.node.isEmpty ? "当前节点" : "当前节点 · " + group.node).tag("")
                                    ForEach(group.nodes, id: \.self) { Text(verbatim: $0).tag($0) }
                                }.labelsHidden().frame(minWidth: 260)
                            }
                        } else {
                            VStack(alignment: .leading, spacing: 4) {
                                Text("当前前置").font(.caption).flightSecondaryText()
                                Text(verbatim: group.node.isEmpty ? "未读取" : group.node).lineLimit(1).truncationMode(.middle)
                                    .frame(minWidth: 220, alignment: .leading)
                            }
                        }
                        Button {
                            if let request { controller.observe(request, completion: refresh) }
                        } label: { Label(queryNode == nil ? "查询当前出口" : "查询节点出口", systemImage: "arrow.clockwise") }
                        .accessibilityIdentifier("egress-inspector-query")
                        .disabled(request == nil || !ExitProbeIssuePresentation.canProbe(issue: group.issue)
                                  || controller.loadingRequest != nil)
                        if controller.loadingRequest == request { ProgressView().controlSize(.small) }
                    }
                    if let issueMessage {
                        Label(issueMessage, systemImage: "exclamationmark.triangle")
                            .font(.callout).foregroundColor(Color(nsColor: .systemOrange))
                            .fixedSize(horizontal: false, vertical: true)
                    } else if let request, let observation = controller.observation(for: request) {
                        ExitObservationDetail(observation: observation, chain: group.chain, title: "本次查询")
                    } else if let request, let error = controller.error(for: request) {
                        Label(error, systemImage: "exclamationmark.triangle").font(.callout)
                            .foregroundColor(Color(nsColor: .systemOrange)).fixedSize(horizontal: false, vertical: true)
                    }
                } else {
                    Text("当前内核没有可独立查询的物理节点。").font(.callout).flightSecondaryText()
                }
            }
        }
        .dashboardCard()
        .onChange(of: expanded) { if $0 { controller.loadInventory(source) } }
        .onChange(of: controller.inventory) { inventory in
            guard let first = inventory?.groups.first else { selectedGroup = ""; selectedNode = ""; return }
            chooseGroup(first.name)
        }
    }

    private func chooseGroup(_ name: String) {
        selectedGroup = name
        selectedNode = ""
    }
}

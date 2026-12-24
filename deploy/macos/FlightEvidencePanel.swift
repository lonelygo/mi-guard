import SwiftUI

enum FlightEvidenceAttribution {
    static func options(in context: FlightEvidenceContext) -> [String] {
        Array(Set(context.managedRoutes.map(\.group)))
            .sorted { $0.localizedStandardCompare($1) == .orderedAscending }
    }

    static func exactGroups(for route: FlightRoute, horizon: FlightHorizon,
                            context: FlightEvidenceContext) -> [String] {
        guard horizon == .live else { return [] }
        let hops = Set(route.hops)
        return Array(Set(context.managedRoutes.compactMap { managed in
            hops.contains(managed.group) || managed.chain.map(hops.contains) == true ? managed.group : nil
        }))
            .sorted { $0.localizedStandardCompare($1) == .orderedAscending }
    }

    static func prompt(horizon: FlightHorizon, exactGroupCount: Int) -> String {
        guard horizon == .live else {
            return "历史航线保存了线路名称。选择要对照的纳管组可查看换线记录。"
        }
        if exactGroupCount > 1 {
            return "这条线路经过多个纳管组。请选择要查看的组。"
        }
        return "当前实时路径没有经过已配置的纳管组。可另选一组查看测速参考。"
    }

    static func isExactCurrentPath(_ route: FlightRoute, horizon: FlightHorizon,
                                   group: String, managed: FlightEvidenceContext.ManagedRoute) -> Bool {
        horizon == .live && (route.hops.contains(group) || managed.chain.map(route.hops.contains) == true)
            && managed.current?.node.map(route.hops.contains) == true
            && managed.current?.provider != nil
            && managed.current?.verified == true
    }
}

enum FlightDecisionPresentation {
    static func visible(_ items: [FlightEvidenceContext.Decision], expanded: Bool) -> [FlightEvidenceContext.Decision] {
        expanded ? items : Array(items.prefix(3))
    }
}

struct FlightPinnedEvidence: View {
    let route: FlightRoute
    let detail: FlightFocusDetail?
    let interval: Double?
    let source: FlightEvidenceSource
    let horizon: FlightHorizon
    let fullActivity: FlightActivity?
    let evidenceRefreshRevision: Int
    let requestAction: ((String) -> Void)?

    @SwiftUI.StateObject private var controller = FlightEvidenceController()
    @SwiftUI.State private var selectedGroup: String?
    @SwiftUI.State private var decisionsExpanded = false
    @SwiftUI.State private var selectedActionGroup: String?
    @SwiftUI.State private var matchRefresh = 0

    private var baseRequest: FlightEvidenceRequest {
        FlightEvidenceRequest(source: source, horizon: horizon, group: nil)
    }

    private var baseContext: FlightEvidenceContext? { controller.context(for: baseRequest) }

    private var automaticGroups: [String] {
        baseContext.map { FlightEvidenceAttribution.exactGroups(for: route, horizon: horizon, context: $0) } ?? []
    }

    private var group: String? {
        selectedGroup ?? (automaticGroups.count == 1 ? automaticGroups[0] : nil)
    }

    private var scopedRequest: FlightEvidenceRequest? {
        guard horizon != .live else { return nil }
        return group.map { FlightEvidenceRequest(source: source, horizon: horizon, group: $0) }
    }

    private var scopedContext: FlightEvidenceContext? {
        scopedRequest.flatMap(controller.context(for:))
    }

    private var selectablePolicies: [String] {
        let values = baseContext?.routing.destinations.map(\.id).filter { !$0.isEmpty } ?? []
        return Array(Set(values)).sorted { $0.localizedStandardCompare($1) == .orderedAscending }
    }

    private var actionCandidates: [String] {
        baseContext.map { FlightActionAttribution.candidates(route: route, context: $0) } ?? []
    }

    private var actionGroup: String? {
        if let selectedActionGroup, actionCandidates.contains(selectedActionGroup) { return selectedActionGroup }
        return actionCandidates.count == 1 ? actionCandidates[0] : nil
    }

    private var actionsAvailable: Bool {
        FlightActionAvailability.isAvailable(horizon: horizon, interval: interval, fullActivity: fullActivity)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 9) {
            if horizon == .live {
                targets
            } else {
                FlightMatchPanel(source: source, horizon: horizon, route: route, refresh: matchRefresh)
                    .id(FlightEvidenceRequest(source: source, horizon: horizon, group: nil, matchKey: route.matchKey))
            }
            Divider()
            evidence
        }
        .onAppear { requestEvidence() }
        .onDisappear { controller.cancel() }
        .onChange(of: controller.revision) { _ in requestEvidence() }
        .onChange(of: selectedGroup) { _ in requestEvidence() }
        .onChange(of: route.id) { _ in resetRequest() }
        .onChange(of: horizon) { _ in resetRequest() }
        .onChange(of: source) { _ in resetRequest() }
        .onChange(of: evidenceRefreshRevision) { _ in refreshEvidence() }
        .onChange(of: actionsAvailable) { available in
            if !available {
                selectedActionGroup = nil
            }
        }
    }

    @ViewBuilder private var targets: some View {
        if let hosts = detail?.hosts, !hosts.isEmpty, let interval {
            HStack {
                Text("活跃目标")
                Spacer()
                Text("合计速率")
            }
            .font(.caption2.weight(.medium)).flightSecondaryText()
            ForEach(hosts.prefix(3)) { host in
                if selectablePolicies.isEmpty {
                    targetRow(host, interval: interval)
                } else {
                    DisclosureGroup {
                        FlightRuleEditor(host: host.id, policies: selectablePolicies)
                    } label: {
                        targetRow(host, interval: interval)
                    }
                    .accessibilityLabel("\(host.id) 分流规则")
                }
            }
        }
    }

    private func targetRow(_ host: FlightHostTraffic, interval: Double) -> some View {
        HStack(alignment: .top, spacing: 8) {
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: host.id).font(.callout).lineLimit(1).truncationMode(.middle)
                let network = host.busiest.network ?? ""
                Text(verbatim: host.count == 1 ? network : "\(host.count) 条 · 最快 \(network) \(FlightMapFormat.rate(host.busiest.recent.total, seconds: interval))")
                    .font(.caption2).flightSecondaryText()
            }
            Spacer(minLength: 4)
            Text(FlightMapFormat.rate(host.recent.total, seconds: interval))
                .font(.caption.monospacedDigit()).lineLimit(1)
        }
    }

    @ViewBuilder private var evidence: some View {
        HStack {
            Text("固定证据").font(.caption.weight(.semibold))
            Spacer()
            Button(action: refreshEvidence) { Image(systemName: "arrow.clockwise") }
                .buttonStyle(.borderless).help("重新读取固定线路证据")
                .accessibilityLabel("刷新固定线路证据")
        }
        if baseContext == nil {
            evidenceStatus("正在读取固定线路证据…", progress: controller.loadingRequest != nil)
        } else if let baseContext {
            let options = FlightEvidenceAttribution.options(in: baseContext)
            if let source = baseContext.routing.source {
                evidenceHeader("路由来源", value: FlightEvidenceFormat.routingSource(source))
            }
            groupSelection(options: options)
            if let group {
                trafficFacts(group: group)
                routeEvidence(group: group, base: baseContext)
                if horizon == .live {
                    Text("切换到今天、本周或本月，可查看该组保留的决策记录。")
                        .font(.caption2).flightSecondaryText()
                } else {
                    decisionEvidence(group: group)
                }
            } else if options.isEmpty {
                Text("当前配置没有可用于归属的纳管组。")
                    .font(.caption).flightSecondaryText()
            } else {
                Text(attributionPrompt)
                    .font(.caption).flightSecondaryText().fixedSize(horizontal: false, vertical: true)
            }
            missingEvidence(relevantMissing(baseContext, group: group))
            if actionsAvailable, requestAction != nil { actionControls }
        }
        if let error = controller.error {
            Label(error, systemImage: "exclamationmark.triangle")
                .font(.caption).foregroundColor(.orange).fixedSize(horizontal: false, vertical: true)
        }
    }

    @ViewBuilder private var actionControls: some View {
        Divider()
        VStack(alignment: .leading, spacing: 7) {
            Text("线路操作").font(.caption.weight(.semibold))
            if actionCandidates.count > 1 {
                Picker("操作目标", selection: Binding(get: { selectedActionGroup ?? "" },
                                                     set: { selectedActionGroup = $0.isEmpty ? nil : $0 })) {
                    Text("请选择当前路径中的组…").tag("")
                    ForEach(actionCandidates, id: \.self) { Text(verbatim: $0).tag($0) }
                }
                .labelsHidden().accessibilityLabel("选择线路操作目标")
            } else if let only = actionCandidates.first {
                evidenceHeader("操作目标", value: only)
            }
            if actionCandidates.isEmpty {
                Text("当前 fresh 实时路径没有可由帮助程序验证的操作组。")
                    .font(.caption).flightSecondaryText()
            } else {
                Button("打开测速与切换计划…") {
                    if let actionGroup { requestAction?(actionGroup) }
                }
                    .disabled(actionGroup == nil)
            }
            Text("这里只先展示预算与目标预览；选择节点后仍需再次确认，绝不自动应用。")
                .font(.caption2).flightSecondaryText()
        }
    }

    @ViewBuilder private func groupSelection(options: [String]) -> some View {
        if let automatic = automaticGroups.first, automaticGroups.count == 1, selectedGroup == nil {
            evidenceHeader("纳管组", value: automatic)
        } else if !options.isEmpty {
            Picker("纳管组", selection: Binding(get: { selectedGroup ?? "" }, set: { selectedGroup = $0.isEmpty ? nil : $0 })) {
                Text("请选择…").tag("")
                ForEach(options, id: \.self) { Text(verbatim: $0).tag($0) }
            }
            .labelsHidden().frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityLabel("选择纳管组")
        }
    }

    @ViewBuilder private func trafficFacts(group: String) -> some View {
        if horizon == .live, let interval, interval > 0, let fullActivity {
            let managed = baseContext?.managedRoutes.first { $0.group == group }
            let front = fullActivity.links.first { $0.name == group && ($0.active > 0 || $0.recent.total > 0) }
            let chain = managed?.chain.flatMap { alias in
                fullActivity.links.first { $0.name == alias && ($0.active > 0 || $0.recent.total > 0) }
            }
            let whole = front ?? chain
            let wholeTitle = front != nil ? "前置组总下载" : "链路总下载"
            let matched = fullActivity.connections.filter {
                $0.routeID == route.id && $0.isBusinessMatch
            }
            let matchDown = matched.reduce(Int64(0)) { FlightMapData.addBytes($0, $1.recent.down) }
            VStack(alignment: .leading, spacing: 3) {
                if automaticGroups.contains(group), let whole {
                    evidenceHeader(wholeTitle, value: FlightMapFormat.rate(whole.recent.down, seconds: interval))
                    evidenceHeader("本线路兜底下载",
                                   value: matched.isEmpty ? "无样本" : FlightMapFormat.rate(matchDown, seconds: interval))
                } else if automaticGroups.contains(group) {
                    Text("等待前置组的流量样本。")
                        .font(.caption2).flightSecondaryText()
                } else {
                    Text("以下测速参考来自单独选定的组。")
                        .font(.caption2).flightSecondaryText()
                }
            }
        }
    }

    @ViewBuilder private func routeEvidence(group: String, base: FlightEvidenceContext) -> some View {
        let context = scopedContext ?? base
        if let managed = context.managedRoutes.first(where: { $0.group == group }) {
            VStack(alignment: .leading, spacing: 4) {
                if let generatedAt = context.generatedAt {
                    evidenceHeader("证据更新", value: FlightEvidenceFormat.timestamp(generatedAt))
                }
                if let current = managed.current {
                    let verified = current.verified.map { $0 ? "已验证" : "验证未通过" } ?? "验证状态未知"
                    evidenceHeader("纳管组当前前置", value: current.node ?? "未知")
                    Text([current.provider, current.scope, managed.mode, verified].compactMap { $0 }.joined(separator: " · "))
                        .font(.caption2).flightSecondaryText()
                }
                if let benchmark = managed.benchmark {
                    let exactPath = FlightEvidenceAttribution.isExactCurrentPath(route, horizon: horizon,
                                                                                 group: group, managed: managed)
                    let scope = exactPath ? "同路径" : automaticGroups.contains(group) ? "当前前置" : "所选组当前前置"
                    let method = benchmark.streams.map { $0 == 1 ? "\(scope)单流基准" : "\(scope) \($0) 流参考" }
                        ?? "\(scope)测速参考"
                    evidenceHeader(method, value: benchmark.medianMbps.map { String(format: "%.2f Mbps", $0) } ?? "未知")
                    let details = [benchmark.sampleCount.map { "\($0) 次有效测速" },
                                   benchmark.bandwidthAt.map { "最近带宽样本 \(FlightEvidenceFormat.measurement($0, generatedAt: context.generatedAt))" }]
                        .compactMap { $0 }
                    HStack(alignment: .firstTextBaseline, spacing: 4) {
                        Text(details.joined(separator: " · "))
                            .fixedSize(horizontal: false, vertical: true)
                        Spacer(minLength: 0)
                    }
                    .font(.caption2).flightSecondaryText()
                    .help("测速参数指纹：\(benchmark.profile)")
                    if let delay = benchmark.httpDelayMs {
                        let value = benchmark.measuredAt
                            .map { String(format: "%.0f ms · %@", delay, FlightEvidenceFormat.measurement($0, generatedAt: context.generatedAt)) }
                            ?? String(format: "%.0f ms · 时间未知", delay)
                        evidenceHeader("最新 HTTP 探测", value: value)
                    }
                    if !exactPath {
                        Text("参考值来自该组当前选用的节点。")
                            .font(.caption2).flightSecondaryText()
                    }
                }
            }
        } else {
            Text("该组没有可对应到当前路径的测速或节点证据。")
                .font(.caption).flightSecondaryText()
        }
    }

    @ViewBuilder private func decisionEvidence(group: String) -> some View {
        if let scopedContext {
            let decisions = scopedContext.decisions
            let visibleItems = FlightDecisionPresentation.visible(decisions.items, expanded: decisionsExpanded)
            Divider()
            HStack {
                Text("组决策").font(.caption.weight(.semibold))
                Spacer()
                Text("自动切换 \(decisions.retainedAutomaticSwitchCount) 次")
                    .font(.caption2.monospacedDigit()).flightSecondaryText()
            }
            if decisions.items.isEmpty {
                Text(decisions.retainedCount == 0 ? "所选时段没有保留的该组决策。" : "该组决策明细未知。")
                    .font(.caption).flightSecondaryText()
            } else {
                ForEach(visibleItems) { item in
                    VStack(alignment: .leading, spacing: 2) {
                        HStack {
                            Text(FlightEvidenceFormat.timestamp(item.timestamp)).monospacedDigit()
                            Spacer()
                            Text("\(FlightEvidenceFormat.source(item.source)) · \(FlightEvidenceFormat.action(item.action))")
                        }
                        .font(.caption2).flightSecondaryText()
                        if item.before != nil || item.after != nil {
                            Text("\(item.before ?? "未知") → \(item.after ?? "未知")")
                                .font(.caption.weight(.medium)).lineLimit(2)
                        }
                        let explanation = [item.trigger.map { "触发：\(FlightEvidenceFormat.trigger($0))" },
                                           item.reason.map { "原因：\($0)" }]
                            .compactMap { $0 }.joined(separator: " · ")
                        if !explanation.isEmpty {
                            Text(verbatim: explanation).font(.caption2).flightSecondaryText()
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    }
                }
                if decisions.items.count > 3 {
                    Button(decisionsExpanded ? "收起决策记录" : "显示全部 \(decisions.items.count) 条决策记录") {
                        decisionsExpanded.toggle()
                    }
                    .buttonStyle(.plain).font(.caption.weight(.medium)).foregroundColor(FlightMapStyle.cyan)
                    .accessibilityValue("当前显示 \(visibleItems.count) 条")
                }
            }
            let retained = decisions.retainedCount.map(String.init) ?? "未知"
            Text("保留记录 \(retained) 条 · 已取回 \(decisions.items.count) 条 · 当前显示 \(visibleItems.count) 条"
                 + (decisions.truncated ? " · 已截断" : ""))
                .font(.caption2).flightSecondaryText()
        } else {
            evidenceStatus("正在读取该组的独立历史证据…", progress: controller.loadingRequest == scopedRequest)
        }
    }

    @ViewBuilder private func missingEvidence(_ rows: [FlightEvidenceContext.Missing]) -> some View {
        ForEach(rows.prefix(2)) { row in
            Text(row.message ?? "\(row.scope)：\(row.code)")
                .font(.caption2).flightSecondaryText().fixedSize(horizontal: false, vertical: true)
        }
    }

    private func relevantMissing(_ base: FlightEvidenceContext, group: String?) -> [FlightEvidenceContext.Missing] {
        let rows = base.missing + (scopedContext?.missing ?? [])
        var seen = Set<String>()
        return rows.filter { ($0.group == nil || $0.group == group) && seen.insert($0.id).inserted }
    }

    private var attributionPrompt: String {
        FlightEvidenceAttribution.prompt(horizon: horizon, exactGroupCount: automaticGroups.count)
    }

    private func evidenceHeader(_ title: String, value: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 7) {
            Text(title).flightSecondaryText()
            Spacer(minLength: 4)
            Text(verbatim: value).foregroundColor(.primary).multilineTextAlignment(.trailing)
        }
        .font(.caption)
    }

    private func evidenceStatus(_ title: String, progress: Bool) -> some View {
        HStack(spacing: 7) {
            if progress { ProgressView().controlSize(.small) }
            Text(title).font(.caption).flightSecondaryText()
        }
    }

    private func requestEvidence() {
        guard controller.context(for: baseRequest) != nil else {
            controller.load(baseRequest)
            return
        }
        if let scopedRequest {
            controller.load(scopedRequest)
        } else if controller.loadingRequest?.group != nil {
            controller.cancel(clearError: false)
        }
    }

    private func resetRequest() {
        controller.cancel()
        selectedGroup = nil
        decisionsExpanded = false
        selectedActionGroup = nil
        DispatchQueue.main.async { requestEvidence() }
    }

    private func refreshEvidence() {
        matchRefresh += 1
        decisionsExpanded = false
        controller.invalidate([baseRequest] + [scopedRequest].compactMap { $0 })
        DispatchQueue.main.async { requestEvidence() }
    }
}

private enum FlightEvidenceFormat {
    static func timestamp(_ date: Date) -> String {
        date.formatted(date: .abbreviated, time: .shortened)
    }

    static func measurement(_ date: Date, generatedAt: Date?) -> String {
        let reference = generatedAt ?? Date()
        let relative = RelativeDateTimeFormatter().localizedString(for: date, relativeTo: reference)
        return "\(timestamp(date))（\(relative)）"
    }



    static func source(_ value: String) -> String {
        switch value {
        case "daemon": return "守护进程 (daemon)"
        case "manual": return "手动 (manual)"
        case "bench": return "测速命令 (bench)"
        default: return value
        }
    }

    static func action(_ value: String) -> String {
        switch value {
        case "switched": return "已切换"
        case "kept": return "保持"
        case "skipped": return "跳过"
        case "failed": return "失败"
        default: return value
        }
    }

    static func trigger(_ value: String) -> String {
        switch value {
        case "manualBench": return "手动测速 (manualBench)"
        case "manualSelect": return "手动指定节点"
        case "hardFailure": return "链路故障恢复 (hardFailure)"
        case "countryRecovery": return "Google 地区异常恢复 (countryRecovery)"
        case "slowConfirmation": return "持续降速确认 (slowConfirmation)"
        case "manualTolerance": return "手选超出容差 (manualTolerance)"
        case "probeOnlyRecovery": return "原节点仅探测"
        case "scheduledSweep": return "定时完整扫描 (scheduledSweep)"
        case "activeCheck": return "活跃检查 (activeCheck)"
        case "daemon": return "守护进程 (daemon)"
        default: return value
        }
    }

    static func routingSource(_ value: String) -> String {
        switch value {
        case "controller": return "Mihomo controller"
        case "file": return "配置文件"
        default: return value
        }
    }
}

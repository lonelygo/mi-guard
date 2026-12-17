import SwiftUI

struct FlightActionPresentation: Identifiable, Hashable {
    let source: FlightEvidenceSource
    let group: String
    let routeID: String

    var id: String { [source.readerURL.path, source.configURL?.path ?? "default", group, routeID].joined(separator: "|") }

    func canStart(currentSource: FlightEvidenceSource?, horizon: FlightHorizon,
                  sampleFresh: Bool, liveRouteIDs: Set<String>) -> Bool {
        source == currentSource && horizon == .live && sampleFresh && liveRouteIDs.contains(routeID)
    }
}

enum FlightActionAttribution {
    static func candidates(route: FlightRoute, context: FlightEvidenceContext) -> [String] {
        let routingGroups = Set(context.routing.destinations
            .filter { $0.kind == "group" && $0.id != "DIRECT" }
            .map(\.id))
        let chainAliases = Dictionary(grouping: context.managedRoutes.compactMap { managed in
            managed.chain.map { ($0, managed.group) }
        }, by: \.0)
        var seen = Set<String>()
        var result: [String] = []
        for hop in route.hops {
            if routingGroups.contains(hop), seen.insert(hop).inserted { result.append(hop) }
            for alias in chainAliases[hop] ?? [] where seen.insert(alias.1).inserted { result.append(alias.1) }
        }
        return result
    }
}

enum FlightActionAvailability {
    static func isAvailable(horizon: FlightHorizon, interval: Double?, fullActivity: FlightActivity?) -> Bool {
        horizon == .live && (interval ?? 0) > 0 && fullActivity != nil
    }
}

enum FlightActionBudget {
    static func shortfall(cost: Int64, remaining: Int64?) -> Int64? {
        guard let remaining else { return nil }
        let safeCost = max(0, cost), safeRemaining = max(0, remaining)
        guard safeCost > safeRemaining else { return 0 }
        let (difference, overflow) = safeCost.subtractingReportingOverflow(safeRemaining)
        return overflow ? Int64.max : difference
    }

    static func permits(cost: Int64, remaining: Int64?) -> Bool {
        shortfall(cost: cost, remaining: remaining) == 0
    }
}

struct FlightActionSelectionState: Equatable {
    private(set) var selectedNode = ""
    private(set) var lockedNode: String?

    mutating func select(_ node: String) {
        guard node != selectedNode else { return }
        selectedNode = node
        lockedNode = nil
    }

    mutating func reset(to node: String) {
        selectedNode = node
        lockedNode = nil
    }

    mutating func lock(current: String?) {
        guard !selectedNode.isEmpty, selectedNode != current else { lockedNode = nil; return }
        lockedNode = selectedNode
    }
}

struct FlightActionSheet: View {
    let source: FlightEvidenceSource
    let group: String
    let canStartNewActions: Bool
    let onComplete: () -> Void

    @SwiftUI.StateObject private var controller = FlightActionController()
    @SwiftUI.State private var selection = FlightActionSelectionState()
    @SwiftUI.State private var testNode = ""
    @SwiftUI.State private var previewInvalidated = false
    @Environment(\.dismiss) private var dismiss
    @Environment(\.flightUsesDracula) private var usesDracula

    init(source: FlightEvidenceSource, group: String, canStartNewActions: Bool = true,
         onComplete: @escaping () -> Void) {
        self.source = source
        self.group = group
        self.canStartNewActions = canStartNewActions
        self.onComplete = onComplete
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            header
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    if let plan = controller.plan {
                        planView(plan)
                        executionControls(plan)
                    } else if let problem = controller.problem {
                        failure(problem)
                    } else if previewInvalidated || !canStartNewActions {
                        Text("实时路径、数据新鲜度或配置已变化。请关闭后从当前路径重新打开操作预览。")
                            .font(.callout).foregroundColor(.orange).fixedSize(horizontal: false, vertical: true)
                    } else {
                        HStack(spacing: 8) {
                            ProgressView().controlSize(.small)
                            Text("正在读取线路操作计划…").flightSecondaryText()
                        }
                    }
                    if let progress = controller.progress { progressView(progress) }
                    if let result = controller.result { resultView(result) }
                    if let problem = controller.problem, controller.plan != nil { failure(problem) }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(18).frame(minWidth: 500, idealWidth: 540, minHeight: 360, idealHeight: 540)
        .background(usesDracula ? FlightAppearancePalette.background : .clear)
        .onAppear {
            if canStartNewActions {
                controller.loadPlan(source: source, group: group)
            } else {
                previewInvalidated = true
            }
        }
        .onDisappear { controller.stop() }
        .onChange(of: controller.plan) { plan in
            selection.reset(to: plan?.selectableNodes.first ?? "")
            if let current = plan?.current, plan?.nodes.contains(current) == true {
                testNode = current
            } else {
                testNode = plan?.nodes.first ?? ""
            }
        }
        .onChange(of: controller.result) { result in
            if result != nil { onComplete() }
        }
        .onChange(of: canStartNewActions) { current in
            if !current { previewInvalidated = true }
        }
        .interactiveDismissDisabled(controller.running != nil)
    }

    private var header: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            VStack(alignment: .leading, spacing: 2) {
                Text("线路操作").font(.title3.weight(.semibold))
                Text(verbatim: group).font(.caption).flightSecondaryText()
            }
            Spacer()
            Button {
                if controller.running != nil { controller.requestCancellation() } else { dismiss() }
            } label: { Image(systemName: controller.running != nil ? "stop.circle" : "xmark") }
                .buttonStyle(.plain)
                .keyboardShortcut(.cancelAction)
                .accessibilityLabel(controller.running != nil ? "取消线路操作" : "关闭线路操作")
        }
    }

    private func planView(_ plan: FlightActionPlan) -> some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack {
                Label(plan.type, systemImage: "point.3.connected.trianglepath.dotted")
                Spacer()
                Text(plan.current ?? "当前成员未知").fontWeight(.medium)
            }
            .font(.callout)
            if let chain = plan.chain {
                actionFact("链式入口", value: chain)
            }
            actionFact("候选成员", value: plan.nodes.isEmpty ? "无" : "\(plan.nodes.count) 个")
            if let follower = plan.follower {
                actionFact("随动组", value: "\(follower.group) · \(follower.type) · \(follower.current ?? "当前未知")")
            }
            if let notice = plan.measurementNotice, !notice.isEmpty {
                Label(notice, systemImage: "speedometer").font(.caption).foregroundColor(.orange)
            }
            if let notice = plan.selectionNotice, !notice.isEmpty {
                Label(notice, systemImage: "arrow.triangle.swap").font(.caption).foregroundColor(.orange)
            }
            Divider()
            actionFact("轻量探测预算", value: FlightActionFormat.bytes(plan.quickBytes))
            actionFact("完整测速方式", value: "\(plan.benchStreams) 流 · 每流 \(FlightActionFormat.bytes(plan.bytesPerStream))")
            actionFact("全组最大预算", value: FlightActionFormat.bytes(plan.groupBytes))
            actionFact("本期剩余额度", value: plan.remainingBytes.map(FlightActionFormat.bytes) ?? "未配置 / 未知")
            if let country = plan.googleCountry, let reserve = plan.countryReserve {
                actionFact("切换前校验", value: "Google \(country) · 预留 \(FlightActionFormat.bytes(reserve))，按实结算")
            }
            Text("预览会锁定当前组状态；若配置、当前成员或候选集发生变化，执行前会要求刷新。")
                .font(.caption2).flightSecondaryText().fixedSize(horizontal: false, vertical: true)
        }
        .padding(11).background(Color.primary.opacity(0.045), in: RoundedRectangle(cornerRadius: 9))
        .accessibilityElement(children: .contain).accessibilityLabel("线路操作计划")
    }

    @ViewBuilder private func executionControls(_ plan: FlightActionPlan) -> some View {
        if controller.result == nil {
            let actionCurrent = canStartNewActions && !previewInvalidated
            let quickShortfall = FlightActionBudget.shortfall(cost: plan.quickBytes, remaining: plan.remainingBytes) ?? 0
            let benchShortfall = FlightActionBudget.shortfall(cost: plan.groupBytes, remaining: plan.remainingBytes) ?? 0
            let quotaKnown = plan.remainingBytes != nil
            let measurementAvailable = plan.measurementNotice?.isEmpty != false
            let selectionAvailable = plan.selectionNotice?.isEmpty != false
            if !plan.nodes.isEmpty {
                Picker("轻量探测节点", selection: $testNode) {
                    ForEach(plan.nodes, id: \.self) { Text(verbatim: $0).tag($0) }
                }
                .disabled(controller.running != nil || !actionCurrent)
            }
            HStack(spacing: 8) {
                Button("轻量探测") { controller.execute(.quick, node: testNode, source: source) }
                    .disabled(controller.running != nil || !actionCurrent || testNode.isEmpty
                              || !measurementAvailable
                              || !FlightActionBudget.permits(cost: plan.quickBytes, remaining: plan.remainingBytes))
                Button("完整测速") { controller.execute(.bench, source: source) }
                    .disabled(controller.running != nil || !actionCurrent || plan.nodes.isEmpty
                              || !measurementAvailable
                              || !FlightActionBudget.permits(cost: plan.groupBytes, remaining: plan.remainingBytes))
                if controller.running != nil, controller.running != .plan {
                    Button("取消") { controller.requestCancellation() }
                        .disabled(controller.cancelling)
                }
            }
            if !actionCurrent {
                Text("实时路径、数据新鲜度或配置已变化。当前操作会继续显示进度和结果；如需启动新操作，请关闭后从当前路径重新打开。")
                    .font(.caption).foregroundColor(.orange).fixedSize(horizontal: false, vertical: true)
            }
            if !quotaKnown {
                Text("无法读取本期剩余额度，暂时不能测速。")
                    .font(.caption).foregroundColor(.orange).fixedSize(horizontal: false, vertical: true)
            } else if quickShortfall > 0 || benchShortfall > 0 {
                let rows = [quickShortfall > 0 ? "轻量探测还差 \(FlightActionFormat.bytes(quickShortfall))" : nil,
                            benchShortfall > 0 ? "完整测速还差 \(FlightActionFormat.bytes(benchShortfall))" : nil]
                    .compactMap { $0 }
                Text(rows.joined(separator: " · "))
                    .font(.caption).foregroundColor(.orange).fixedSize(horizontal: false, vertical: true)
            }
            if !plan.canAffordSelection {
                Text("无法预留 Google 地区校验额度，暂时不能切换。")
                    .font(.caption).foregroundColor(.orange).fixedSize(horizontal: false, vertical: true)
            }
            if plan.isManualSelector, !plan.selectableNodes.isEmpty, selectionAvailable {
                Divider()
                Picker("目标节点", selection: Binding(get: { selection.selectedNode }, set: { selection.select($0) })) {
                    ForEach(plan.selectableNodes, id: \.self) { Text(verbatim: $0).tag($0) }
                }
                .disabled(controller.running != nil || !actionCurrent)
                if let lockedNode = selection.lockedNode {
                    VStack(alignment: .leading, spacing: 6) {
                        Text("切换预览").font(.caption.weight(.semibold))
                        Text("\(plan.group)：\(plan.current ?? "未知") → \(lockedNode)")
                            .font(.callout.weight(.medium)).textSelection(.enabled)
                        if let follower = plan.follower {
                            Text("完成主组选择后，帮助程序会按计划处理随动组 \(follower.group)，并在结果中逐组报告。")
                                .font(.caption2).flightSecondaryText()
                        }
                        Button("确认切换到 \(lockedNode)") {
                            controller.execute(.select, node: lockedNode, source: source)
                        }
                        .keyboardShortcut(.defaultAction)
                        .disabled(controller.running != nil || !actionCurrent || !plan.canAffordSelection)
                    }
                    .padding(10).background(Color.orange.opacity(0.10), in: RoundedRectangle(cornerRadius: 8))
                } else {
                    Button("预览切换") { selection.lock(current: plan.current) }
                        .disabled(selection.selectedNode.isEmpty || selection.selectedNode == plan.current
                                  || controller.running != nil || !actionCurrent || !plan.canAffordSelection)
                }
            } else if plan.isManualSelector {
                Text(plan.selectionNotice ?? "当前 Selector 没有可直接手动选择的物理成员。")
                    .font(.caption).flightSecondaryText().fixedSize(horizontal: false, vertical: true)
            } else {
                Text("\(plan.group) 是 \(plan.type) 组，不是可手动切换的 select 组；"
                     + (measurementAvailable ? "仍可执行只读测速。" : "当前测速条件也不可用。"))
                    .font(.caption).flightSecondaryText().fixedSize(horizontal: false, vertical: true)
            }
        }
    }

    private func progressView(_ progress: FlightActionProgress) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            ProgressView(value: Double(progress.completed), total: Double(max(1, progress.total)))
            HStack {
                Text(FlightActionFormat.phase(progress.phase, operation: progress.op))
                Spacer()
                Text("\(progress.completed)/\(progress.total)").monospacedDigit()
            }
            .font(.caption).flightSecondaryText()
            if let node = progress.node { Text(verbatim: node).font(.caption2).flightSecondaryText() }
            if controller.cancelling { Text("正在取消并等待帮助程序返回已有结果…").font(.caption).foregroundColor(.orange) }
        }
        .accessibilityElement(children: .combine).accessibilityLabel("线路操作进度")
    }

    private func resultView(_ result: FlightActionResult) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Label(FlightActionFormat.status(result.status), systemImage: FlightActionFormat.statusSymbol(result.status))
                .font(.headline)
            ForEach(result.samples) { sample in
                HStack(alignment: .firstTextBaseline) {
                    Text(verbatim: sample.node).lineLimit(1)
                    Spacer(minLength: 8)
                    Text(FlightActionFormat.sample(sample)).font(.caption.monospacedDigit())
                }
                if let error = sample.error { Text(error.displayMessage).font(.caption2).foregroundColor(.orange) }
            }
            ForEach(result.selections) { selection in
                VStack(alignment: .leading, spacing: 2) {
                    Text("\(selection.group)：\(selection.before ?? "未知") → \(selection.after ?? "未知")")
                        .font(.callout.weight(.medium))
                    Text("\(FlightActionFormat.action(selection.action))\(selection.reason.map { " · \($0)" } ?? "")")
                        .font(.caption).flightSecondaryText()
                }
            }
            if let issue = result.error {
                Label(issue.displayMessage, systemImage: "exclamationmark.triangle")
                    .font(.caption).foregroundColor(.orange)
            }
            HStack {
                if result.status == "stale" || result.error?.retryable == true {
                    Button("刷新计划") { controller.loadPlan(source: source, group: group) }
                        .disabled(!canStartNewActions || previewInvalidated)
                }
                Spacer()
                Button("完成") { dismiss() }.keyboardShortcut(.defaultAction)
            }
        }
        .padding(11).background(Color.primary.opacity(0.045), in: RoundedRectangle(cornerRadius: 9))
        .accessibilityElement(children: .contain).accessibilityLabel("线路操作结果")
    }

    private func failure(_ message: String) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Label(message, systemImage: "exclamationmark.triangle").foregroundColor(.orange)
            Button("重新读取计划") { controller.loadPlan(source: source, group: group) }
                .disabled(!canStartNewActions || previewInvalidated)
        }
        .font(.caption)
    }

    private func actionFact(_ title: String, value: String) -> some View {
        HStack(alignment: .firstTextBaseline) {
            Text(title).flightSecondaryText()
            Spacer(minLength: 8)
            Text(verbatim: value).multilineTextAlignment(.trailing)
        }
        .font(.caption)
    }
}

private enum FlightActionFormat {
    static func status(_ value: String) -> String {
        switch value {
        case "completed": return "操作完成"
        case "partial": return "操作部分完成"
        case "cancelled": return "操作已取消，已保留返回结果"
        case "stale": return "组状态已变化，请刷新预览"
        case "failed": return "操作失败"
        default: return value
        }
    }

    static func statusSymbol(_ value: String) -> String {
        value == "completed" ? "checkmark.circle" : value == "partial" ? "exclamationmark.circle" : "xmark.circle"
    }

    static func action(_ value: String) -> String {
        switch value {
        case "switched": return "已切换"
        case "kept": return "保持"
        case "skipped": return "跳过"
        case "failed": return "失败"
        case "error": return "错误"
        default: return value
        }
    }

    static func phase(_ phase: String?, operation: String) -> String {
        switch phase {
        case "probe": return "正在探测"
        case "download": return "正在测速"
        case "select": return "正在切换主组"
        case "follower": return "正在处理随动组"
        default: return operation == "bench" ? "正在完整测速" : operation == "quick" ? "正在轻量探测" : "正在执行"
        }
    }

    static func sample(_ sample: FlightActionResult.Sample) -> String {
        var values: [String] = []
        if let mbps = sample.mbps { values.append(String(format: "%.2f Mbps", mbps)) }
        if let latency = sample.latencyMS { values.append(String(format: "%.0f ms", latency)) }
        values.append(bytes(sample.bytes))
        return values.joined(separator: " · ")
    }

    static func bytes(_ value: Int64) -> String {
        let bytes = Double(max(0, value))
        if bytes >= 1_073_741_824 { return String(format: "%.2f GiB", bytes / 1_073_741_824) }
        if bytes >= 1_048_576 { return String(format: "%.2f MiB", bytes / 1_048_576) }
        if bytes >= 1_024 { return String(format: "%.2f KiB", bytes / 1_024) }
        return "\(max(0, value)) B"
    }

}

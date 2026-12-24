import SwiftUI

private typealias ScoreState<Value> = SwiftUI.State<Value>

struct ExitScoreView: View {
    @ObservedObject var controller: ExitScoreController
    let source: ExitProbeSource
    @ScoreState private var survey: ExitScoreGroup?
    @ScoreState private var pendingPing: Int?
    @ScoreState private var showHelp = false

    private var group: ExitScoreGroup? {
        guard let groups = controller.board?.groups else { return nil }
        return groups.first { $0.id == controller.groupID } ?? groups.first
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            header
            if let message = controller.errorText {
                Label(message, systemImage: "exclamationmark.triangle").foregroundColor(.orange)
            }
            if let board = controller.board, let group {
                filters(board, group)
                if let warning = board.warnings?.first {
                    Label(warning, systemImage: "exclamationmark.circle").font(.callout).flightSecondaryText()
                }
                if let report = controller.report {
                    Text(verbatim: report).font(.callout).flightSecondaryText()
                }
                if group.path != "final" && board.idleSeconds != nil {
                    connectionStatus(board, group)
                }
                ExitScoreContent(board: board, group: group, controller: controller)
                    .id(group.id)
            } else {
                Spacer()
                if !controller.loading && controller.errorText == nil {
                    Text("暂无纳管组，请在设置中选择包含策略组的配置。")
                        .flightSecondaryText().frame(maxWidth: .infinity)
                }
                Spacer()
            }
        }
        .padding(.horizontal, 22).padding(.top, 18).padding(.bottom, 12)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .onAppear { controller.open(source) }
        .alert(item: $survey) { group in
            if let ping = pendingPing, let board = controller.board {
                let mode = ping == 0 ? "保持静默" : "每 \(ping) 秒发一次 HTTP/2 PING"
                return Alert(title: Text("测试「\(group.name)」的长连接？"),
                             message: Text("每个可隔离探测的节点将连接 \(board.targetCount ?? 1) 个目标，\(mode)，持续 \(board.idleSeconds ?? 75) 秒。每条连接最多预留 128 KiB，按实际用量结算。结果仅供诊断。"),
                             primaryButton: .default(Text("开始测试")) { controller.testStability(group, ping: ping) },
                             secondaryButton: .cancel(Text("取消")))
            }
            return Alert(title: Text("补测「\(group.name)」的出口地区？"),
                  message: Text("将逐个检查可隔离探测的直出节点，分别请求 Trace 和 Google 条款。每次 Google 查询最多预留约 1 MiB，按实际读取量结算。不会切换生产节点，也不会改写 Nikki。"),
                  primaryButton: .default(Text("开始补测")) { controller.survey(group) },
                  secondaryButton: .cancel(Text("取消")))
        }
    }

    private var header: some View {
        HStack(spacing: 10) {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 8) {
                    Text("出口记分板").font(.system(size: 26, weight: .semibold)).accessibilityAddTraits(.isHeader)
                    Button { showHelp.toggle() } label: { Image(systemName: "info.circle") }
                        .buttonStyle(.plain).help("查看统计口径")
                        .popover(isPresented: $showHelp) { helpText }
                }
                if let board = controller.board {
                    Text("\(stamp(board.from)) – \(stamp(board.until))")
                        .font(.callout).monospacedDigit().flightSecondaryText()
                }
            }
            Spacer()
            if controller.loading { ProgressView().controlSize(.small) }
            if controller.surveying {
                Button(controller.testing ? "停止测试" : "停止补测") { controller.cancelSurvey() }
            } else if let group, group.canSurvey {
                Button { pendingPing = nil; survey = group } label: { Label("补测本组", systemImage: "globe") }
                    .disabled(controller.loading || controller.errorText != nil)
                    .help("只检查直出地区，不下载测速文件，不切换节点")
            }
            if !controller.surveying, let group, group.path != "final", let seconds = controller.board?.idleSeconds {
                Menu {
                    Button("静默 \(seconds) 秒") { pendingPing = 0; survey = group }
                    if seconds > 1 {
                        let ping = min(20, max(1, seconds / 3))
                        Button("保活对照 · 每 \(ping) 秒 PING") { pendingPing = ping; survey = group }
                    }
                } label: {
                    Label("长连接测试", systemImage: "waveform.path.ecg")
                }
                .fixedSize().disabled(!group.live || controller.loading || controller.errorText != nil)
                .help("使用隔离测速组，检查整组节点，包括仅探测的成员")
            }
            Button { controller.refresh() } label: { Label("刷新", systemImage: "arrow.clockwise") }
                .disabled(controller.loading).help("重新读取历史和内核组清单，不探测出口")
        }
    }

    private func filters(_ board: ExitScoreBoard, _ group: ExitScoreGroup) -> some View {
        HStack(spacing: 12) {
            Picker("线路", selection: Binding(get: { group.id }, set: { controller.selectGroup($0) })) {
                ForEach(board.groups) { g in Text(verbatim: g.title).tag(g.id) }
            }
            .labelsHidden().frame(maxWidth: 310, alignment: .leading)
            Spacer(minLength: 0)
            Picker("统计周期", selection: Binding(get: { controller.days }, set: { controller.changeWindow($0) })) {
                Text("24 小时").tag(1)
                ForEach([7, 30, 90], id: \.self) { days in Text("\(days) 天").tag(days) }
            }
            .labelsHidden().pickerStyle(.segmented).frame(width: 258)
        }
        .disabled(controller.surveying)
    }

    private func connectionStatus(_ board: ExitScoreBoard, _ group: ExitScoreGroup) -> some View {
        HStack(spacing: 10) {
            let interval = group.scheduled == false ? 0 : board.intervalSeconds ?? 0
            let cadence = interval % 3600 == 0 ? "\(interval / 3600) 小时" : DashboardFormat.duration(Double(interval))
            Label(interval == 0 ? "本组长连接 · 仅手动" : "本组长连接 · 每 " + cadence,
                  systemImage: "waveform.path.ecg")
            Text(board.appWatch == true ? "Antigravity 观测已配置" : "Antigravity 观测关闭")
            if let s = board.unattributed {
                Spacer(minLength: 0)
                Text("全局未归属 \(s.incidents) 次")
                    .help("采样不全或路径不唯一，未计入节点。共 \(s.attempts) 次失败尝试。")
            }
        }
        .font(.caption).flightSecondaryText().lineLimit(1)
    }

    private var helpText: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("怎样读这张表").font(.headline)
            Text("符合率 = Google 符合预期的次数 ÷ 明确返回地区的次数。超时等未确认结果单独统计。7 天只测过 1 次，也可能显示 100%。")
            Text("地址来自 Trace，Google 只提供匿名条款地区。两个请求分别验证路径。地区结果不能证明账号或特定服务可用。")
            Text("近期出口按当前成员在过去 24 小时内最后测得的 IP 去重。已过期和历史成员不计入。综合顺序优先列出最近符合且本期无错区的节点，再按有结果的天数和带宽排列。")
            Text("心跳按 15 分钟汇总，起点处不足一格的记录略去。带宽和延迟取同测法完整扫描中位数，链路最终出口不借用前置测速。")
            Text("静默测试只在起止发送 HTTP/2 PING，保活对照会周期发送。应用异常按重试组计数，缺少成功请求总数，不能推算失败率。长连接诊断不参与自动选线。")
            Text("长连接的两列分别展示各自最近两轮。时段汇总按上方周期统计。仅探测来自配置，连续三轮完整静默通过可提示复核，仍由你决定是否解除排除。")
            Text("事件旁的 IP 取自事件前 30 分钟内同组同节点的直出 Trace，仅供关联排查。")
            Text("旧版仅保留最后的出口快照和部分决策。无地址的 Google 记录只计入节点，无法追溯当时的 IP。")
            Text("勾选直出节点可复制 Mihomo 的 proxies 名单，粘贴前请核对 Nikki 中的实际节点名。不会写入路由器。")
        }.font(.callout).frame(width: 340, alignment: .leading).padding(18)
    }
}

private enum ScoreSort: String, CaseIterable {
    case normal = "综合顺序", rate = "符合率", speed = "带宽", delay = "延迟", samples = "样本数"
}

private struct ExitScoreContent: View {
    let board: ExitScoreBoard
    let group: ExitScoreGroup
    @ObservedObject var controller: ExitScoreController
    private var tab: ScoreTab { controller.tab }
    private var busy: Bool { controller.loading || controller.errorText != nil }
    @ScoreState private var sort = ScoreSort.normal
    @ScoreState private var selected = Set<String>()
    @ScoreState private var copied = ""
    @Environment(\.flightUsesDracula) private var dracula

    private var isIP: Bool { tab == .addresses }
    private var canMark: Bool { group.selectable && tab == .nodes }
    private var rows: [ExitScoreRow] {
        let source = isIP ? group.addresses : group.nodes
        switch sort {
        case .normal: return source
        case .rate: return source.sorted { ($0.ratio ?? -1) > ($1.ratio ?? -1) }
        case .speed: return source.sorted { $0.mbps > $1.mbps }
        case .delay: return source.sorted { ($0.delayMs > 0 ? $0.delayMs : .infinity) < ($1.delayMs > 0 ? $1.delayMs : .infinity) }
        case .samples: return source.sorted { $0.known > $1.known }
        }
    }

    var body: some View {
        VStack(spacing: 12) {
            if tab != .stability { summary }
            HStack(spacing: 12) {
                Picker("查看", selection: $controller.tab) {
                    ForEach(ScoreTab.allCases, id: \.self) { choice in
                        if choice != .stability || group.path != "final" { Text(choice.rawValue).tag(choice) }
                    }
                }.labelsHidden().pickerStyle(.segmented).frame(width: group.path == "final" ? 216 : 288, alignment: .leading)
                Spacer()
                if tab == .stability {
                    StabilityScopePicker(group: group, controller: controller)
                } else if tab != .switches {
                    Picker("排序", selection: $sort) {
                        ForEach(ScoreSort.allCases, id: \.self) { order in
                            if (!isIP && group.path != "final") || (order != .speed && order != .delay) {
                                Text(order.rawValue).tag(order)
                            }
                        }
                    }.labelsHidden().frame(width: 118)
                }
                if tab == .nodes || tab == .addresses {
                    Button {
                        copy(ExitScoreExport.table(group, from: board.from, until: board.until, addresses: isIP), "已复制表格")
                    } label: {
                        Label(isIP ? "复制 IP 表" : "复制节点表", systemImage: "doc.on.doc")
                    }.disabled(busy || rows.isEmpty).help("复制当前时段的统计，可粘贴进表格")
                }
            }
            if tab == .stability {
                StabilityMatrixView(group: group, scope: controller.scope, manual: controller.manualRound,
                                    focusedRoute: controller.focusedRouteID, days: controller.days)
            } else if tab == .switches {
                ScoreTransitions(group: group)
            } else {
                GeometryReader { proxy in
                    let wide = !isIP && proxy.size.width >= 810
                    VStack(spacing: 0) {
                        ScoreColumns(ip: isIP, mark: canMark, final: group.path == "final", wide: wide)
                        Divider()
                        ScrollView {
                            LazyVStack(alignment: .leading, spacing: 0) {
                                if rows.isEmpty {
                                    Text(isIP ? "该时段没有可配对的公网 IP 记录。" : "暂无节点记录。")
                                        .flightSecondaryText().padding(18)
                                }
                                ForEach(rows) { row in
                                    ExitScoreLine(row: row, group: group, ip: isIP, mark: canMark, wide: wide, from: board.from, until: board.until,
                                                  selected: Binding(get: { selected.contains(row.name) }, set: { value in
                                        if value { selected.insert(row.name) } else { selected.remove(row.name) }
                                        copied = ""
                                    }))
                                    Divider().padding(.horizontal, 12)
                                }
                            }
                        }.id(tab.rawValue + sort.rawValue)
                    }.dashboardCard(0)
                }
            }
            if tab != .stability { footer }
        }
        .onChange(of: tab) { _ in sort = .normal; copied = "" }
        .onChange(of: board.until) { _ in selected.formIntersection(group.memberNames); copied = "" }
    }

    private var summary: some View {
        HStack(spacing: 0) {
            metric("近期出口", group.live ? "\(group.recentIPs) 个 IP" : "—", group.live ? "近 24 小时去重" : "内核离线")
            Divider().frame(height: 40)
            metric(group.target.isEmpty ? "未设目标" : "Google \(group.target)",
                   group.target.isEmpty || !group.live || group.recentIPs == 0 ? "—" : "\(group.matchingIPs) / \(group.recentIPs)",
                   "符合的出口", highlight: true)
            Divider().frame(height: 40)
            metric("节点切换", "\(group.switches) 次", "IP 相同 \(group.same) 次")
            Divider().frame(height: 40)
            metric("换线后 IP 变化", group.changed + group.same == 0 ? "—" : "\(group.changed) 次", "无法确认 \(group.unverified) 次")
        }
        .padding(.vertical, 11)
        .background(RoundedRectangle(cornerRadius: 10).fill(dracula ? FlightAppearancePalette.surface.opacity(0.55) : DashboardStyle.accent.opacity(0.08)))
        .help("近期出口按当前成员的最近记录去重。选中「换线」可查看有前后观测的切换。")
    }

    private func metric(_ label: String, _ value: String, _ note: String, highlight: Bool = false) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(label).font(.callout).flightSecondaryText()
            Text(value).font(.system(size: 20, weight: .semibold)).monospacedDigit()
                .foregroundColor(highlight ? DashboardStyle.accent : .primary)
            Text(note).font(.caption).flightSecondaryText()
        }
        .lineLimit(1).padding(.horizontal, 13).frame(maxWidth: .infinity, alignment: .leading)
    }

    private var footer: some View {
        HStack(spacing: 10) {
            if !copied.isEmpty {
                Label(copied, systemImage: "checkmark.circle").foregroundColor(DashboardStyle.accent)
            } else if canMark {
                if selected.isEmpty {
                    Text("勾选节点，复制到 Nikki · 不会自动修改配置").flightSecondaryText()
                } else {
                    let chosen = group.nodes.filter { selected.contains($0.name) }
                    let ips = Set(chosen.compactMap { $0.lastTrace?.ip })
                    let review = chosen.filter { node in
                        guard node.status == "matched", node.mismatched == 0, let ip = node.latest?.ip,
                              let record = group.addresses.first(where: { $0.name == ip }) else { return true }
                        return record.status != "matched" || record.mismatched > 0
                    }.count
                    Text("已选 \(selected.count) 个 · \(ips.count) 个最近出口 IP").flightSecondaryText()
                    if review > 0 {
                        Label("\(review) 个需复核", systemImage: "exclamationmark.triangle")
                            .foregroundColor(.orange)
                            .help("节点或地址曾出现地区不符，或缺少最近配对记录。")
                    } else if ips.count < selected.count {
                        Label("共用出口", systemImage: "square.on.square").foregroundColor(.orange)
                    }
                }
            } else {
                Text(tab == .switches ? "仅比较换线前后相邻的在用观测，候选预检不参与。" :
                        "点开行查看地区、时间和关联记录。").flightSecondaryText()
            }
            Spacer(minLength: 0)
            if canMark {
                if !selected.isEmpty {
                    Button("清空") { selected.removeAll(); copied = "" }.buttonStyle(.plain)
                }
                Button {
                    if let text = ExitScoreExport.proxies(group, selection: selected) { copy(text, "已复制 YAML 名单") }
                } label: { Label("复制节点名单（\(selected.count)）", systemImage: "doc.on.clipboard") }
                    .disabled(busy || selected.isEmpty)
                    .help("复制当前直出组的 proxies 列表，保留完整节点名")
            }
        }.font(.callout).lineLimit(1).frame(minHeight: 24)
    }

    private func copy(_ value: String, _ message: String) {
        NSPasteboard.general.clearContents()
        copied = NSPasteboard.general.setString(value, forType: .string) ? message : "复制失败"
    }
}

private func stamp(_ date: Date) -> String { DashboardFormat.shortStamp.string(from: date) }

private struct ScoreColumns: View {
    let ip, mark, final, wide: Bool

    var body: some View {
        HStack(spacing: 10) {
            if mark { Color.clear.frame(width: 17, height: 1) }
            Text(ip ? "公网 IP · 最近地区" : "节点 · 最近地区")
                .frame(maxWidth: .infinity, alignment: .leading)
            if wide { Text("最近出口 IP").frame(width: 168, alignment: .leading) }
            Text("Google 符合率").frame(width: 92, alignment: .trailing)
            if ip {
                Text("关联节点").frame(width: 84, alignment: .trailing)
                Text("地区分歧").frame(width: 100, alignment: .trailing)
            } else {
                Text("心跳失败").frame(width: 84, alignment: .trailing)
                Text(final ? "出口地址" : "完整扫描").frame(width: 100, alignment: .trailing)
            }
            Text("地区观测").frame(width: 82, alignment: .trailing)
            Color.clear.frame(width: 14, height: 1)
        }.font(.caption.weight(.medium)).flightSecondaryText().lineLimit(1)
            .padding(.horizontal, 12).frame(height: 30)
    }
}

private struct ExitScoreLine: View {
    let row: ExitScoreRow
    let group: ExitScoreGroup
    let ip, mark, wide: Bool
    let from, until: Date
    @Binding var selected: Bool
    @ScoreState private var expanded = false
    @Environment(\.flightUsesDracula) private var dracula
    private var active: Bool {
        if !group.live { return false }
        guard ip else { return group.current == row.name }
        guard let last = group.nodes.first(where: { $0.name == group.current })?.lastTrace,
              let at = last.traceAt, until.timeIntervalSince(at) <= 86400 else { return false }
        return last.ip == row.name
    }
    private var color: Color {
        switch row.status {
        case "matched": return dracula ? FlightAppearancePalette.green : Color(nsColor: .systemGreen)
        case "mismatch": return dracula ? Color(red: 1, green: 0.47, blue: 0.57) : .red
        case "unknown", "stale": return dracula ? FlightAppearancePalette.orange : .orange
        default: return .secondary
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 10) {
                if mark {
                    if row.present {
                        Toggle("选入名单", isOn: $selected).labelsHidden().toggleStyle(.checkbox)
                            .frame(width: 17).help("将这个节点加入或移出待复制名单")
                    } else { Color.clear.frame(width: 17, height: 1) }
                }
                DashboardDisclosureButton(isExpanded: $expanded) {
                    identity
                    if wide { address }
                    rate.frame(width: 92, alignment: .trailing)
                    if ip {
                        pair("\(row.related.count) 个", row.name.contains(":") ? "IPv6" : "IPv4", 84)
                        pair(row.compared == 0 ? "—" : "\(row.different) / \(row.compared)", "CF 与 Google", 100)
                    } else {
                        let ping = row.pulses > row.pulseFailures ? "\(row.pulseMs / (row.pulses - row.pulseFailures)) ms" : "—"
                        pair(row.pulses == 0 ? "—" : "\(row.pulseFailures) / \(row.pulses)", ping, 84)
                        if group.path == "final" { pair("\(row.related.count) 个 IP", "整链观测", 100) }
                        else {
                            pair(row.mbps == 0 ? "—" : "\(DashboardFormat.number(row.mbps)) Mbps",
                                 row.delayMs == 0 ? "—" : "\(DashboardFormat.number(row.delayMs)) ms", 100)
                        }
                    }
                    pair(row.latest.map { stamp($0.at) } ?? "—", "\(row.days) 天有结果", 82)
                }
            }
            .lineLimit(1).monospacedDigit().frame(minHeight: 51).padding(.horizontal, 12)
            if let s = row.stability, !expanded {
                Label(s.compact, systemImage: s.hasFailure ? "exclamationmark.circle" : "waveform.path.ecg")
                    .font(.caption).foregroundColor(s.hasFailure ? .orange : .secondary)
                    .frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, 12).padding(.bottom, 7)
                    .contentShape(Rectangle()).onTapGesture { expanded = true }
            }
            if ip && !expanded && !row.related.isEmpty {
                Text(verbatim: row.related.joined(separator: "   ·   "))
                    .font(.callout).flightSecondaryText().lineLimit(2).frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 12).padding(.bottom, 10)
                    .contentShape(Rectangle()).onTapGesture { expanded = true }
            }
            if expanded {
                ScoreEvidence(row: row, ip: ip, group: group, from: from, until: until).padding(.horizontal, 14).padding(.bottom, 12)
            }
        }
        .background((selected && mark) || expanded ? DashboardStyle.accent.opacity(0.055) : Color.clear)
    }

    private var identity: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 5) {
                if active {
                    Image(systemName: "checkmark.circle.fill").foregroundColor(DashboardStyle.accent)
                        .help(ip ? "在用节点最近观测的 IP" : "当前选用").accessibilityLabel(ip ? "在用节点最近观测的 IP" : "当前选用")
                }
                Text(verbatim: row.name)
                    .font(ip ? .system(.callout, design: .monospaced) : .body.weight(.semibold))
                    .truncationMode(.middle).help(row.name)
            }
            HStack(spacing: 6) {
                Text(row.label).fontWeight(.semibold).foregroundColor(color)
                if let e = row.latest {
                    Text("CF \(e.cf ?? "—") · Google \(e.country)").flightSecondaryText()
                }
                if row.probeOnly == true { Text("配置排除 · 仅探测").foregroundColor(.orange) }
                if !ip && group.live && !row.present { Text("历史节点").flightSecondaryText() }
            }.font(.caption)
        }.frame(maxWidth: .infinity, alignment: .leading)
    }

    private var address: some View {
        VStack(alignment: .leading, spacing: 4) {
            if let e = row.lastTrace, let ip = e.ip {
                Text(verbatim: ip).font(.system(.callout, design: .monospaced))
                    .truncationMode(.middle).help(ip)
                let count = group.addresses.first { $0.name == ip }?.related.count ?? 1
                Text("\(ip.contains(":") ? "IPv6" : "IPv4") · 本期关联 \(count) 节点")
                    .font(.caption).flightSecondaryText()
                    .help("Trace 观测于 " + stamp(e.traceAt ?? e.at))
                if let entry = e.entry {
                    Text(verbatim: "接入 " + entry.label).font(.caption).lineLimit(1)
                        .truncationMode(.middle).help("出口探测接入 " + entry.label)
                }
            } else { Text("—").flightSecondaryText() }
        }
        .frame(width: 168, alignment: .leading)
    }

    private var rate: some View {
        VStack(alignment: .trailing, spacing: 3) {
            Text(row.score).fontWeight(.semibold)
            HStack(spacing: 4) {
                Text(row.known == 0 ? "—" : "\(row.matched)/\(row.known)").flightSecondaryText()
                if row.unknown > 0 { Text("未定 \(row.unknown)").foregroundColor(.orange) }
            }.font(.caption)
        }.help("符合 \(row.matched) · 不符 \(row.mismatched) · 未确认 \(row.unknown)")
    }

    private func pair(_ value: String, _ note: String, _ width: CGFloat) -> some View {
        VStack(alignment: .trailing, spacing: 4) {
            Text(value).font(.callout.weight(.medium))
            Text(note).font(.caption).flightSecondaryText()
        }.frame(width: width, alignment: .trailing)
    }
}

private struct ScoreEvidence: View {
    let row: ExitScoreRow
    let ip: Bool
    let group: ExitScoreGroup
    let from, until: Date

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            Divider()
            if !row.related.isEmpty {
                Text(verbatim: (ip ? "关联节点   " : "观测地址   ") + row.related.joined(separator: "  ·  "))
                    .fontWeight(.medium).textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
            }
            if let review = row.review, !ip {
                Label("当前静默状态 · \(review.label)   连续通过 \(review.streak) 轮", systemImage: "waveform.path.ecg")
                    .font(.callout.weight(.medium))
            }
            if let stats = row.stability { StabilityDetails(stats: stats, isIP: ip) }
            if let bins = row.bins, !bins.isEmpty {
                ScoreStrip(bins: bins, from: from, until: until)
            }
            if let countries = row.countries, !countries.isEmpty {
                Text("Google  " + countries.keys.sorted().map { "\($0) × \(countries[$0] ?? 0)" }.joined(separator: "   ·   "))
            }
            if let start = row.firstAt {
                Text("首次记录 \(stamp(start))  ·  Google 地区变化 \(row.changes) 次  ·  CF 地区变化 \(row.cfChanges) 次")
                if let v = row.lastChange { Text("最近变化 \(stamp(v.at))  ·  CF \(v.cf ?? "—")  ·  Google \(v.country)") }
                if let d = row.lastMismatch { Text("上次不符 \(stamp(d))").foregroundColor(.orange) }
                if let since = row.since {
                    Text("自 \(stamp(since)) 连续 \(row.streak) 次符合 \(group.target)")
                }
            }
            Text("符合 \(row.matched)  ·  不符 \(row.mismatched)  ·  未确认 \(row.unknown)  ·  CF 与 Google 不同 \(ratio(row.different, row.compared))")
            if !ip {
                if group.path != "final" {
                    Text("完整扫描成功 \(ratio(row.sweeps - row.sweepFailures, row.sweeps))")
                }
                Text("心跳失败 \(ratio(row.pulseFailures, row.pulses))  ·  无配对 IP 的地区记录 \(row.unpaired)")
            }
            if let evidence = row.evidence {
                Divider()
                ForEach(evidence.indices, id: \.self) { i in
                    let e = evidence[i]
                    HStack(spacing: 6) {
                        Text(stamp(e.at)).monospacedDigit().frame(width: 82, alignment: .leading)
                        Text(e.sourceLabel).frame(width: 50, alignment: .leading)
                        Text(verbatim: ip ? e.node : e.ip ?? "无配对 IP")
                            .lineLimit(1).truncationMode(.middle).frame(maxWidth: .infinity, alignment: .leading)
                            .textSelection(.enabled)
                        Text("CF \(e.cf ?? "—")").frame(width: 49, alignment: .leading)
                        Text("Google \(e.country)").frame(minWidth: 70, alignment: .leading)
                    }
                    .help(detail(e))
                    if let entry = e.entry {
                        ProxyEntryLine(title: "探测接入", entry: entry)
                    }
                }
                Text("显示最近 \(evidence.count) 条 · 地址来自 Trace，Google 仅返回匿名条款地区。")
                    .font(.caption).flightSecondaryText()
            }
        }.font(.callout)
    }

    private func ratio(_ count: Int, _ total: Int) -> String { total > 0 ? "\(count)/\(total)" : "—" }

    private func detail(_ e: ExitReading) -> String {
        let formatter = DashboardFormat.stamp
        let time = e.traceAt.map { formatter.string(from: $0) } ?? "—"
        return "\(e.node)\nTrace \(time)   \(e.ip ?? "—")   \(e.colo ?? "")\nGoogle \(e.google == nil && e.reason == nil ? "—" : formatter.string(from: e.at))"
    }
}

private struct StabilityDetails: View {
    let stats: ScoreStability
    let isIP: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(stats.compact).fontWeight(.medium)
                .foregroundColor(stats.hasFailure ? .orange : DashboardStyle.accent)
            ForEach(stats.recent.indices, id: \.self) { i in
                let item = stats.recent[i]
                HStack(alignment: .firstTextBaseline, spacing: 12) {
                    Text(stamp(item.at)).monospacedDigit().frame(width: 84, alignment: .leading)
                    VStack(alignment: .leading, spacing: 3) {
                        Text(item.summary).monospacedDigit().fixedSize(horizontal: false, vertical: true)
                        let detail = [item.transport, item.target, isIP ? item.node : item.ip,
                                      item.traceAt.map { "Trace " + stamp($0) }].compactMap { $0 }.joined(separator: " · ")
                        if !detail.isEmpty {
                            Text(verbatim: detail).font(.caption).flightSecondaryText().textSelection(.enabled)
                        }
                    }
                }
            }
            Text("最近 \(stats.recent.count) 条 · IP 来自事前 30 分钟内的同路径观测。")
                .font(.caption).flightSecondaryText()
            Divider()
        }
    }
}

private struct ScoreTransitions: View {
    let group: ExitScoreGroup

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 10) {
                Text("同一节点在用期间观测到 \(group.drifts) 次 IP 变化")
                    .font(.headline)
                if let items = group.transitions {
                    Text("最近 \(items.count) 次切换 · 缺少任一侧的在用观测时无法确认 IP 是否变化。").flightSecondaryText()
                    ForEach(items.indices, id: \.self) { index in
                        let t = items[index]
                        Divider()
                        HStack {
                            Text(stamp(t.at)).monospacedDigit().flightSecondaryText()
                            Text(t.cause)
                            Spacer()
                            Text(t.verdict).foregroundColor(t.verdict == "IP 变化" ? DashboardStyle.accent : .secondary)
                        }.font(.callout)
                        Text(verbatim: "\(t.before) → \(t.after)").fontWeight(.medium)
                        if !t.fromIP.isEmpty || !t.toIP.isEmpty {
                            Text(verbatim: "\(t.fromIP.isEmpty ? "—" : t.fromIP) → \(t.toIP.isEmpty ? "—" : t.toIP)")
                                .font(.system(.callout, design: .monospaced)).textSelection(.enabled)
                        }
                    }
                } else { Text("该时段没有换线记录。").flightSecondaryText() }
            }.padding(14)
        }.dashboardCard(0)
    }
}

private struct ScoreStrip: View {
    let bins: [ExitScoreBin]
    let from, until: Date
    @Environment(\.flightUsesDracula) private var dracula
    @ScoreState private var focus: Int?
    private var width: TimeInterval { until.timeIntervalSince(from) / Double(bins.count) }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: bins.count > 32 ? 1 : 3) {
                ForEach(bins.indices, id: \.self) { index in
                    let bin = bins[index]
                    RoundedRectangle(cornerRadius: 2).fill(color(bin))
                        .frame(height: 10)
                        .overlay(RoundedRectangle(cornerRadius: 2).strokeBorder(focus == index ? Color.primary : .clear))
                        .contentShape(Rectangle())
                        .onHover { active in
                            if active { focus = index }
                            else if focus == index { focus = nil }
                        }
                        .accessibilityLabel(detail(index))
                }
            }
            if let focus, bins.indices.contains(focus) {
                Text(detail(focus)).font(.caption).monospacedDigit()
            } else {
                HStack {
                    Text(stamp(from))
                    Spacer()
                    Text(width < 86400 ? "每格 1 小时" : "每格 1 天")
                    Text("符合").foregroundColor(dracula ? FlightAppearancePalette.green : .green)
                    Text("有不符").foregroundColor(.red)
                    Text("未确认").foregroundColor(.orange)
                    Text("无记录")
                    Spacer()
                    Text(stamp(until))
                }.font(.caption).flightSecondaryText()
            }
        }.padding(.vertical, 3)
    }

    private func detail(_ index: Int) -> String {
        let bin = bins[index]
        let start = from.addingTimeInterval(Double(index) * width)
        return "\(stamp(start)) – \(stamp(start.addingTimeInterval(width)))   符合 \(bin.hit)   不符 \(bin.miss)   未确认 \(bin.unknown)"
    }

    private func color(_ bin: ExitScoreBin) -> Color {
        if bin.miss > 0 { return .red }
        if bin.unknown > 0 { return dracula ? FlightAppearancePalette.orange : .orange }
        if bin.hit > 0 { return dracula ? FlightAppearancePalette.green : .green }
        return .secondary.opacity(0.22)
    }
}

import SwiftUI

struct StabilityScopePicker: View {
    let group: ExitScoreGroup
    @ObservedObject var controller: ExitScoreController

    var body: some View {
        let matrix = StabilityMatrix(group: group, scope: controller.scope, manual: controller.manualRound)
        let selection = Binding(get: { matrix.scope }, set: { controller.scope = $0 })
        Picker("长连接记录", selection: selection) {
            ForEach(StabilityScope.allCases, id: \.self) { option in
                Text(option.rawValue).tag(option)
                    .disabled(option == .previous && !matrix.hasPrevious ||
                              option == .latest && (group.rounds ?? []).isEmpty && controller.manualRound == nil)
            }
        }.labelsHidden().pickerStyle(.segmented).frame(width: 234)
        .help("静默与保活分别取各自的本轮和上一轮。时段汇总按上方周期统计，包含旧版记录。")
    }
}

struct StabilityMatrixView: View {
    let group: ExitScoreGroup
    let scope: StabilityScope
    let manual: StabilityRound?
    let focusedRoute: String?
    let days: Int
    @SwiftUI.State private var expanded: String?
    @Environment(\.flightUsesDracula) private var dracula

    private var pass: Color { dracula ? FlightAppearancePalette.green : DashboardStyle.accent }
    private var issue: Color { dracula ? FlightAppearancePalette.orange : Color(nsColor: .systemOrange) }
    private var period: String { days == 1 ? "24 小时" : "\(days) 天" }

    var body: some View {
        let matrix = StabilityMatrix(group: group, scope: scope, manual: manual)
        VStack(alignment: .leading, spacing: 10) {
            summary(matrix)
            GeometryReader { proxy in
                let wide = proxy.size.width >= 790
                VStack(spacing: 0) {
                    columns(matrix, wide: wide)
                    Divider()
                    ScrollViewReader { reader in
                        ScrollView {
                            LazyVStack(alignment: .leading, spacing: 0) {
                                if matrix.rows.isEmpty {
                                    Text("暂无节点。检查内核清单或切换统计周期。").flightSecondaryText().padding()
                                }
                                ForEach(matrix.rows) { row in
                                    line(row, wide: wide, periodMode: matrix.scope == .period).id(row.id)
                                    Divider().padding(.horizontal, 12)
                                }
                            }
                        }
                        .onAppear { reveal(matrix, reader: reader) }
                        .onChange(of: focusedRoute) { _ in reveal(matrix, reader: reader) }
                    }
                }
                .dashboardCard(0)
            }
            Text("点开节点查看各目标、接入与出口记录。仅探测由配置决定，恢复提醒不会解禁或换线。")
                .font(.caption).flightSecondaryText().fixedSize(horizontal: false, vertical: true)
        }
    }

    private func reveal(_ matrix: StabilityMatrix, reader: ScrollViewProxy) {
        guard let focusedRoute, let row = matrix.rows.first(where: { $0.node.review?.routeID == focusedRoute }) else { return }
        expanded = row.id
        DispatchQueue.main.async { reader.scrollTo(row.id, anchor: .top) }
    }

    private func summary(_ matrix: StabilityMatrix) -> some View {
        let latest = [matrix.idle, matrix.ping].compactMap { $0 }.max { $0.at < $1.at }
        let current = matrix.scope == .latest ? (manual ?? latest) : latest
        let targets = matrix.scope == .period ? matrix.rows.flatMap { $0.idle + $0.ping } :
            (current?.readings ?? []).map(StabilityTarget.init)
        let counts = StabilityCounts(targets)
        let title: String = {
            if matrix.scope == .period { return "近 \(period) · 全部探测" }
            let prefix = current?.id == manual?.id ? "刚完成" : matrix.scope.rawValue
            return prefix + " · " + (current?.kind == "ping" ? "保活" : "静默")
        }()
        return HStack(spacing: 12) {
            if counts.total == 0 {
                Label("暂无长连接记录。用右上角「长连接测试」开始。", systemImage: "waveform.path.ecg")
            } else {
                Text(title).fontWeight(.semibold)
                if let current {
                    Text("\(counts.total) / \(current.expected) 次").flightSecondaryText()
                } else {
                    Text("共 \(counts.total) 次").flightSecondaryText()
                }
                Spacer(minLength: 0)
                Label("通过 \(counts.ok)", systemImage: "checkmark.circle").foregroundColor(pass)
                Label("断开 \(counts.lost)", systemImage: "xmark.circle").foregroundColor(counts.lost > 0 ? issue : .secondary)
                Label("未判定 \(counts.unknown)", systemImage: "questionmark.circle").flightSecondaryText()
            }
        }
        .font(.callout).monospacedDigit().lineLimit(1).padding(.horizontal, 12).frame(maxWidth: .infinity, minHeight: 36, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 8).fill(dracula ? FlightAppearancePalette.surface.opacity(0.6) : DashboardStyle.accent.opacity(0.08)))
        .help(matrix.scope == .period ? "汇总两种测试，不计入应用异常。旧版没有轮次编号，只显示在此汇总。" :
                "摘要只统计标注的该次探测，另一列显示独立轮次。未完成的探测不算通过。")
    }

    private func columns(_ matrix: StabilityMatrix, wide: Bool) -> some View {
        HStack(spacing: 10) {
            column("节点与配置", group.live ? "当前成员 \(group.memberNames.count) 个" : "内核离线")
                .frame(maxWidth: .infinity, alignment: .leading)
            measurementHeader("静默", matrix.idle, matrix.scope).frame(width: wide ? 152 : 118, alignment: .leading)
            measurementHeader("保活", matrix.ping, matrix.scope).frame(width: wide ? 152 : 118, alignment: .leading)
            if wide { column("带宽中位数", "近 \(period)").frame(width: 96, alignment: .leading) }
            column("当前静默状态", "按完整轮次").frame(width: wide ? 118 : 104, alignment: .leading)
            Color.clear.frame(width: 10, height: 1)
        }.padding(.horizontal, 14).padding(.vertical, 9)
    }

    private func measurementHeader(_ name: String, _ round: StabilityRound?, _ scope: StabilityScope) -> some View {
        var title = name
        if let first = round?.readings.first {
            if let ping = first.pingMs, ping > 0 { title += " · \(ping / 1000) s PING" }
            else if let idle = first.requestedMs { title += " · \(idle / 1000) s" }
        }
        let detail = scope == .period ? "近 \(period)" : round.map { DashboardFormat.shortStamp.string(from: $0.at) } ?? "无记录"
        return column(title, detail)
    }

    private func column(_ title: String, _ subtitle: String) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(title).font(.callout.weight(.medium))
            Text(subtitle).font(.caption).flightSecondaryText()
        }.monospacedDigit().lineLimit(1)
    }

    private func line(_ row: StabilityMatrix.Line, wide: Bool, periodMode: Bool) -> some View {
        let open = expanded == row.id
        let node = row.node
        return VStack(alignment: .leading, spacing: 0) {
            Button { expanded = open ? nil : row.id } label: {
                HStack(spacing: 10) {
                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 4) {
                            if group.current == node.name {
                                Image(systemName: "checkmark.circle.fill").foregroundColor(DashboardStyle.accent).help("当前选用")
                            }
                            Text(verbatim: node.name).fontWeight(.semibold).truncationMode(.middle).help(node.name)
                        }
                        Text(group.live && !node.present ? "历史节点" : row.policy).font(.caption).flightSecondaryText()
                    }.frame(maxWidth: .infinity, alignment: .leading)
                    result(row.idle, periodMode).frame(width: wide ? 152 : 118, alignment: .leading)
                    result(row.ping, periodMode).frame(width: wide ? 152 : 118, alignment: .leading)
                    if wide {
                        Text(node.mbps > 0 ? "\(DashboardFormat.number(node.mbps)) Mbps" : "—")
                            .frame(width: 96, alignment: .leading)
                    }
                    review(node).frame(width: wide ? 118 : 104, alignment: .leading)
                    Image(systemName: open ? "chevron.up" : "chevron.down").font(.caption).flightSecondaryText().frame(width: 10)
                }
                .lineLimit(1).monospacedDigit().frame(minHeight: 46)
                .padding(.horizontal, 14).contentShape(Rectangle())
            }.buttonStyle(.plain)
            if open {
                details(row, periodMode: periodMode)
            }
        }.background(open ? DashboardStyle.accent.opacity(0.065) : Color.clear)
    }

    @ViewBuilder private func result(_ readings: [StabilityTarget], _ periodMode: Bool) -> some View {
        let counts = StabilityCounts(readings)
        if counts.total == 0 {
            Text("—").flightSecondaryText().help("此处没有探测结果")
        } else {
            VStack(alignment: .leading, spacing: 3) {
                let incomplete = !periodMode && counts.total < (counts.latest?.targetCount ?? 0)
                Text(incomplete ? "本轮不完整" : "\(counts.ok)/\(counts.total) 通过")
                    .foregroundColor(counts.lost > 0 ? issue : (incomplete || counts.unknown > 0 ? .secondary : pass))
                    .fontWeight(.medium)
                Text(incomplete ? "已测 \(counts.total) 个目标" : counts.note(periodMode)).font(.caption).flightSecondaryText()
            }
        }
    }

    @ViewBuilder private func review(_ row: ExitScoreRow) -> some View {
        if let review = row.review {
            VStack(alignment: .leading, spacing: 3) {
                Text(review.state == "passed" && row.probeOnly == true ? "通过待复核" : review.label).fontWeight(.medium)
                    .foregroundColor(review.state == "lost" ? issue : (review.state == "recovered" ? pass : .primary))
                if review.streak > 0 {
                    Text(review.streak < 3 ? "已通过 \(review.streak) / 3 轮" : "连续 \(review.streak) 轮").flightSecondaryText()
                } else {
                    Text(DashboardFormat.shortStamp.string(from: review.lastAt)).flightSecondaryText()
                }
            }.font(.callout)
        } else {
            Text("未测静默").flightSecondaryText()
        }
    }

    private func details(_ row: StabilityMatrix.Line, periodMode: Bool) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(verbatim: row.node.name + "   ·   " + row.policy).fontWeight(.semibold).textSelection(.enabled)
            if let review = row.node.review, let date = review.lastLoss, let ms = review.lossMs {
                Text("上次静默断开  \(DashboardFormat.shortStamp.string(from: date))  ·  \(String(format: "%.2f", Double(ms) / 1000)) 秒")
                    .foregroundColor(issue)
            }
            if row.node.probeOnly == true {
                if row.node.review?.state == "recovered" {
                    Text("已达到复核条件。确认业务稳定后，可手动调整本组的 exclude_regex。")
                        .foregroundColor(pass)
                } else {
                    Text("曾实测断开后，连续 3 轮静默通过才提醒。每轮至少 75 秒，至少 2 个目标且全部通过。")
                        .flightSecondaryText()
                }
            }
            if row.idle.isEmpty && row.ping.isEmpty {
                Text("此范围没有该节点的测试数据。").flightSecondaryText()
            }
            ForEach(Array((row.idle + row.ping).enumerated()), id: \.offset) { _, item in
                let e = item.latest
                Divider()
                HStack(alignment: .firstTextBaseline) {
                    Text(verbatim: e.target ?? "—").fontWeight(.semibold)
                    if periodMode { Text("通过 \(item.ok) · 断开 \(item.lost) · 未判定 \(item.unknown)").flightSecondaryText() }
                    Spacer()
                    Text((periodMode ? "最近 " : "") + DashboardFormat.shortStamp.string(from: e.at)).flightSecondaryText()
                }
                Text(verbatim: [e.transport, e.summary].compactMap { $0 }.joined(separator: " · "))
                Text(verbatim: e.observedPath.isEmpty ? "未取得接入或近期出口记录" : e.observedPath)
                    .font(.system(.caption, design: .monospaced)).flightSecondaryText().textSelection(.enabled)
            }
            if let incidents = row.node.stability?.incidents, incidents > 0 {
                Text("近 \(period) · Antigravity 应用异常 \(incidents) 次，单独统计。").foregroundColor(issue)
            }
            Text("接入取自测试连接。Trace 仅供对照，取自此前 30 分钟内同组同节点的独立观测。")
                .font(.caption).flightSecondaryText()
        }.font(.callout).monospacedDigit().padding(.horizontal, 16).padding(.bottom, 14)
    }
}

private struct StabilityCounts {
    let ok, lost, unknown: Int
    let latest, latestLoss: StabilityReading?
    var total: Int { ok + lost + unknown }

    init(_ rows: [StabilityTarget]) {
        ok = rows.reduce(0) { $0 + $1.ok }
        lost = rows.reduce(0) { $0 + $1.lost }
        unknown = rows.reduce(0) { $0 + $1.unknown }
        latest = rows.map(\.latest).max { $0.at < $1.at }
        latestLoss = rows.map(\.latest).filter(\.disconnected).max { $0.at < $1.at }
    }

    func note(_ period: Bool) -> String {
        if unknown > 0 { return "断开 \(lost) · 未判定 \(unknown)" }
        if let loss = latestLoss {
            let elapsed = String(format: "%.2f s", Double(loss.idleMs ?? 0) / 1000)
            return elapsed + (loss.outcome == "tls_record" ? " · TLS 错误" : " · 关闭")
        }
        if period && lost > 0 { return "断开 \(lost) · 未判定 \(unknown)" }
        guard let latest else { return "—" }
        let elapsed = String(format: "%.2f s", Double(latest.idleMs ?? 0) / 1000)
        return elapsed + " · 存活"
    }
}

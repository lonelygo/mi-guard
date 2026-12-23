import SwiftUI

struct FlightEndpointLabels: View {
    let entry: FlightPlace?
    let entryIP: String?
    let observation: FlightObservedExit?
    var geography: String? = nil

    private var roles: String {
        var parts = [String]()
        if let entry, geography == nil || entry.coordinate == nil {
            parts.append("代理接入 " + (entry.countryCode ?? entry.id))
        } else if entry == nil && entryIP != nil {
            parts.append("代理接入地区未知")
        }
        if let geography, !geography.isEmpty { parts.append(geography) }
        if let observation, geography?.isEmpty != false {
            parts.append("观测出口 " + (observation.country ?? "地区未知"))
        }
        return parts.joined(separator: " → ")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            if !roles.isEmpty || observation != nil {
                HStack(spacing: 8) {
                    Text(verbatim: roles).font(.caption.weight(.medium)).lineLimit(2)
                    if let observation {
                        Text(observation.at.formatted(date: .omitted, time: .standard))
                            .font(.caption.monospacedDigit()).flightSecondaryText().fixedSize()
                    }
                }
            }
            address("接入 IP", entryIP, FlightMapStyle.cyan)
                .help("这条连接的代理对端，地区由本地 IP 库估算。内核仅提供域名时不推测地址。")
            if let observation {
                let label = observation.place == nil && geography?.isEmpty == false
                    ? "出口 IP · \(observation.country ?? "地区未知")" : "出口 IP"
                address(label, observation.ip, FlightMapStyle.teal)
                    .help("按策略组和节点匹配的最近出口探测 \(observation.at.formatted())。单条请求的公网地址可能不同。")
            }
        }
    }

    private func address(_ title: String, _ ip: String?, _ tint: Color) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 7) {
            Text(title).font(.caption).flightSecondaryText().fixedSize()
            if let ip {
                Text(verbatim: ip).font(.caption.monospaced().weight(.medium))
                    .foregroundColor(tint).lineLimit(2).minimumScaleFactor(0.85)
            } else {
                Text("未确认").font(.caption).flightSecondaryText()
            }
        }
    }
}

struct FlightAppInspector: View {
    let apps: [FlightAppRoutes]
    let omitted: Int
    let interval: Double
    let select: (String) -> Void

    @SwiftUI.State private var crossingsOnly = false
    @SwiftUI.State private var expanded: String?
    @Environment(\.flightUsesDracula) private var dracula

    var body: some View {
        let crossing = apps.filter(\.crossesRoutes)
        let rows = crossingsOnly ? crossing : apps
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("\(apps.count) 个应用 · \(crossing.count) 个跨节点或 IP")
                    .font(.caption.monospacedDigit()).flightSecondaryText()
                Spacer(minLength: 4)
                Toggle("只看跨线", isOn: $crossingsOnly).toggleStyle(.button).controlSize(.small)
                    .help("筛选同时使用多个节点，或关联多个观测出口 IP 的应用。")
            }
            if rows.isEmpty {
                Text(crossingsOnly ? "当前范围内没有跨线应用" : "内核未提供可归组的应用或进程")
                    .font(.callout).flightSecondaryText().padding(.vertical, 12).frame(maxWidth: .infinity)
            } else {
                FlightInspectorScroll {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        ForEach(rows) { app in
                            Divider()
                            header(app)
                            if expanded == app.id {
                                ForEach(app.paths) { path in
                                    FlightAppPathView(path: path, app: app.id, interval: interval, select: select)
                                        .padding(.bottom, 7)
                                }
                            }
                        }
                    }
                }
                .onAppear { if expanded == nil { expanded = rows.first?.id } }
            }
            Divider()
            HStack(spacing: 5) {
                Image(systemName: "info.circle")
                Text("近 30 分钟节点探测 · 单次请求出口可能不同")
                    .lineLimit(1).minimumScaleFactor(0.85)
                Spacer(minLength: 0)
                if omitted > 0 { Text("另有 \(omitted) 条").monospacedDigit() }
            }
            .font(.caption).flightSecondaryText()
            .help("按应用包名或进程名归组。仅统计筛选范围内的活跃连接。另有 \(omitted) 条内核或未识别连接可在实时连接中查看。")
        }
    }

    private func header(_ app: FlightAppRoutes) -> some View {
        let open = expanded == app.id
        let emphasis: Color = app.addresses.count > 1 ? (dracula ? FlightAppearancePalette.orange : .orange)
            : app.crossesRoutes ? (dracula ? FlightAppearancePalette.cyan : .accentColor)
            : dracula ? FlightAppearancePalette.secondaryText : .secondary
        return Button {
            expanded = open ? nil : app.id
        } label: {
            HStack(spacing: 8) {
                Image(systemName: open ? "chevron.down" : "chevron.right")
                    .font(.caption.weight(.semibold)).frame(width: 12).flightSecondaryText()
                VStack(alignment: .leading, spacing: 3) {
                    Text(verbatim: app.id).font(.callout.weight(.semibold)).lineLimit(1).truncationMode(.middle)
                    Text("\(app.count) 条连接 · \(app.nodes.count) 个已知节点")
                        .font(.caption.monospacedDigit()).flightSecondaryText()
                }
                Spacer(minLength: 0)
                Text(verbatim: app.summary).font(.caption.weight(.medium)).foregroundColor(emphasis)
                    .lineLimit(2).multilineTextAlignment(.trailing)
            }
            .padding(.horizontal, 2).padding(.vertical, 8).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(app.id)，\(app.count) 条连接，\(app.summary)，\(open ? "收起" : "展开")")
    }
}

private struct FlightAppPathView: View {
    let path: FlightAppRoutes.Path
    let app: String
    let interval: Double
    let select: (String) -> Void

    @Environment(\.flightUsesDracula) private var dracula

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(verbatim: path.id.chain.isEmpty ? "路径未提供" : path.id.chain)
                .font(.callout.weight(.medium)).fixedSize(horizontal: false, vertical: true)
            if let front = path.id.front {
                Text(verbatim: "配置前置 · \(front)").font(.caption).flightSecondaryText()
            }
            if path.hasProxy {
                FlightEndpointLabels(entry: path.id.entry, entryIP: path.id.entryIP, observation: path.observedExit)
                    .textSelection(.enabled)
            }
            if path.observedExit == nil {
                Text(path.isDirect ? "直连 · 无代理出口记录" : "暂无匹配的近期出口观测")
                    .font(.caption).flightSecondaryText()
            }
            ForEach(path.requests) { request in
                Divider()
                Button { select(request.id.route) } label: {
                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 5) {
                            Text(verbatim: request.id.destination.isEmpty ? "目标未知" : request.id.destination)
                                .font(.callout).lineLimit(1).truncationMode(.middle)
                            if request.count > 1 {
                                Text("×\(request.count)").font(.caption.monospacedDigit()).flightSecondaryText()
                            }
                            Spacer(minLength: 0)
                            Image(systemName: "arrow.up.right").font(.caption).flightSecondaryText()
                        }
                        HStack(spacing: 6) {
                            let name = request.id.process == app ? nil : request.id.process
                            let rule = request.id.rule ?? "未提供规则"
                            Text(verbatim: [rule, request.id.network, name].compactMap { $0 }.joined(separator: " · "))
                                .lineLimit(2).truncationMode(.middle)
                            Spacer(minLength: 0)
                            Text("↓ \(FlightMapFormat.rate(request.recent.down, seconds: interval))  ↑ \(FlightMapFormat.rate(request.recent.up, seconds: interval))")
                                .monospacedDigit().lineLimit(1).minimumScaleFactor(0.8)
                        }
                        .font(.caption).flightSecondaryText()
                    }
                    .padding(.vertical, 2).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .help("\(request.id.destination)  \(request.id.rule ?? "")\n点击在地图上定位这条线路")
            }
        }
        .padding(9)
        .background((dracula ? FlightAppearancePalette.background : Color.primary).opacity(dracula ? 0.58 : 0.055),
                    in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }
}

import SwiftUI

struct FlightActivityStrip: View {
    let activity: FlightActivity
    let interval: Double
    var filtered = false
    @Binding var hop: String?
    @Binding var showingConnections: Bool
    @Binding var showingApps: Bool

    var body: some View {
        let usage = activity.usage(for: hop)
        HStack(spacing: 14) {
            VStack(alignment: .leading, spacing: 2) {
                Text("关注线路").font(.caption).flightSecondaryText()
                Picker("关注线路", selection: $hop) {
                    Text("全部线路").tag(nil as String?)
                    let managed = activity.links.filter { $0.managed == true }.compactMap(\.name)
                    if !managed.isEmpty {
                        Section("已纳管") { choices(managed) }
                    }
                    let others = activity.links.filter { $0.managed != true }.compactMap(\.name)
                    if !others.isEmpty {
                        Section("本次出现") { choices(others) }
                    }
                    if let hop, usage == nil { Text(hop).tag(Optional(hop)) }
                }
                .labelsHidden().pickerStyle(.menu).controlSize(.small)
            }
            .frame(minWidth: 86, maxWidth: 175, alignment: .leading)
            metric("实时速率", down: FlightMapFormat.rate(usage?.recent.down ?? 0, seconds: interval),
                   up: FlightMapFormat.rate(usage?.recent.up ?? 0, seconds: interval))
            metric(filtered ? "匹配连接累计" : "本次观测", down: FlightMapFormat.bytes(usage?.observed.down ?? 0),
                   up: FlightMapFormat.bytes(usage?.observed.up ?? 0))
                .help(filtered ? "合计匹配连接自建立以来的字节。已关闭的连接移出统计；业务连接和内核转接可能承载同一批字节。" : "从 \(activity.since.formatted(date: .omitted, time: .standard)) 开始。\(hop == nil && activity.coreMeter ? "全部线路使用内核总计数。" : "按活跃连接采样，短连接和关闭前的末段可能漏记。")")
            Spacer(minLength: 0)
            Button {
                showingConnections = !showingConnections || !showingApps
                showingApps = true
            } label: {
                Label("应用路径", systemImage: "square.stack.3d.up")
            }
            .help("按应用查看请求、命中规则、代理接入 IP 和观测出口 IP")
            Button {
                showingConnections = !showingConnections || showingApps
                showingApps = false
            } label: {
                HStack(spacing: 5) {
                    Image(systemName: "list.bullet")
                    Text("连接 \(usage?.active ?? 0)").monospacedDigit()
                }
            }
            .help(showingConnections && !showingApps ? "收起实时连接" : "查看当前线路的实时连接")
            .accessibilityLabel("实时连接 \(usage?.active ?? 0) 条")
        }
        .padding(.horizontal, 12).padding(.vertical, 8)
        .flightGlass(11)
    }

    private func choices(_ names: [String]) -> some View {
        ForEach(names, id: \.self) { name in Text(verbatim: name).tag(Optional(name)) }
    }

    private func metric(_ label: String, down: String, up: String) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(label).font(.caption).flightSecondaryText()
            HStack(spacing: 7) {
                Text("↓ \(down)").foregroundColor(.primary)
                Text("↑ \(up)").flightSecondaryText()
            }
            .font(.system(.callout, design: .monospaced)).lineLimit(1).minimumScaleFactor(0.78)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(label)，下载 \(down)，上传 \(up)")
    }
}

struct FlightConnectionsInspector: View {
    let activity: FlightActivity
    let interval: Double
    let routes: [FlightRoute]
    @Binding var showingApps: Bool
    let emptyText: String
    let close: () -> Void
    let select: (String) -> Void

    var body: some View {
        let routesByID = Dictionary(uniqueKeysWithValues: routes.map { ($0.id, $0) })
        let lifetime = routes.reduce(FlightVolume(up: 0, down: 0)) { sum, route in
            FlightVolume(up: FlightMapData.addBytes(sum.up, route.uploadBytes),
                         down: FlightMapData.addBytes(sum.down, route.downloadBytes))
        }
        let rows = activity.connections(on: routes)
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Picker("查看方式", selection: $showingApps) {
                    Text("应用路径").tag(true)
                    Text("实时连接 \(rows.count)").tag(false)
                }
                .labelsHidden().pickerStyle(.segmented).frame(maxWidth: 230)
                Spacer()
                Button(action: close) { Image(systemName: "xmark").frame(width: 20, height: 20) }
                    .buttonStyle(.plain).accessibilityLabel("收起实时连接")
            }
            if !showingApps {
                Text("当前活跃连接累计   ↓ \(FlightMapFormat.bytes(lifetime.down))   ↑ \(FlightMapFormat.bytes(lifetime.up))")
                    .font(.caption.monospacedDigit()).flightSecondaryText()
            }
            if rows.isEmpty {
                Text(emptyText)
                    .font(.callout).flightSecondaryText().padding(.vertical, 14).frame(maxWidth: .infinity)
            } else if showingApps {
                let apps = FlightAppRoutes.group(rows, routes: routesByID)
                FlightAppInspector(apps: apps, omitted: rows.count - apps.reduce(0) { $0 + $1.count },
                                   interval: interval, select: select)
            } else {
                FlightInspectorScroll {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        ForEach(rows) { item in
                            Button { select(item.routeID) } label: {
                                VStack(alignment: .leading, spacing: 4) {
                                    HStack {
                                        Text(verbatim: item.destination.isEmpty ? "目标未知" : item.destination)
                                            .font(.callout.weight(.semibold)).lineLimit(1).truncationMode(.middle)
                                        Spacer(minLength: 4)
                                        Text(item.network ?? "").font(.caption.monospaced()).flightSecondaryText()
                                    }
                                    if let address = item.resolvedDestination {
                                        Text(verbatim: address).font(.caption.monospaced()).flightSecondaryText()
                                    }
                                    let route = routesByID[item.routeID]
                                    Text(verbatim: route?.chain ?? "未注明线路").font(.callout).lineLimit(3)
                                        .help(route?.chain ?? "")
                                    if let front = route?.configuredFront {
                                        Text(verbatim: "配置前置 · \(front)").font(.caption).flightSecondaryText()
                                    }
                                    if let route, route.hasProxy {
                                        FlightEndpointLabels(entry: route.entry, entryIP: route.entryIP, observation: route.observedExit)
                                    }
                                    let attributes = [item.application == item.process ? nil : item.application, item.process, item.inbound?.uppercased() == "INNER" ? "内核内部" : item.inbound, item.matchedRule]
                                        .compactMap { $0 }.filter { !$0.isEmpty }
                                    if !attributes.isEmpty {
                                        Text(verbatim: attributes.joined(separator: " · ")).font(.caption2).flightSecondaryText()
                                    }
                                    Text("↓ \(FlightMapFormat.rate(item.recent.down, seconds: interval))   ↑ \(FlightMapFormat.rate(item.recent.up, seconds: interval))   ·   累计 \(FlightMapFormat.bytes(item.bytes.total))")
                                        .font(.caption.monospacedDigit()).lineLimit(1).minimumScaleFactor(0.80)
                                }
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(.vertical, 7).padding(.horizontal, 3).contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            .help("在地图上选中这条线路")
                            Divider()
                        }
                    }
                }
            }
        }
        .padding(12).flightGlass(12)
    }
}

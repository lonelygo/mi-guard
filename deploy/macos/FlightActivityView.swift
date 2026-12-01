import SwiftUI

struct FlightActivityStrip: View {
    let activity: FlightActivity
    let interval: Double
    var matchOnly = false
    @Binding var hop: String?
    @Binding var showingConnections: Bool

    var body: some View {
        let usage = activity.usage(for: hop)
        HStack(spacing: 14) {
            VStack(alignment: .leading, spacing: 2) {
                Text("关注线路").font(.caption).foregroundColor(.secondary)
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
            metric(matchOnly ? "匹配连接累计" : "本次观测", down: FlightMapFormat.bytes(usage?.observed.down ?? 0),
                   up: FlightMapFormat.bytes(usage?.observed.up ?? 0))
                .help(matchOnly ? "当前范围内命中 MATCH 的活跃业务连接，从各自建立起累计的字节数。连接关闭后移出。" : "从 \(activity.since.formatted(date: .omitted, time: .standard)) 开始。\(hop == nil && activity.coreMeter ? "全部线路使用内核总计数。" : "按活跃连接采样，短连接和关闭前的末段可能漏记。")")
            Spacer(minLength: 0)
            Button { showingConnections.toggle() } label: {
                HStack(spacing: 5) {
                    Image(systemName: "list.bullet")
                    Text("连接 \(usage?.active ?? 0)").monospacedDigit()
                }
            }
            .help(showingConnections ? "收起实时连接" : "查看当前线路的实时连接")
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
            Text(label).font(.caption).foregroundColor(.secondary)
            HStack(spacing: 7) {
                Text("↓ \(down)").foregroundColor(.primary)
                Text("↑ \(up)").foregroundColor(.secondary)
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
    let close: () -> Void
    let select: (String) -> Void
    @State private var search = ""

    var body: some View {
        let names = Dictionary(uniqueKeysWithValues: routes.map { ($0.id, $0.chain) })
        let lifetime = routes.reduce(FlightVolume(up: 0, down: 0)) { sum, route in
            FlightVolume(up: FlightMapData.addBytes(sum.up, route.uploadBytes),
                         down: FlightMapData.addBytes(sum.down, route.downloadBytes))
        }
        let query = search.trimmingCharacters(in: .whitespacesAndNewlines)
        let rows = activity.connections(on: routes).filter { item in
            query.isEmpty || [item.destination, item.process ?? "", names[item.routeID] ?? ""]
                .contains { $0.localizedCaseInsensitiveContains(query) }
        }
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("实时连接").font(.headline)
                Text("\(rows.count)").font(.caption.monospacedDigit()).foregroundColor(.secondary)
                Spacer()
                Button(action: close) { Image(systemName: "xmark").frame(width: 20, height: 20) }
                    .buttonStyle(.plain).accessibilityLabel("收起实时连接")
            }
            Text("当前活跃连接累计   ↓ \(FlightMapFormat.bytes(lifetime.down))   ↑ \(FlightMapFormat.bytes(lifetime.up))")
                .font(.caption.monospacedDigit()).foregroundColor(.secondary)
            TextField("搜索目标、进程或线路", text: $search).textFieldStyle(.roundedBorder)
            if rows.isEmpty {
                Text(query.isEmpty ? "当前线路没有活跃连接" : "没有匹配的连接")
                    .font(.callout).foregroundColor(.secondary).frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        ForEach(rows) { item in
                            Button { select(item.routeID) } label: {
                                VStack(alignment: .leading, spacing: 4) {
                                    HStack {
                                        Text(verbatim: item.destination.isEmpty ? "目标未知" : item.destination)
                                            .font(.callout.weight(.semibold)).lineLimit(1).truncationMode(.middle)
                                        Spacer(minLength: 4)
                                        Text(item.network ?? "").font(.caption.monospaced()).foregroundColor(.secondary)
                                    }
                                    Text(verbatim: names[item.routeID] ?? "未注明线路")
                                        .font(.caption).lineLimit(2).foregroundColor(.secondary)
                                    let attributes = [item.process, item.inbound?.uppercased() == "INNER" ? "内核内部" : item.inbound, item.matchedRule]
                                        .compactMap { $0 }.filter { !$0.isEmpty }
                                    if !attributes.isEmpty {
                                        Text(verbatim: attributes.joined(separator: " · ")).font(.caption2).foregroundColor(.secondary)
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
        .padding(12).background(.regularMaterial, in: RoundedRectangle(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Color.secondary.opacity(0.2), lineWidth: 0.7))
        .shadow(color: .black.opacity(0.20), radius: 10, y: 4)
    }
}

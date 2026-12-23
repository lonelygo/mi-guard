import SwiftUI

struct ExitAddressBrowser: View {
    let index: ExitMapIndex
    @Binding var filter: ExitMapFilter
    let generatedAt: Date
    @Environment(\.flightUsesDracula) private var dracula

    var body: some View {
        GeometryReader { proxy in
            HStack(alignment: .top, spacing: 13) {
                list.frame(width: min(320, proxy.size.width * 0.33))
                Divider()
                if let row = index.selection {
                    ExitAddressDetail(row: row, generatedAt: generatedAt, compact: proxy.size.width < 790)
                        .id(row.id)
                } else {
                    VStack(spacing: 8) {
                        Text(filter.exactIP == nil ? "当前范围没有出口记录" : "最近的记录里已经没有这个 IP").font(.headline)
                        Button("清除筛选") { filter = ExitMapFilter() }
                    }.frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
        }
    }

    private var list: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 6) {
                Text(filter.country.map { $0 == "US" ? "美国出口" : "\($0) 出口" } ?? "出口地址").font(.headline)
                if filter.country != nil {
                    Button { filter.country = nil } label: {
                        Image(systemName: "xmark.circle.fill").flightSecondaryText()
                    }.buttonStyle(.plain).help("显示所有地区").accessibilityLabel("显示所有地区")
                }
                Spacer()
                if filter.country == nil, index.total > index.observed {
                    Button("未观测 \(index.total - index.observed)") { filter.selectedIP = "" }
                        .buttonStyle(.link).font(.caption)
                }
            }.frame(height: 21).padding(.horizontal, 5)
            ScrollViewReader { scroll in
                ScrollView {
                    LazyVStack(spacing: 3) {
                        ForEach(index.visible) { row in
                            address(row).id(row.id)
                        }
                    }
                }
                .onAppear { if let id = index.selection?.id { scroll.scrollTo(id, anchor: .center) } }
                .onChange(of: index.selection?.id) { id in if let id { scroll.scrollTo(id) } }
            }
        }
    }

    private func address(_ row: ExitMapAddress) -> some View {
        let selected = index.selection?.id == row.id
        let selectedColor = dracula ? FlightAppearancePalette.surface : DashboardStyle.accent.opacity(0.15)
        return Button { filter.select(row) } label: {
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 5) {
                    Text(row.missing ? "未观测" : row.id).font(.system(.callout, design: .monospaced).weight(.medium))
                        .lineLimit(1).truncationMode(.middle)
                    Spacer(minLength: 0)
                    Text("\(row.nodes.count) 节点").font(.caption).flightSecondaryText().fixedSize()
                }
                HStack(spacing: 5) {
                    if row.missing {
                        Text("没有已确认的出口地址")
                    } else {
                        if row.mismatch {
                            Image(systemName: "exclamationmark.triangle.fill")
                                .foregroundColor(dracula ? FlightAppearancePalette.orange : .primary)
                        }
                        if let city = row.city {
                            Text(city.title).truncationMode(.middle)
                        } else {
                            Text("CF " + (row.location ?? (row.countries.isEmpty ? "未知" : "多地区")))
                        }
                        Text("· Google " + row.google)
                    }
                }.font(.caption).lineLimit(1).flightSecondaryText()
            }.padding(.horizontal, 8).padding(.vertical, 6)
                .background(RoundedRectangle(cornerRadius: 7).fill(selected ? selectedColor : .clear))
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain).help(row.missing ? "查看未确认出口的节点" : row.id)
        .accessibilityAddTraits(selected ? [.isSelected] : [])
    }
}

private struct ExitAddressDetail: View {
    let row: ExitMapAddress
    let generatedAt: Date
    let compact: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 7) {
                Text(row.missing ? "尚未确认出口" : row.id)
                    .font(.system(.headline, design: .monospaced)).textSelection(.enabled)
                    .lineLimit(1).minimumScaleFactor(0.8).truncationMode(.middle).help(row.id)
                if !row.missing {
                    Button {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(row.id, forType: .string)
                    } label: { Image(systemName: "doc.on.doc") }
                        .buttonStyle(.plain).help("复制 IP").accessibilityLabel("复制完整出口 IP")
                }
                Spacer(minLength: 0)
                if !row.missing && row.entryCount > 0 {
                    Text("\(row.entryCount) 个接入 IP").font(.caption.weight(.medium))
                        .foregroundColor(DashboardStyle.accent).fixedSize()
                        .help("这些节点最近测速和出口探测中出现的不同接入 IP，已排除换出口前的测速。")
                }
            }.frame(height: 21)
            if row.missing {
                Text("选择所属直出组，再点“补测本组”检查可隔离的节点。").font(.caption).flightSecondaryText()
            } else {
                HStack(spacing: 9) {
                    Text("CF " + (row.countries.isEmpty ? "未知" : row.countries.joined(separator: " / ")))
                    if !row.colos.isEmpty { Text("CF 机房 " + row.colos).help("处理探测请求的 Cloudflare 机房，不能据此定位代理机房") }
                    Text("Google " + row.google)
                }.font(.callout).lineLimit(1).flightSecondaryText()
                if let city = row.city {
                    Label("\(city.stateName) · \(city.name) 附近", systemImage: "mappin.and.ellipse")
                        .font(.callout.weight(.medium)).lineLimit(1)
                        .help("DB-IP 离线估算 · \(city.title) 附近，无法确认具体机房")
                } else if row.location == "US" {
                    Text("仅确认美国，离线库缺少城市位置").font(.caption).flightSecondaryText()
                }
            }
            Divider()
            HStack(spacing: 6) {
                Text("节点 / 出口观测").frame(maxWidth: .infinity, alignment: .leading)
                Text("下载 Mbps").frame(width: 70, alignment: .trailing)
                Text("HTTP ms").frame(width: 61, alignment: .trailing).help("内核另测的 HTTP 204 延迟，接入地址可能与下载不同。")
                if !compact { Text("测速时间").frame(width: 100, alignment: .trailing) }
            }.font(.caption).flightSecondaryText().padding(.trailing, 7)
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 6) {
                    ForEach(row.nodes) { node in
                        ExitNodeLine(node: node, generatedAt: generatedAt, compact: compact)
                    }
                }.padding(.trailing, 7)
            }
        }
    }
}

private struct ExitNodeLine: View {
    let node: ExitMapReport.Node
    let generatedAt: Date
    let compact: Bool
    @SwiftUI.State private var expanded = false
    @Environment(\.flightUsesDracula) private var dracula

    private var warning: Color { dracula ? FlightAppearancePalette.orange : .primary }
    private var observed: String {
        if let trace = node.trace?.traceAt {
            return DashboardFormat.shortStamp.string(from: trace) + (node.stale(at: generatedAt) ? " · 旧记录" : "")
        }
        return node.lastAttempt.map { "未读到 IP · " + DashboardFormat.shortStamp.string(from: $0.at) } ?? "暂无记录"
    }
    private var test: ExitMapReport.Measurement? { node.measurement }

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Button { expanded.toggle() } label: {
                HStack(alignment: .top, spacing: 6) {
                    HStack(alignment: .firstTextBaseline, spacing: 5) {
                        Image(systemName: expanded ? "chevron.down" : "chevron.right")
                            .font(.caption2.weight(.semibold)).frame(width: 9).flightSecondaryText()
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: node.chain ?? node.name).fontWeight(.medium).truncationMode(.middle)
                                .help(node.name)
                            HStack(spacing: 4) {
                                if node.selected?.isEmpty == false {
                                    Text("已选").foregroundColor(DashboardStyle.accent).fixedSize()
                                }
                                Text(observed).flightSecondaryText()
                                if node.lastAttempt != nil && node.trace != nil {
                                    Image(systemName: "exclamationmark.circle").foregroundColor(warning)
                                }
                            }.font(.caption)
                        }
                    }.frame(maxWidth: .infinity, alignment: .leading)
                    if let test {
                        VStack(alignment: .trailing, spacing: 2) {
                            HStack(spacing: 6) {
                                Text(test.mbps.map(DashboardFormat.number) ?? "失败").frame(width: 70, alignment: .trailing)
                                Text(test.delayMs.map(String.init) ?? "—").frame(width: 61, alignment: .trailing)
                                if !compact {
                                    Text(DashboardFormat.shortStamp.string(from: test.at)).frame(width: 100, alignment: .trailing)
                                }
                            }.monospacedDigit()
                            HStack(spacing: 5) {
                                if node.beforeChange { Text("换 IP 前测得").foregroundColor(warning) }
                                if compact { Text(DashboardFormat.shortStamp.string(from: test.at)).flightSecondaryText() }
                                else { Text(test.method).flightSecondaryText() }
                            }.font(.caption)
                        }
                    } else {
                        Text(node.chain == nil ? "未测速" : "前置 " + node.name)
                            .font(.caption).flightSecondaryText().truncationMode(.middle)
                            .frame(width: compact ? 137 : 243, alignment: .trailing)
                    }
                }.lineLimit(1).font(.callout).contentShape(Rectangle())
            }.buttonStyle(.plain).accessibilityValue(expanded ? "已展开" : "已折叠")
            if node.chain == nil {
                VStack(alignment: .leading, spacing: 3) {
                    ForEach(node.downloadEntries) { entry in
                        ProxyEntryLine(title: node.sameEntry ? "测速与探测接入" : "测速接入", entry: entry)
                    }
                    if !node.sameEntry, let entry = node.trace?.entry {
                        ProxyEntryLine(title: "探测接入", entry: entry)
                    }
                    if expanded && node.downloadEntries.isEmpty {
                        Text("本次测速没有可核实的接入 IP。").font(.caption).flightSecondaryText()
                    }
                }.padding(.leading, 14)
            }
            if expanded {
                VStack(alignment: .leading, spacing: 4) {
                    Text(verbatim: node.name)
                    if let groups = node.selected, !groups.isEmpty { Text("已选组 " + groups.joined(separator: "、")) }
                    Text("所属组 " + node.groups.joined(separator: "、"))
                    if let trace = node.trace {
                        Text("\(trace.sourceLabel) · CF \(trace.cf ?? "未知") · CF 机房 \(trace.colo ?? "未知") · Google \(trace.country)")
                        Text("出口观测 " + DashboardFormat.stamp.string(from: trace.traceAt ?? trace.at))
                    }
                    if let last = node.lastAttempt {
                        Text("最近一次未取得 IP · \(DashboardFormat.stamp.string(from: last.at)) · Google \(last.country)")
                    }
                    if let test {
                        Text("\(DashboardFormat.stamp.string(from: test.at)) · \(test.method) · \(test.streams) 流 · \(DashboardFormat.bytes(test.bytes))")
                        Text("接入地区由本机 IP 库估算。HTTP 204 延迟单独测量。")
                        if node.beforeChange {
                            Text("最近测速早于 \(DashboardFormat.stamp.string(from: node.changedAt ?? test.at)) 观测到的 IP 变更。")
                        }
                    }
                }.font(.caption).flightSecondaryText().textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true).padding(.leading, 14)
            }
        }
    }
}
